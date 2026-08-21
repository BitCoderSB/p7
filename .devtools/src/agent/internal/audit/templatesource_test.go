package audit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/acme/prompt-audit-template/internal/model"
)

// The checkout where this system is developed is the source every worker
// repository is generated from. A register published there is copied into all
// of them, which is how a maintainer's prompts once arrived in a project they
// never opened. Capture keeps working; only Git delivery stops.
func TestTemplateSourceCheckoutNeverDeliversItsPromptsToGit(t *testing.T) {
	useTestConfigDirectory(t)
	repository := newTestRepository(t, "http://localhost:8080", nil)
	enableTestLocalStore(t, repository)

	if err := os.MkdirAll(localStoreDir(repository.Root), 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(localStoreDir(repository.Root), templateSourceMarker)
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	repo, err := DiscoverRepository(repository.Root)
	if err != nil {
		t.Fatalf("discover repository: %v", err)
	}
	// The event must claim THIS repository. An event stamped with another one
	// is dropped by context validation before publication is even reached,
	// which would make this test pass with the guard removed — proving nothing.
	event := sampleEvent("hook-e-maintainer", "prompt del mantenedor de la plantilla")
	event.UserID = "user-1"
	event.Tool = model.ToolClaudeCode
	event.RepositoryName = repo.Name
	event.RepositoryRemote = repositoryRemoteForEvent(repo)
	if err := writeLocalEvent(repository.Root, event); err != nil {
		t.Fatalf("capture must keep working in the template checkout: %v", err)
	}

	if err := StageDirectRegistry(repository.Root); err != nil {
		t.Fatalf("delivery must decline quietly, not fail: %v", err)
	}
	if err := ReconcileRegistry(repository.Root); err != nil {
		t.Fatalf("reconciliation must decline quietly, not fail: %v", err)
	}

	if staged := runGit(t, repository.Root, "diff", "--cached", "--name-only"); strings.Contains(staged, "registry") {
		t.Fatalf("the template staged its own prompts: %q", staged)
	}
	if _, err := os.Stat(registryPath(repository.Root, "user-1")); !os.IsNotExist(err) {
		t.Fatalf("the template published a register: %v", err)
	}
	// The prompt is still recorded — privately, where Git never sees it.
	if _, err := os.Stat(authoritativePath(repository.Root, "user-1")); err != nil {
		t.Fatalf("the private backup lost the prompt: %v", err)
	}
}
