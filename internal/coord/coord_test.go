package coord

import (
	"path/filepath"
	"testing"
)

func TestKindValidity(t *testing.T) {
	for _, k := range Kinds() {
		if !k.Valid() {
			t.Fatalf("Kinds() returned invalid kind %q", k)
		}
	}
	if Kind("rumor").Valid() {
		t.Fatal("unknown kind reported valid")
	}
}

func TestBeatRoundTrip(t *testing.T) {
	b := &Beat{Kind: KindDecision, Body: "auth = Ed25519", TS: "2026-06-20T00:00:00Z", Seq: 7}
	if err := b.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	data, err := b.Marshal()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	got, err := Unmarshal(data)
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.Kind != b.Kind || got.Body != b.Body || got.Seq != b.Seq {
		t.Fatalf("round-trip mismatch: %+v vs %+v", got, b)
	}
}

func TestFoldLastWinsAndIdempotent(t *testing.T) {
	var d Digest
	d.Fold([]*Beat{
		{Kind: KindPlan, Body: "first plan", Seq: 1},
		{Kind: KindDecision, Body: "d1", Seq: 2},
		{Kind: KindPlan, Body: "second plan", Seq: 3},
		{Kind: KindBlocker, Body: "b1", Seq: 4},
	})
	if d.Plan != "second plan" {
		t.Fatalf("plan should be last-wins, got %q", d.Plan)
	}
	if len(d.Decisions) != 1 || len(d.Blockers) != 1 {
		t.Fatalf("unexpected counts: %+v", d)
	}
	if d.HighSeq != 4 {
		t.Fatalf("HighSeq = %d, want 4", d.HighSeq)
	}

	// Re-folding the same (and earlier) beats must change nothing (idempotent).
	d.Fold([]*Beat{
		{Kind: KindDecision, Body: "d1", Seq: 2},
		{Kind: KindPlan, Body: "first plan", Seq: 1},
	})
	if len(d.Decisions) != 1 || d.Plan != "second plan" || d.HighSeq != 4 {
		t.Fatalf("fold not idempotent: %+v", d)
	}
}

func TestOneLineSilentWhenEmpty(t *testing.T) {
	var d Digest
	if got := d.OneLine(); got != "" {
		t.Fatalf("empty digest should render empty, got %q", got)
	}
	d.Fold([]*Beat{{Kind: KindDivergence, Body: "auth scheme drift", Seq: 1}})
	if got := d.OneLine(); got == "" {
		t.Fatal("non-empty digest rendered empty")
	}
}

func TestTruncateRuneSafe(t *testing.T) {
	// Multibyte input must not be split mid-rune.
	s := "über-coördination-naïve-façade-Москва-plan"
	out := truncate(s, 10)
	if !utf8ValidLen(out) {
		t.Fatalf("truncate produced invalid UTF-8: %q", out)
	}
}

func utf8ValidLen(s string) bool {
	for _, r := range s {
		if r == '�' {
			return false
		}
	}
	return true
}

func TestStoreRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "store")
	st, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	loaded, err := st.Load("proj/coord")
	if err != nil {
		t.Fatalf("Load (fresh): %v", err)
	}
	if loaded.Channel != "proj/coord" {
		t.Fatalf("fresh load channel = %q", loaded.Channel)
	}
	loaded.Secret = "s3cr3t"
	loaded.Role = "a"
	loaded.Digest.Fold([]*Beat{{Kind: KindPlan, Body: "the plan", Seq: 1}})
	if err := st.Save(loaded); err != nil {
		t.Fatalf("Save: %v", err)
	}
	again, err := st.Load("proj/coord")
	if err != nil {
		t.Fatalf("Load (saved): %v", err)
	}
	if again.Secret != "s3cr3t" || again.Role != "a" || again.Digest.Plan != "the plan" {
		t.Fatalf("persisted state mismatch: %+v", again)
	}
}
