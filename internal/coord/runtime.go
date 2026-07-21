package coord

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/ra-yavuz/agent-doublethink/internal/dtclient"
)

// nowFn is the clock, overridable in tests.
var nowFn = time.Now

// Runtime ties a doublethink connection to a channel's persisted digest. It holds
// the live WebSocket in a background goroutine, decrypts inbound beats, folds them
// into the on-disk digest (off-context), and lets the MCP tools post beats and read
// the folded state. One Runtime serves one channel.
type Runtime struct {
	store   *Store
	client  *dtclient.Client
	channel string
	secret  string
	role    dtclient.Role

	// attach dials and authenticates one WebSocket. Defaults to the real broker
	// client; injectable so runtime tests can run without a network.
	attach func(ctx context.Context) (wsConn, error)

	mu      sync.Mutex
	conn    wsConn
	session Session // sealing/opening, derived from secret+role
	running bool
	lastErr error
}

// wsConn is the minimal connection surface the runtime needs, satisfied by
// *dtclient.Conn. Kept as an interface so tests can inject a fake connection.
type wsConn interface {
	Publish(ctx context.Context, ciphertext []byte) error
	Receive(ctx context.Context) (string, []byte, error)
	Close() error
}

// Session is the minimal sealing interface coord needs, satisfied by
// clientcrypto.Session via the adapter in cryptoadapter.go. Kept as an interface so
// runtime tests can inject a fake without a real broker.
type Session interface {
	Seal(plaintext []byte) ([]byte, error)
	Open(blob []byte) ([]byte, error)
}

// NewRuntime builds a runtime for an already-established channel state. The state
// must carry server, channel, secret, and role (set by the join flow).
func NewRuntime(store *Store, st *State, sess Session) (*Runtime, error) {
	if st.Server == "" || st.Channel == "" || st.Secret == "" || st.Role == "" {
		return nil, errors.New("incomplete channel state (need server, channel, secret, role)")
	}
	c := dtclient.New(st.Server)
	c.AccountID = st.AccountID
	c.AccountKey = st.AccountKey
	rt := &Runtime{
		store:   store,
		client:  c,
		channel: st.Channel,
		secret:  st.Secret,
		role:    dtclient.Role(st.Role),
		session: sess,
	}
	rt.attach = func(ctx context.Context) (wsConn, error) {
		return c.Attach(ctx, rt.channel, rt.secret, 0)
	}
	return rt, nil
}

// Start attaches the WebSocket and replays the broker's whole retained window
// (after_seq=0). The broker never tells clients its sequence numbers, so there is
// no resumable cursor; instead, replayed beats are deduplicated by envelope id in
// foldOne, which makes the full replay idempotent and self-healing across broker
// restarts and retention resets. The replay is bounded by the broker's catch-up
// cap and the channel's retention window. Idempotent: a second Start while
// running is a no-op.
func (r *Runtime) Start(ctx context.Context) error {
	r.mu.Lock()
	if r.running {
		r.mu.Unlock()
		return nil
	}
	r.mu.Unlock()

	conn, err := r.attach(ctx)
	if err != nil {
		return err
	}
	r.mu.Lock()
	r.conn = conn
	r.running = true
	r.mu.Unlock()
	return nil
}

// foldOne folds a single received beat into the persisted digest under the store
// lock semantics (load-modify-save). Replayed envelopes (id already seen) are
// skipped, so a full-window catch-up never folds a beat twice. Seq is assigned
// monotonically from the stored HighSeq, purely as the local ordering/read cursor
// (it has no relation to the broker's sequence).
func (r *Runtime) foldOne(id string, beat *Beat) {
	st, err := r.store.Load(r.channel)
	if err != nil {
		return
	}
	if id != "" && st.Seen(id) {
		return
	}
	if beat.Seq == 0 {
		beat.Seq = st.Digest.HighSeq + 1
	}
	st.Digest.Fold([]*Beat{beat})
	if id != "" {
		st.MarkSeen(id)
	}
	_ = r.store.Save(st)
}

