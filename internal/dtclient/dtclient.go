// Package dtclient is a minimal doublethink client for the coordination MCP.
//
// It speaks exactly the parts of the doublethink HTTP + WebSocket API that two
// agents coordinating over a private channel need:
//
//   - mint a free account key (POST /account) so retained channels are allowed,
//   - create-or-join a retained, end-to-end-encrypted channel (POST /channel),
//     using the broker's 200-created / 409-exists answer as the ROLE ORACLE:
//     the side that creates the channel is Role A, the side that finds it already
//     exists is Role B. The create is atomic in the broker, so a simultaneous
//     race still yields exactly one A and one B,
//   - attach over WebSocket (/ws), answer the shared-secret challenge, catch up on
//     missed messages, then stream live, publishing and receiving opaque ciphertext.
//
// All payload encryption/decryption is done by the caller with the shared secret S
// and the role this package discovered; the broker only ever sees ciphertext.
package dtclient

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"
	cc "github.com/ra-yavuz/doublethink/pkg/clientcrypto"
)

// Role mirrors the doublethink client role. RoleA created the channel; RoleB joined.
type Role = cc.Role

const (
	RoleA = cc.RoleA
	RoleB = cc.RoleB
)

// Client talks to one doublethink broker.
type Client struct {
	// HTTPBase is the broker's HTTP base URL, e.g. https://api.caleidoscode.io.
	HTTPBase string
	// AccountID and AccountKey authenticate retained-channel creation. Empty until
	// MintAccount runs (or they are supplied from saved config).
	AccountID  string
	AccountKey string
	// AdminKey, when set, is sent as a Bearer token for admin operations (only
	// needed to exceed the public retention ceiling). Normal channels never use it.
	AdminKey string

	hc *http.Client
}

// New returns a Client for the given broker base URL (no trailing slash required).
func New(httpBase string) *Client {
	return &Client{
		HTTPBase: strings.TrimRight(httpBase, "/"),
		hc:       &http.Client{Timeout: 30 * time.Second},
	}
}

