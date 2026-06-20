package app

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// ProjectKey identifies the project the agent is working in, so a coordination
// channel is scoped to ONE project and other work cannot see it. It is the git
// repository root of the current working directory when there is one (so any
// subdirectory of a repo maps to the same project), otherwise the working directory
// itself. The AGENT_DOUBLETHINK_PROJECT env var overrides it for cases where the
// host does not launch the MCP server in the project directory.
//
// Scoping matters because the store is shared per user: without it, a channel set up
// for project X would surface (via peer_inbox and the per-turn hook) while the agent
// is working in project Y. Keying the "active channel" pointer by project prevents
// that cross-project pollution. The shared secret already prevents cross-PAIR
// access; this prevents cross-PROJECT bleed for the same user.
func ProjectKey() string {
	if p := os.Getenv("AGENT_DOUBLETHINK_PROJECT"); p != "" {
		return p
	}
	cwd, err := os.Getwd()
	if err != nil || cwd == "" {
		return "."
	}
	if root := gitRoot(cwd); root != "" {
		return root
	}
	return cwd
}

// gitRoot returns the git repository root containing dir, or "" if dir is not in a
// git work tree. It shells out to git (already required to use these tools in a repo)
// and falls back silently when git is absent or dir is not a repo.
func gitRoot(dir string) string {
	cmd := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// activeMarkerName is the per-project filename that records which channel is active
// for a given project. Different projects get different markers, so the active
// channel never leaks across projects. The project path is hashed (not embedded) so
// the filename is fixed-length and filesystem-safe regardless of the path.
func activeMarkerName(projectKey string) string {
	sum := sha256.Sum256([]byte(projectKey))
	return "active-" + hex.EncodeToString(sum[:])[:16]
}

// ActivePath returns the per-project active-channel marker path under storeDir.
func ActivePath(storeDir, projectKey string) string {
	return filepath.Join(storeDir, activeMarkerName(projectKey))
}