// Post seals a beat and publishes it. The beat is validated, stamped with the
// current time, sealed with this client's send key, and written to the channel.
func (r *Runtime) Post(ctx context.Context, kind Kind, body string) error {
	beat := &Beat{Kind: kind, Body: body, TS: nowFn().UTC().Format(time.RFC3339)}
	if err := beat.Validate(); err != nil {
		return err
	}
	if err := r.ensureRunning(ctx); err != nil {
		return err
	}
	payload, err := beat.Marshal()
	if err != nil {
		return err
	}
	sealed, err := r.session.Seal(payload)
	if err != nil {
		return fmt.Errorf("sealing beat: %w", err)
	}

	// Publish, reconnecting once on failure. The MCP server is long-lived but the
	// WebSocket can idle out between tool calls (the broker or an intermediary closes
	// an idle connection), so the first Publish may hit a dead socket. On any publish
	// error we drop the stale connection, reattach (which also catches up), and retry
	// once, rather than surfacing a transient "closed connection" to the agent.
	if err := r.publishOnce(ctx, sealed); err != nil {
		r.dropConn()
		if rerr := r.Start(ctx); rerr != nil {
			return fmt.Errorf("publish failed and reconnect failed: %w", rerr)
		}
		return r.publishOnce(ctx, sealed)
	}
	return nil
}

// publishOnce writes one sealed frame on the current connection.
func (r *Runtime) publishOnce(ctx context.Context, sealed []byte) error {
	r.mu.Lock()
	conn := r.conn
	r.mu.Unlock()
	if conn == nil {
		return errors.New("not connected")
	}
	return conn.Publish(ctx, sealed)
}

// dropConn closes and clears the current connection so the next Start reattaches.
func (r *Runtime) dropConn() {
	r.mu.Lock()
	conn := r.conn
	r.conn = nil
	r.running = false
	r.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

// drainTimeout bounds how long Drain waits for the next frame before concluding
// the channel is momentarily idle and the digest is up to date.
var drainTimeout = 1500 * time.Millisecond

// Drain pulls any frames currently available (catch-up replay + anything live),
// folding each into the persisted digest, until the channel goes idle for
// drainTimeout. This makes the tool reads (State/Inbox) deterministic: they fold
// what the broker has before reading the store, instead of racing a background
// goroutine.
//
// Connection lifecycle is handled honestly here, because the websocket library
// closes the whole connection when a read context expires: an idle timeout
// therefore ALSO leaves a dead connection behind, and it must be dropped so the
// next operation reattaches instead of reading a corpse forever. A non-timeout
// read error means the connection died earlier (idle drop by the broker or an
// intermediary); Drain reattaches once and keeps draining, so the current tool
// call still sees whatever the broker holds.
func (r *Runtime) Drain(ctx context.Context) {
	reattached := false
	for {
		r.mu.Lock()
		conn := r.conn
		r.mu.Unlock()
		if conn == nil {
			return
		}
		rctx, cancel := context.WithTimeout(ctx, drainTimeout)
		id, raw, err := conn.Receive(rctx)
		cancel()
		if err != nil {
			if errors.Is(err, dtclient.ErrSkippableFrame) {
				continue
			}
			if errors.Is(err, context.DeadlineExceeded) {
				// Idle: the digest is up to date. The expired read context has
				// closed the connection under us, so drop it for reattach.
				r.dropConn()
				return
			}
			// Real read error: the connection was already dead. Reattach once
			// (full-window replay + id dedup makes this lossless) and continue.
			r.dropConn()
			if reattached {
				return
			}
			reattached = true
			if err := r.Start(ctx); err != nil {
				return
			}
			continue
		}
		plain, err := r.session.Open(raw)
		if err != nil {
			continue // our own echoed beat or unreadable; skip
		}
		beat, err := Unmarshal(plain)
		if err != nil {
			continue
		}
		r.foldOne(id, beat)
	}
}

// State returns the current folded digest WITHOUT advancing the read cursor (a
// peek). Used by peer_state.
func (r *Runtime) State() (*Digest, error) {
	st, err := r.store.Load(r.channel)
	if err != nil {
		return nil, err
	}
	d := st.Digest
	return &d, nil
}

// Inbox returns the folded digest, advances the read cursor so a subsequent
// per-turn hook stays silent until something new arrives, and clears the
// transient lists (decisions, blockers, questions, divergence flags) now that
// they have been delivered. The plan survives: it is current state, not an
// event. Used by peer_inbox.
func (r *Runtime) Inbox() (*Digest, error) {
	st, err := r.store.Load(r.channel)
	if err != nil {
		return nil, err
	}
	d := st.Digest
	st.LastReadSeq = st.Digest.HighSeq
	st.Digest.ClearTransient()
	if err := r.store.Save(st); err != nil {
		return nil, err
	}
	return &d, nil
}

// ensureRunning (re)starts the background connection if it has dropped, so tools
// transparently reconnect and replay anything missed since the last HighSeq.
func (r *Runtime) ensureRunning(ctx context.Context) error {
	r.mu.Lock()
	running := r.running
	r.mu.Unlock()
	if running {
		return nil
	}
	return r.Start(ctx)
}
