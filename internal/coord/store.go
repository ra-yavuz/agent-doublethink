package coord

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// Store persists a per-channel digest and the local config (account key, role,
// channel secret) under a base directory, typically ~/.claude-doublethink. It is
// the off-context buffer the background subscriber folds into and the hook reads
// from, so reads never touch an agent's context until a tool or hook admits them.
type Store struct {
	dir string
	mu  sync.Mutex
}

// State is the per-channel persisted state.
type State struct {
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
		return &State{Channel: channel}, nil
	}
	if err != nil {
		return nil, err
	}
	var st State
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, err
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
