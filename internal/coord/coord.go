// Package coord is the coordination layer: the structured "beats" two agents
// exchange, and the folding of received beats into a small digest so an agent can
// learn its partner's state in one cheap read instead of replaying a transcript.
//
// A beat is deliberately one of a closed set of kinds. The closed enum is the
// mechanism that keeps the channel a signal, not a firehose: an agent cannot post
// free narration, only a plan, a decision, a blocker, a question, or a
// divergence-flag. The judgement of whether the partner is actually deviating is
// the agent's job (it reads the folded state against its own plan); this package
// only transports and folds, it does not judge.
package coord

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
)

// Kind is the closed set of beat kinds.
type Kind string

const (
	// KindPlan is the sender's current plan / slice of the work. Last one wins:
	// a new plan beat replaces the partner's known plan in the digest.
	KindPlan Kind = "plan"
	// KindDecision records a real choice made (e.g. "auth = Ed25519 challenge").
	KindDecision Kind = "decision"
	// KindBlocker records a real obstacle the partner should know about.
	KindBlocker Kind = "blocker"
	// KindQuestion asks the partner something.
	KindQuestion Kind = "question"
	// KindDivergence flags that the partner's declared state appears to contradict
	// the shared plan. The SENDER decides this (a model judgement); the channel
	// only carries the flag.
	KindDivergence Kind = "divergence-flag"
)

var validKinds = map[Kind]struct{}{
	KindPlan: {}, KindDecision: {}, KindBlocker: {},
	KindQuestion: {}, KindDivergence: {},
}

// Valid reports whether k is a known kind.
func (k Kind) Valid() bool { _, ok := validKinds[k]; return ok }

// Kinds returns the closed set, for help text and validation messages.
func Kinds() []Kind {
	out := make([]Kind, 0, len(validKinds))
	for k := range validKinds {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// Beat is the decrypted coordination message. It is what gets sealed into a
// doublethink envelope payload on send and recovered on receive. Seq and From are
// filled in by the transport/runtime, not the sender.
type Beat struct {
	Kind Kind   `json:"kind"`
	Body string `json:"body"`
	// TS is an ISO-8601 timestamp set by the sender's runtime.
	TS string `json:"ts"`
	// Seq is the channel's monotonic sequence for this beat (set on receive from
	// the broker's ordering; 0 if unknown). Used as the digest's read cursor.
	Seq int64 `json:"seq,omitempty"`
}

// Validate checks a beat before it is sent.
func (b *Beat) Validate() error {
	if !b.Kind.Valid() {
		return fmt.Errorf("invalid kind %q (want one of %v)", b.Kind, Kinds())
	}
	if b.Body == "" {
		return errors.New("empty body")
	}
	return nil
}

// Marshal serializes a beat to the bytes that get sealed as the envelope payload.
func (b *Beat) Marshal() ([]byte, error) { return json.Marshal(b) }

// Unmarshal parses a decrypted payload back into a beat.
func Unmarshal(data []byte) (*Beat, error) {
	var b Beat
	if err := json.Unmarshal(data, &b); err != nil {
		return nil, err
	}
	return &b, nil
}

// Digest is the folded view of the partner's state. It is intentionally small so
// injecting it into a turn or returning it from a tool never bloats context.
//
// Plan is last-write-wins (one current plan). Decisions/Blockers/Questions are the
// ones seen since the agent last drained, and divergence flags are surfaced
// prominently. HighSeq is the cursor: everything up to and including it has been
// folded.
type Digest struct {
	Plan        string   `json:"plan,omitempty"`
	Decisions   []string `json:"decisions,omitempty"`
	Blockers    []string `json:"blockers,omitempty"`
	Questions   []string `json:"questions,omitempty"`
	Divergences []string `json:"divergences,omitempty"`
	HighSeq     int64    `json:"high_seq"`
}

// Empty reports whether the digest carries nothing worth surfacing.
func (d *Digest) Empty() bool {
	return d.Plan == "" && len(d.Decisions) == 0 && len(d.Blockers) == 0 &&
		len(d.Questions) == 0 && len(d.Divergences) == 0
}

// maxListItems bounds each transient digest list (newest kept). The lists are
// cleared when the agent reads its inbox; the cap only guards against a burst or
// a full replay-window rebuild flooding an agent's context.
const maxListItems = 50

// Fold applies a batch of received beats onto a digest, updating the plan (last
// wins) and appending the rest. Beats with Seq <= the digest's HighSeq are skipped
// as already folded, so Fold is idempotent across reconnects/catch-up.
func (d *Digest) Fold(beats []*Beat) {
	for _, b := range beats {
		if b == nil {
			continue
		}
		if b.Seq != 0 && b.Seq <= d.HighSeq {
			continue
		}
		switch b.Kind {
		case KindPlan:
			d.Plan = b.Body
		case KindDecision:
			d.Decisions = trimList(append(d.Decisions, b.Body))
		case KindBlocker:
			d.Blockers = trimList(append(d.Blockers, b.Body))
		case KindQuestion:
			d.Questions = trimList(append(d.Questions, b.Body))
		case KindDivergence:
			d.Divergences = trimList(append(d.Divergences, b.Body))
		}
		if b.Seq > d.HighSeq {
			d.HighSeq = b.Seq
		}
	}
}

// trimList keeps the newest maxListItems entries.
func trimList(items []string) []string {
	if n := len(items); n > maxListItems {
		return items[n-maxListItems:]
	}
	return items
}

// ClearTransient drops the read-once lists (decisions, blockers, questions,
// divergence flags) after they have been delivered to the agent, keeping the plan
// (current state, last-write-wins) and the fold cursor. This is what peer_inbox's
// "mark it read" means: the next read starts from an empty slate instead of
// replaying weeks of history into the agent's context.
func (d *Digest) ClearTransient() {
	d.Decisions, d.Blockers, d.Questions, d.Divergences = nil, nil, nil, nil
}

// OneLine renders the digest as a single short line suitable for a per-turn hook
// injection. Returns "" when nothing is new, so the hook can stay silent.
func (d *Digest) OneLine() string {
	if d.Empty() {
		return ""
	}
	parts := make([]string, 0, 5)
	if len(d.Divergences) > 0 {
		parts = append(parts, fmt.Sprintf("%d divergence-flag(s)", len(d.Divergences)))
	}
	if d.Plan != "" {
		parts = append(parts, "partner plan: "+truncate(d.Plan, 80))
	}
	if len(d.Blockers) > 0 {
		parts = append(parts, fmt.Sprintf("%d blocker(s)", len(d.Blockers)))
	}
	if len(d.Decisions) > 0 {
		parts = append(parts, fmt.Sprintf("%d decision(s)", len(d.Decisions)))
	}
	if len(d.Questions) > 0 {
		parts = append(parts, fmt.Sprintf("%d question(s)", len(d.Questions)))
	}
	return "peer-sync: " + join(parts, "; ")
}

// truncate shortens s to at most n runes (rune-safe, so it never splits a
// multibyte UTF-8 character), appending an ellipsis when it cuts.
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	if n < 1 {
		return ""
	}
	return string(r[:n-1]) + "…"
}

func join(parts []string, sep string) string {
	out := ""
	for i, p := range parts {
		if i > 0 {
			out += sep
		}
		out += p
	}
	return out
}
