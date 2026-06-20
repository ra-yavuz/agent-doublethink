package coord

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

// JoinString is the copy-paste blob shared between the two humans out of band. It
// carries the secret, so it is itself sensitive: it must travel over a trusted
// path, never the coordination channel itself.
type JoinString struct {
	Server  string `json:"server"`
	Channel string `json:"channel"`
	Secret  string `json:"secret"`
}

const joinPrefix = "cdt1:"

// Encode renders a JoinString as a single "cdt1:..." token.
func (j JoinString) Encode() string {
	b, _ := json.Marshal(j)
	return joinPrefix + base64.RawURLEncoding.EncodeToString(b)
}

// DecodeJoinString parses a "cdt1:..." token back into its fields.
func DecodeJoinString(s string) (JoinString, error) {
	var j JoinString
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, joinPrefix) {
		return j, fmt.Errorf("not a claude-doublethink join string (want %s prefix)", joinPrefix)
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(s, joinPrefix))
	if err != nil {
		return j, fmt.Errorf("corrupt join string: %w", err)
	}
	if err := json.Unmarshal(raw, &j); err != nil {
		return j, fmt.Errorf("corrupt join string: %w", err)
	}
	if j.Channel == "" || j.Secret == "" {
		return j, fmt.Errorf("join string missing channel or secret")
	}
	return j, nil
}
