package app

import "testing"

// Different projects must map to different active-marker files, so a channel set up
// in one project never surfaces in another (the core anti-pollution property).
func TestActivePathIsPerProject(t *testing.T) {
	dir := "/home/u/.agent-doublethink"
	a := ActivePath(dir, "/home/u/projectA")
	b := ActivePath(dir, "/home/u/projectB")
	if a == b {
		t.Fatalf("two projects must not share an active marker: %s == %s", a, b)
	}
	// Same project must be stable across calls.
	if a != ActivePath(dir, "/home/u/projectA") {
		t.Fatal("active path for the same project must be stable")
	}
}

// The marker name is fixed-length and filesystem-safe regardless of the project
// path (no slashes, no overlong names).
func TestActiveMarkerNameSafe(t *testing.T) {
	for _, p := range []string{"/", "/a/b/c/d/e/f/g", "relative/path", "C:\\win\\path"} {
		name := activeMarkerName(p)
		if len(name) == 0 || len(name) > 32 {
			t.Fatalf("marker name %q has bad length", name)
		}
		for _, r := range name {
			if r == '/' || r == '\\' {
				t.Fatalf("marker name %q contains a path separator", name)
			}
		}
	}
}

// AGENT_DOUBLETHINK_PROJECT overrides the detected project, for hosts that do not
// launch the server in the project directory.
func TestProjectKeyEnvOverride(t *testing.T) {
	t.Setenv("AGENT_DOUBLETHINK_PROJECT", "/explicit/project")
	if got := ProjectKey(); got != "/explicit/project" {
		t.Fatalf("env override ignored: got %q", got)
	}
}