// MintAccount creates a fresh broker account and stores its API key on the Client.
// It is OPTIONAL and unused by the default coordination flow: the broker grants
// anonymous retained channels up to its public 7-day maximum without an account. An
// account only lifts the per-account storage quota above the anonymous per-channel
// cap, which a coordination channel does not need. Kept for callers / self-hosters
// who do want account-attributed channels. The key is returned once and is not
// recoverable, so the caller should persist it.
func (c *Client) MintAccount(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.HTTPBase+"/account", nil)
	if err != nil {
		return err
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("POST /account: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotImplemented {
		return errors.New("this broker does not offer accounts (retained channels unavailable)")
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("POST /account: unexpected status %d", resp.StatusCode)
	}
	var out struct {
		Account string `json:"account"`
		APIKey  string `json:"api_key"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return fmt.Errorf("decoding account: %w", err)
	}
	if out.Account == "" || out.APIKey == "" {
		return errors.New("broker returned an empty account or key")
	}
	c.AccountID, c.AccountKey = out.Account, out.APIKey
	return nil
}

// channelReq is the POST /channel body. retain + auth_key make a retained,
// end-to-end-encrypted channel; ttl_sec requests a retention window (capped by the
// broker to its public maximum, currently 7 days).
type channelReq struct {
	Channel string `json:"channel"`
	AuthKey string `json:"auth_key"`
	Retain  bool   `json:"retain"`
	TTLSec  int64  `json:"ttl_sec,omitempty"`
}

// CreateOrJoin creates a retained E2E channel, or detects that it already exists,
// and returns the discovered role. This is the auto role-discovery the whole design
// rests on:
//
//   - HTTP 200 (broker created the channel) -> this client is RoleA.
//   - HTTP 409 (the channel already existed) -> this client is RoleB.
//
// secret is the shared secret S; only a verifier (K_auth) is sent to the broker,
// never S itself. ttlSec is the requested retention window in seconds (the broker
// caps it at its public maximum, currently 7 days).
//
// No account is required: the broker grants anonymous retained, end-to-end-encrypted
// channels (capped at the 7-day public maximum and a per-channel ring buffer). An
// account key or admin key is sent only when present, to lift the window beyond the
// public maximum on an account-bearing or self-hosted broker.
func (c *Client) CreateOrJoin(ctx context.Context, channel, secret string, ttlSec int64) (Role, error) {
	regKey, err := cc.RegistrationKey(secret)
	if err != nil {
		return "", fmt.Errorf("deriving registration key: %w", err)
	}
	body, err := json.Marshal(channelReq{
		Channel: channel, AuthKey: regKey, Retain: true, TTLSec: ttlSec,
	})
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.HTTPBase+"/channel", strings.NewReader(string(body)))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	// Anonymous is allowed (capped tier). An account key, if present, attributes the
	// channel to that account and lifts the per-channel quota; an admin key raises
	// limits / the TTL ceiling on a self-hosted or admin broker.
	if c.AccountKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.AccountKey)
		req.Header.Set("X-Doublethink-Account", c.AccountID)
	}
	if c.AdminKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.AdminKey)
	}

	resp, err := c.hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("POST /channel: %w", err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		// We created it: we are the channel's first party, Role A.
		return RoleA, nil
	case http.StatusConflict:
		// It already existed: the other side created it, so we are Role B.
		return RoleB, nil
	case http.StatusUnauthorized:
		return "", errors.New("broker rejected the credentials (the account or admin key is invalid)")
	case http.StatusTooManyRequests:
		return "", errors.New("broker quota reached (too many channels or requests)")
	default:
		return "", fmt.Errorf("POST /channel: unexpected status %d", resp.StatusCode)
	}
}

// wsHandshake / wsChallenge / wsAuth / wsResult mirror doublethink's /ws framing.
type wsHandshake struct {
	Channel  string `json:"channel"`
	AfterSeq int64  `json:"after_seq,omitempty"`
}
type wsChallenge struct {
	Challenge string `json:"challenge"`
}
type wsAuth struct {
	Response string `json:"response"`
}
type wsResult struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// wsURL converts the HTTP base to a ws(s):// /ws endpoint.
func (c *Client) wsURL() (string, error) {
	u, err := url.Parse(c.HTTPBase)
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	default:
		return "", fmt.Errorf("unsupported broker scheme %q", u.Scheme)
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/ws"
	return u.String(), nil
}

// envelope is doublethink's fixed wire message. The broker routes on
// channel/type/id/ts and treats payload opaquely; it REJECTS any frame that is not
// a valid envelope, so a sealed beat must be wrapped in one (with the sealed bytes
// base64-encoded into payload, matching the reference browser client) rather than
// sent raw. payload is a JSON string here (base64 of the ciphertext) so the whole
// envelope is valid JSON.
type envelope struct {
	Channel string `json:"channel"`
	Type    string `json:"type"`
	ID      string `json:"id"`
	Payload string `json:"payload"`
	TS      string `json:"ts"`
}

// Conn is an authenticated, attached WebSocket to one private channel. It carries
// the channel id so Publish can build a correctly-addressed envelope.
type Conn struct {
	ws      *websocket.Conn
	channel string
}

// Attach opens the WebSocket, runs the shared-secret challenge/response for the
// channel, and asks the broker to replay anything after afterSeq before live
// frames. On success the returned Conn is ready for Publish/Receive.
func (c *Client) Attach(ctx context.Context, channel, secret string, afterSeq int64) (*Conn, error) {
	endpoint, err := c.wsURL()
	if err != nil {
		return nil, err
	}
	ws, _, err := websocket.Dial(ctx, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("ws dial: %w", err)
	}

	// 1. Send the handshake (channel + catch-up cursor).
	if err := writeJSON(ctx, ws, wsHandshake{Channel: channel, AfterSeq: afterSeq}); err != nil {
		ws.Close(websocket.StatusInternalError, "handshake")
		return nil, err
	}
	// 2. Read the broker's random challenge.
	var ch wsChallenge
	if err := readJSON(ctx, ws, &ch); err != nil {
		ws.Close(websocket.StatusInternalError, "challenge")
		return nil, err
	}
	challenge, err := base64.StdEncoding.DecodeString(ch.Challenge)
	if err != nil {
		ws.Close(websocket.StatusInternalError, "bad challenge")
		return nil, fmt.Errorf("decoding challenge: %w", err)
	}
	// 3. Answer it with a response only a holder of S can compute.
	resp, err := cc.ChallengeResponse(secret, challenge)
	if err != nil {
		ws.Close(websocket.StatusInternalError, "response")
		return nil, err
	}
	if err := writeJSON(ctx, ws, wsAuth{Response: base64.StdEncoding.EncodeToString(resp)}); err != nil {
		ws.Close(websocket.StatusInternalError, "auth")
		return nil, err
	}
	// 4. Read the admission result.
	var res wsResult
	if err := readJSON(ctx, ws, &res); err != nil {
		ws.Close(websocket.StatusInternalError, "result")
		return nil, err
	}
	if !res.OK {
		ws.Close(websocket.StatusPolicyViolation, "not authorized")
		return nil, errors.New("broker did not authorize attach (wrong secret?)")
	}
	return &Conn{ws: ws, channel: channel}, nil
}

// Publish wraps already-sealed ciphertext in a doublethink envelope (type
// "progress", a random id, base64 payload) and sends it. The broker stores and
// relays the envelope opaquely; it never sees the plaintext inside the payload.
func (cn *Conn) Publish(ctx context.Context, ciphertext []byte) error {
	id, err := randID()
	if err != nil {
		return err
	}
	env := envelope{
		Channel: cn.channel,
		Type:    "progress",
		ID:      id,
		Payload: base64.StdEncoding.EncodeToString(ciphertext),
		TS:      time.Now().UTC().Format(time.RFC3339Nano),
	}
	b, err := json.Marshal(env)
	if err != nil {
		return err
	}
	wctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return cn.ws.Write(wctx, websocket.MessageText, b)
}

// Receive blocks for the next inbound frame (catch-up or live), parses the
// envelope, and returns the envelope id plus the decoded sealed ciphertext bytes
// (the base64 payload, decoded). The id is the publisher's random envelope id;
// the broker replays stored frames verbatim and never exposes its own sequence
// numbers, so the id is the only stable identity a client has for replay
// deduplication. The caller decrypts with its recv key. Broker control/error
// frames (which carry a non-decodable or empty payload) are surfaced as an error
// so the caller can skip them.
func (cn *Conn) Receive(ctx context.Context) (string, []byte, error) {
	_, data, err := cn.ws.Read(ctx)
	if err != nil {
		return "", nil, err
	}
	var env envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return "", nil, fmt.Errorf("%w: not an envelope: %v", ErrSkippableFrame, err)
	}
	if env.Type == "error" {
		return "", nil, fmt.Errorf("%w: broker error frame: %s", ErrSkippableFrame, env.Payload)
	}
	if env.Payload == "" {
		return "", nil, fmt.Errorf("%w: empty payload", ErrSkippableFrame)
	}
	sealed, err := base64.StdEncoding.DecodeString(env.Payload)
	if err != nil {
		return "", nil, fmt.Errorf("%w: payload not base64: %v", ErrSkippableFrame, err)
	}
	return env.ID, sealed, nil
}

// ErrSkippableFrame marks an inbound frame that is content-level malformed or a
// broker control/error frame, as opposed to a fatal connection error. The caller
// should skip it and keep reading (errors.Is(err, ErrSkippableFrame)).
var ErrSkippableFrame = errors.New("skippable frame")

// randID returns a short random envelope id.
func randID() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}

// Close tears down the WebSocket.
func (cn *Conn) Close() error {
	return cn.ws.Close(websocket.StatusNormalClosure, "bye")
}

func writeJSON(ctx context.Context, ws *websocket.Conn, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	wctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return ws.Write(wctx, websocket.MessageText, b)
}

func readJSON(ctx context.Context, ws *websocket.Conn, v any) error {
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_, data, err := ws.Read(rctx)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}
