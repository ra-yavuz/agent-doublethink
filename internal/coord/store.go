package coord

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// Store persists a per-channel digest and the local config (account key, role,
// channel secret) under a base directory, typically ~/.agent-doublethink. It is
// the off-context buffer the background subscriber folds into and the hook reads
// from, so reads never touch an agent's context until a tool or hook admits them.
type Store struct {
	dir string
	mu  sync.Mutex
}

// currentSchemaV is the on-disk state schema version. Version 2 introduced
// envelope-id replay deduplication (SeenIDs): the broker never exposes its
// sequence numbers to clients, so a pre-v2 digest was accumulated through an
// unreliable, locally-invented replay cursor that both duplicated and skipped
// beats. Load resets such a digest so it is rebuilt cleanly from the broker's
// retained window.
const currentSchemaV = 2

// maxSeenIDs bounds the seen-envelope-id FIFO. It must be at least the broker's
// catch-up replay cap (1000), so every id that can still be replayed is still in
// the set; 2048 leaves comfortable slack.
const maxSeenIDs = 2048

// State is the per-channel persisted state.
type State struct {
	SchemaV    int    `json:"schema_v,omitempty"`
	Server     string `json:"server"`
	Channel    string `json:"channel"`
	Secret     string `json:"secret"`
	Role       string `json:"role"`
	AccountID  string `json:"account_id,omitempty"`
	AccountKey string `json:"account_key,omitempty"`
	// LastReadSeq is the cursor the per-turn hook has already shown the agent, so
	// the hook stays silent when nothing is new since the last turn. Distinct from
	// the digest's HighSeq (what has been folded), so folding and "shown to user"
	// advance independently.
	LastReadSeq int64  `json:"last_read_seq"`
	Digest      Digest `json:"digest"`
	// SeenIDs is a FIFO (oldest first) of envelope ids already folded into the
	// digest. Catch-up always replays from the start of the retained window (the
	// broker offers no usable resume cursor), and this set is what keeps replayed
	// beats from folding twice.
	SeenIDs []string `json:"seen_ids,omitempty"`
}

// Seen reports whether an envelope id has already been folded.
func (st *State) Seen(id string) bool {
	for _, s := range st.SeenIDs {
		if s == id {
			return true
		}
	}
	return false
}

// MarkSeen records an envelope id, evicting the oldest beyond maxSeenIDs.
func (st *State) MarkSeen(id string) {
	st.SeenIDs = append(st.SeenIDs, id)
	if n := len(st.SeenIDs); n > maxSeenIDs {
		st.SeenIDs = append([]string(nil), st.SeenIDs[n-maxSeenIDs:]...)
	}
}

// NewStore returns a Store rooted at dir, creating it (0700) if missing.
func NewStore(dir string) (*Store, error) {
	if dir == "" {
		return nil, errors.New("empty store dir")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Store{dir: dir}, nil
}

func (s *Store) path(channel string) string {
	// One file per channel; channel ids are filesystem-safe in practice, but
	// base-name them defensively against path separators.
	return filepath.Join(s.dir, "channel-"+filepath.Base(channel)+".json")
}

// Load reads the state for a channel. A missing file yields a zero State with the
// channel set and no error (first use).
func (s *Store) Load(channel string) (*State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := os.ReadFile(s.path(channel))
	if errors.Is(err, os.ErrNotExist) {
		return &State{Channel: channel, SchemaV: currentSchemaV}, nil
	}
	if err != nil {
		return nil, err
	}
	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, err
	}
	if st.SchemaV < currentSchemaV {
		// Pre-v2 digest: built through the unreliable invented replay cursor
		// (duplicated and skipped beats). Drop it and the hook cursor; the next
		// attach rebuilds both cleanly from the broker's retained window.
		st.Digest = Digest{}
		st.LastReadSeq = 0
		st.SeenIDs = nil
		st.SchemaV = currentSchemaV
	}
	return &st, nil
}

// Save writes the state atomically (temp file + rename) so a crash mid-write never
// leaves a truncated digest.
func (s *Store) Save(st *State) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st.Channel == "" {
		return errors.New("state has no channel")
	}
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	final := s.path(st.Channel)
	tmp, err := os.CreateTemp(s.dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op after a successful rename
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, final)
}
