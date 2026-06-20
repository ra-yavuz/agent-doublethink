package coord

import (
	"context"
	"errors"

	"github.com/ra-yavuz/agent-doublethink/internal/dtclient"
	cc "github.com/ra-yavuz/doublethink/pkg/clientcrypto"
)

// DefaultServer is the public doublethink broker the tool targets when the user
// does not bring their own instance.
const DefaultServer = "https://api.caleidoscode.io"

// JoinResult reports what the join flow did.
type JoinResult struct {
	Channel string
	Role    string // "a" (created) or "b" (joined)
	Created bool   // true if THIS client created the channel
	Server  string
	TTLSec  int64
}

// Join is the full create-or-join flow with auto role discovery:
//
//  1. Ensure an account key exists (mint one if the state has none and no admin
//     key is supplied), because retained channels require an account.
//  2. POST /channel: 200 -> we created it -> Role A; 409 -> it existed -> Role B.
//  3. Persist server/channel/secret/role/account into the store.
//
// ttlSec is the requested retention window. If it exceeds the broker's public
// ceiling the broker caps it, unless adminKey is set (own/admin instance), which is
// sent as a Bearer token to authorize a longer window. server may be "" to use the
// public default.
func Join(ctx context.Context, store *Store, server, channel, secret string, ttlSec int64, adminKey string) (*JoinResult, error) {
	if channel == "" || secret == "" {
		return nil, errors.New("channel and secret are required")
	}
	if server == "" {
		server = DefaultServer
	}

	st, err := store.Load(channel)
	if err != nil {
		return nil, err
	}
	st.Server = server
	st.Secret = secret

	client := dtclient.New(server)
	client.AdminKey = adminKey
	client.AccountID = st.AccountID
	client.AccountKey = st.AccountKey

	// No account is minted: the broker grants anonymous retained, end-to-end-encrypted
	// channels up to the public 7-day maximum, which is exactly what a coordination
	// channel needs. An account or admin key is used only if one was already stored or
	// supplied (to lift the window beyond the public maximum on a self-hosted broker).

	// Role is established ONCE, on the first join, from the broker's create-vs-exists
	// answer (200 created => A, 409 exists => B). It must then stay stable: a later
	// re-join (e.g. when a fresh MCP process reattaches before reading the inbox) would
	// always see "exists" and, if we recomputed, flip the creator's role from A to B,
	// after which it would derive the wrong direction keys and fail to decrypt its
	// partner's messages. So if a role is already stored for this channel, keep it and
	// do not call CreateOrJoin again.
	created := false
	if st.Role == "" {
		role, err := client.CreateOrJoin(ctx, channel, secret, ttlSec)
		if err != nil {
			return nil, err
		}
		st.Role = string(role)
		created = role == cc.RoleA
		if err := store.Save(st); err != nil {
			return nil, err
		}
	}

	return &JoinResult{
		Channel: channel,
		Role:    st.Role,
		Created: created,
		Server:  server,
		TTLSec:  ttlSec,
	}, nil
}

// SessionFor builds the sealing session for a stored channel from its secret+role.
func SessionFor(secret, role string) (Session, error) {
	s, err := cc.NewSession(secret, cc.Role(role))
	if err != nil {
		return nil, err
	}
	return s, nil // *clientcrypto.Session satisfies the Session interface (Seal/Open)
}
