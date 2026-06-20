package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// fakeHandler records calls and returns canned results.
type fakeHandler struct {
	joinArgs JoinArgs
	postKind string
	postBody string
}

func (f *fakeHandler) Join(_ context.Context, a JoinArgs) (string, error) {
	f.joinArgs = a
	return "joined " + a.Channel, nil
}
func (f *fakeHandler) Post(_ context.Context, kind, body string) (string, error) {
	f.postKind, f.postBody = kind, body
	return "posted " + kind, nil
}
func (f *fakeHandler) Inbox(context.Context) (string, error) { return "inbox-digest", nil }
func (f *fakeHandler) State(context.Context) (string, error) { return "state-digest", nil }

// drive sends one request line and returns the single response object.
func drive(t *testing.T, h Handler, reqLine string) map[string]any {
	t.Helper()
	var out bytes.Buffer
	s := NewServer(h, strings.NewReader(reqLine+"\n"), &out)
	if err := s.Serve(context.Background()); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	var resp map[string]any
	line := strings.TrimSpace(out.String())
	if line == "" {
		return nil
	}
	if err := json.Unmarshal([]byte(line), &resp); err != nil {
		t.Fatalf("response not JSON: %q (%v)", line, err)
	}
	return resp
}

func TestInitialize(t *testing.T) {
	resp := drive(t, &fakeHandler{}, `{"jsonrpc":"2.0","id":1,"method":"initialize"}`)
	res, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result: %v", resp)
	}
	if res["protocolVersion"] != protocolVersion {
		t.Fatalf("protocolVersion = %v", res["protocolVersion"])
	}
	si := res["serverInfo"].(map[string]any)
	if si["name"] != "claude-doublethink" {
		t.Fatalf("serverInfo.name = %v", si["name"])
	}
}

func TestToolsListHasFourTools(t *testing.T) {
	resp := drive(t, &fakeHandler{}, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	res := resp["result"].(map[string]any)
	tools := res["tools"].([]any)
	if len(tools) != 4 {
		t.Fatalf("expected 4 tools, got %d", len(tools))
	}
	names := map[string]bool{}
	for _, tl := range tools {
		names[tl.(map[string]any)["name"].(string)] = true
	}
	for _, want := range []string{"peer_join", "peer_post", "peer_inbox", "peer_state"} {
		if !names[want] {
			t.Fatalf("missing tool %q (have %v)", want, names)
		}
	}
}

func TestToolsCallJoin(t *testing.T) {
	f := &fakeHandler{}
	resp := drive(t, f, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"peer_join","arguments":{"channel":"c1","secret":"s1","ttl_sec":100}}}`)
	res := resp["result"].(map[string]any)
	content := res["content"].([]any)
	text := content[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "joined c1") {
		t.Fatalf("unexpected join result: %q", text)
	}
	if f.joinArgs.Channel != "c1" || f.joinArgs.Secret != "s1" || f.joinArgs.TTLSec != 100 {
		t.Fatalf("join args not threaded: %+v", f.joinArgs)
	}
}

func TestToolsCallPostThreadsArgs(t *testing.T) {
	f := &fakeHandler{}
	drive(t, f, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"peer_post","arguments":{"kind":"decision","body":"auth=ed25519"}}}`)
	if f.postKind != "decision" || f.postBody != "auth=ed25519" {
		t.Fatalf("post args not threaded: kind=%q body=%q", f.postKind, f.postBody)
	}
}

func TestUnknownMethodErrors(t *testing.T) {
	resp := drive(t, &fakeHandler{}, `{"jsonrpc":"2.0","id":5,"method":"does/not/exist"}`)
	e, ok := resp["error"].(map[string]any)
	if !ok {
		t.Fatalf("expected error, got %v", resp)
	}
	if int(e["code"].(float64)) != -32601 {
		t.Fatalf("expected -32601, got %v", e["code"])
	}
}

func TestNotificationGetsNoResponse(t *testing.T) {
	// No id => notification => no response written.
	resp := drive(t, &fakeHandler{}, `{"jsonrpc":"2.0","method":"initialize"}`)
	if resp != nil {
		t.Fatalf("notification should yield no response, got %v", resp)
	}
}
