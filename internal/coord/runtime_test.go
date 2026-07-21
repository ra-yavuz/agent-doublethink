package coord

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

// fakeSession passes payloads through unchanged, so tests exercise the fold path
// without real crypto.
type fakeSession struct{}

func (fakeSession) Seal(p []byte) ([]byte, error) { return p, nil }
func (fakeSession) Open(b []byte) ([]byte, error) { return b, nil }

type fakeFrame struct {
	id   string
	data []byte
}

// fakeConn replays a fixed frame list, then returns err forever.
type fakeConn struct {
	frames []fakeFrame
	i      int
	err    error
	closed bool
}

func (f *fakeConn) Publish(context.Context, []byte) error { return nil }
func (f *fakeConn) Receive(context.Context) (string, []byte, error) {
	if f.i < len(f.frames) {
		fr := f.frames[f.i]
		f.i++
		return fr.id, fr.data, nil
	}
	return "", nil, f.err
}
func (f *fakeConn) Close() error { f.closed = true; return nil }

func beatFrame(t *testing.T, id, body string) fakeFrame {
	t.Helper()
	b := &Beat{Kind: KindDecision, Body: body, TS: time.Now().UTC().Format(time.RFC3339)}
	data, err := b.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return fakeFrame{id: id, data: data}
}

func testRuntime(t *testing.T) (*Runtime, *Store) {
	t.Helper()
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st := &State{Server: "https://broker.test", Channel: "ch", Secret: "s3cret", Role: "a"}
	if err := store.Save(st); err != nil {
		t.Fatal(err)
	}
	rt, err := NewRuntime(store, st, fakeSession{})
	if err != nil {
		t.Fatal(err)
	}
	return rt, store
}

// A full-window replay must fold each envelope exactly once, even when the same
// envelope arrives again (broker catch-up has no cursor the client can use, so
// replays are the normal case, and envelope-id dedup is what keeps the digest
// duplicate-free).
func TestDrainDedupsReplayedEnvelopes(t *testing.T) {
	rt, store := testRuntime(t)
	conn := &fakeConn{
		frames: []fakeFrame{
			beatFrame(t, "id-1", "first"),
			beatFrame(t, "id-1", "first"), // replayed duplicate
			beatFrame(t, "id-2", "second"),
		},
		err: context.DeadlineExceeded,
	}
	rt.conn = conn
	rt.running = true

	rt.Drain(context.Background())

	st, err := store.Load("ch")
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Digest.Decisions) != 2 {
		t.Fatalf("want 2 decisions, got %d: %v", len(st.Digest.Decisions), st.Digest.Decisions)
	}
	if !st.Seen("id-1") || !st.Seen("id-2") {
		t.Fatalf("seen ids not recorded: %v", st.SeenIDs)
	}
	// The idle read deadline closes the websocket under us, so Drain must drop
	// the connection; keeping it "running" is how inbound used to wedge forever.
	if rt.running || rt.conn != nil {
		t.Fatal("Drain kept a dead connection after idle timeout")
	}
}

// A second Drain over the same (replayed) frames must fold nothing new.
func TestDrainIdempotentAcrossReconnects(t *testing.T) {
	rt, store := testRuntime(t)
	for range 2 {
		rt.conn = &fakeConn{
			frames: []fakeFrame{beatFrame(t, "id-1", "first"), beatFrame(t, "id-2", "second")},
			err:    context.DeadlineExceeded,
		}
		rt.running = true
		rt.Drain(context.Background())
	}
	st, err := store.Load("ch")
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Digest.Decisions) != 2 {
		t.Fatalf("want 2 decisions after two replays, got %d", len(st.Digest.Decisions))
	}
}

// A non-timeout read error means the connection died earlier (idle-dropped by
// the broker or an intermediary). Drain must reattach once and keep folding, so
// the tool call that triggered it still sees fresh data; outbound already healed
// itself this way and inbound must too.
func TestDrainReattachesOnceOnDeadConnection(t *testing.T) {
	rt, store := testRuntime(t)
	attaches := 0
	rt.attach = func(context.Context) (wsConn, error) {
		attaches++
		return &fakeConn{
			frames: []fakeFrame{beatFrame(t, "id-fresh", "after reconnect")},
			err:    context.DeadlineExceeded,
		}, nil
	}
	rt.conn = &fakeConn{err: errors.New("use of closed connection")}
	rt.running = true

	rt.Drain(context.Background())

	if attaches != 1 {
		t.Fatalf("want exactly 1 reattach, got %d", attaches)
	}
	st, err := store.Load("ch")
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Digest.Decisions) != 1 || st.Digest.Decisions[0] != "after reconnect" {
		t.Fatalf("beat after reconnect not folded: %v", st.Digest.Decisions)
	}
}

