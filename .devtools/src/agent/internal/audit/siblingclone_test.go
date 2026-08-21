package audit

import (
	"os"
	"path/filepath"
	"testing"
)

func writeTestCheckout(t *testing.T, root, origin string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	config := "[core]\n\tbare = false\n"
	if origin != "" {
		config += "[remote \"origin\"]\n\turl = " + origin + "\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n"
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "config"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

// A chat session records the folder it was born in and keeps writing that
// folder forever. Reopening it from a second clone of the same repository
// produced prompts stamped with the first clone's path, and they were dropped:
// measured on a real Codex session, two prompts typed while working in one
// clone were recorded against the other and never reached the register.
func TestPromptFromAnotherCloneOfTheSameRepositoryIsInScope(t *testing.T) {
	base := t.TempDir()
	const origin = "git@github.com:acme/project.git"
	here := writeTestCheckout(t, filepath.Join(base, "here"), origin)
	sibling := writeTestCheckout(t, filepath.Join(base, "sibling"), origin)

	if scope := classifyProviderCWD(sibling, here); scope != providerPathInside {
		t.Fatalf("scope = %v, want inside: a second clone is the same project", scope)
	}
	// A folder deeper inside the sibling counts too: a session can be opened in
	// a subdirectory.
	nested := filepath.Join(sibling, "src", "deep")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if scope := classifyProviderCWD(nested, here); scope != providerPathInside {
		t.Fatalf("nested scope = %v, want inside", scope)
	}
}

// The boundary that must not move: another project stays out.
func TestPromptFromADifferentRepositoryStaysOut(t *testing.T) {
	base := t.TempDir()
	here := writeTestCheckout(t, filepath.Join(base, "here"), "git@github.com:acme/project.git")
	other := writeTestCheckout(t, filepath.Join(base, "other"), "git@github.com:acme/something-else.git")

	if scope := classifyProviderCWD(other, here); scope != providerPathOutside {
		t.Fatalf("scope = %v, want outside: that is a different project", scope)
	}
}

// The safety property this whole feature turns on. Every repository generated
// from this template records the same compiled organization/project pair when
// it has no origin, so matching on anything but the real origin URL would make
// every generated repository a sibling of every other — the exact leak this
// project already suffered once.
func TestCheckoutsWithoutAnOriginAreNeverSiblings(t *testing.T) {
	base := t.TempDir()
	here := writeTestCheckout(t, filepath.Join(base, "here"), "")
	other := writeTestCheckout(t, filepath.Join(base, "other"), "")

	if sameRepositoryClone(other, here) {
		t.Fatal("two checkouts with no origin were treated as the same repository")
	}
	if scope := classifyProviderCWD(other, here); scope != providerPathOutside {
		t.Fatalf("scope = %v, want outside", scope)
	}

	// One-sided is not enough either.
	withOrigin := writeTestCheckout(t, filepath.Join(base, "with"), "git@github.com:acme/project.git")
	if sameRepositoryClone(withOrigin, here) || sameRepositoryClone(here, withOrigin) {
		t.Fatal("a checkout with no origin matched one that has an origin")
	}
}

// A path that is not in any repository this process can see is not a sibling,
// and is answered without guessing.
func TestPathOutsideAnyRepositoryIsNotASibling(t *testing.T) {
	base := t.TempDir()
	here := writeTestCheckout(t, filepath.Join(base, "here"), "git@github.com:acme/project.git")
	loose := filepath.Join(base, "loose")
	if err := os.MkdirAll(loose, 0o755); err != nil {
		t.Fatal(err)
	}
	if sameRepositoryClone(loose, here) {
		t.Fatal("a folder in no repository was treated as a clone of this one")
	}
}
