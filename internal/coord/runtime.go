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

	mu      sync.Mutex
	conn    *dtclient.Conn
	session Session // sealing/opening, derived from secret+role
	running bool
	lastErr error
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
	return &Runtime{
		store:   store,
		client:  c,
		channel: st.Channel,
		secret:  st.Secret,
		role:    dtclient.Role(st.Role),
		session: sess,
	}, nil
}

// Start attaches the WebSocket (catching up from the digest's HighSeq) and spawns
// the background reader that folds inbound beats into the digest. It is idempotent:
// a second Start while running is a no-op.
func (r *Runtime) Start(ctx context.Context) error {
	r.mu.Lock()
	if r.running {
		r.mu.Unlock()
		return nil
	}
	r.mu.Unlock()

	st, err := r.store.Load(r.channel)
	if err != nil {
		return err
	}
	conn, err := r.client.Attach(ctx, r.channel, r.secret, st.Digest.HighSeq)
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
// lock semantics (load-modify-save). Seq is assigned monotonically from the stored
// HighSeq when the broker frame did not carry one, so ordering and idempotency hold.
func (r *Runtime) foldOne(beat *Beat) {
	st, err := r.store.Load(r.channel)
	if err != nil {
		return
	}
	if beat.Seq == 0 {
		beat.Seq = st.Digest.HighSeq + 1
	}
	st.Digest.Fold([]*Beat{beat})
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
// goroutine. A connection error ends the drain (the next tool call reconnects).
func (r *Runtime) Drain(ctx context.Context) {
	r.mu.Lock()
	conn := r.conn
	r.mu.Unlock()
	if conn == nil {
		return
	}
	for {
		rctx, cancel := context.WithTimeout(ctx, drainTimeout)
		raw, err := conn.Receive(rctx)
		cancel()
		if err != nil {
			if errors.Is(err, dtclient.ErrSkippableFrame) {
				continue
			}
			// Timeout (idle) or a real read error: stop draining. A genuine
			// connection drop is picked up and reconnected on the next tool call.
			return
		}
		plain, err := r.session.Open(raw)
		if err != nil {
			continue // our own echoed beat or unreadable; skip
		}
		beat, err := Unmarshal(plain)
		if err != nil {
			continue
		}
		r.foldOne(beat)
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

// Inbox returns the folded digest and advances the read cursor so a subsequent
// per-turn hook stays silent until something new arrives. Used by peer_inbox.
func (r *Runtime) Inbox() (*Digest, error) {
	st, err := r.store.Load(r.channel)
	if err != nil {
		return nil, err
	}
	d := st.Digest
	st.LastReadSeq = st.Digest.HighSeq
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