// Legacy state files (no schema_v) carry a digest accumulated through the old
// invented replay cursor: duplicated and skipped beats. Load must reset it so it
// is rebuilt cleanly from the broker's retained window.
func TestLoadMigratesLegacyState(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	legacy := &State{
		Server: "https://broker.test", Channel: "ch", Secret: "s", Role: "a",
		LastReadSeq: 660,
		Digest: Digest{
			Plan:      "stale plan",
			Decisions: []string{"dup", "dup"},
			HighSeq:   660,
		},
	} // SchemaV zero == what pre-v2 files look like on disk
	if err := store.Save(legacy); err != nil {
		t.Fatal(err)
	}

	st, err := store.Load("ch")
	if err != nil {
		t.Fatal(err)
	}
	if st.SchemaV != currentSchemaV {
		t.Fatalf("want schema %d, got %d", currentSchemaV, st.SchemaV)
	}
	if !st.Digest.Empty() || st.Digest.HighSeq != 0 || st.LastReadSeq != 0 || st.SeenIDs != nil {
		t.Fatalf("legacy digest not reset: %+v", st)
	}
	if st.Secret != "s" || st.Role != "a" || st.Server != "https://broker.test" {
		t.Fatal("migration must not touch the join config")
	}
}

// Inbox delivers the transient lists once, then clears them; the plan is current
// state and survives. This is what keeps weeks of history from replaying into
// the agent's context on every read.
func TestInboxClearsTransientKeepsPlan(t *testing.T) {
	rt, store := testRuntime(t)
	st, err := store.Load("ch")
	if err != nil {
		t.Fatal(err)
	}
	st.Digest = Digest{Plan: "current plan", Decisions: []string{"d1", "d2"}, Blockers: []string{"b1"}, HighSeq: 3}
	if err := store.Save(st); err != nil {
		t.Fatal(err)
	}

	d, err := rt.Inbox()
	if err != nil {
		t.Fatal(err)
	}
	if d.Plan != "current plan" || len(d.Decisions) != 2 || len(d.Blockers) != 1 {
		t.Fatalf("inbox must deliver the pending items: %+v", d)
	}

	st, err = store.Load("ch")
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Digest.Decisions) != 0 || len(st.Digest.Blockers) != 0 {
		t.Fatalf("transient lists must clear after inbox: %+v", st.Digest)
	}
	if st.Digest.Plan != "current plan" {
		t.Fatal("plan must survive inbox")
	}
	if st.LastReadSeq != 3 {
		t.Fatalf("read cursor not advanced: %d", st.LastReadSeq)
	}
}

func TestFoldCapsTransientLists(t *testing.T) {
	var d Digest
	for i := range maxListItems + 10 {
		d.Fold([]*Beat{{Kind: KindDecision, Body: fmt.Sprintf("d%d", i), Seq: int64(i + 1)}})
	}
	if len(d.Decisions) != maxListItems {
		t.Fatalf("want %d decisions, got %d", maxListItems, len(d.Decisions))
	}
	if d.Decisions[len(d.Decisions)-1] != fmt.Sprintf("d%d", maxListItems+9) {
		t.Fatal("cap must keep the newest entries")
	}
}

func TestMarkSeenCapsFIFO(t *testing.T) {
	var st State
	for i := range maxSeenIDs + 5 {
		st.MarkSeen(fmt.Sprintf("id%d", i))
	}
	if len(st.SeenIDs) != maxSeenIDs {
		t.Fatalf("want %d seen ids, got %d", maxSeenIDs, len(st.SeenIDs))
	}
	if st.Seen("id0") || !st.Seen(fmt.Sprintf("id%d", maxSeenIDs+4)) {
		t.Fatal("FIFO must evict oldest and keep newest")
	}
}
