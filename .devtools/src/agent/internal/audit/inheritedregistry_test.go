package audit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/acme/prompt-audit-template/internal/model"
)

func writeTestRegistryFile(t *testing.T, repoRoot, userID string, events []model.Event) string {
	t.Helper()
	path := registryPath(repoRoot, userID)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create registry directory: %v", err)
	}
	if err := writeEventsFileAtomic(path, events); err != nil {
		t.Fatalf("write registry fixture: %v", err)
	}
	return path
}

func registryPrompts(t *testing.T, path string) []string {
	t.Helper()
	events, err := readEventsFile(path)
	if err != nil {
		t.Fatalf("read registry: %v", err)
	}
	prompts := make([]string, 0, len(events))
	for _, event := range events {
		prompts = append(prompts, event.Prompt)
	}
	return prompts
}

// A template that ever committed a register hands every repository generated
// from it somebody else's prompts. Every clone of this template records the
// same organization and project, so nothing in the stored fields tells them
// apart — but the commit an event names does, because this repository never
// contained it.
func TestActivationDiscardsPromptsInheritedFromTheTemplate(t *testing.T) {
	useTestConfigDirectory(t)
	repository := newTestRepository(t, "http://localhost:8080", nil)
	enableTestLocalStore(t, repository)

	local := strings.TrimSpace(runGit(t, repository.Root, "rev-parse", "HEAD"))

	inherited := sampleEvent("hook-e-inherited", "prompt de otro repositorio")
	inherited.CommitHash = "e5b5b5b5b5b5b5b5b5b5b5b5b5b5b5b5b5b5b5b5"
	mine := sampleEvent("hook-e-mine", "prompt de este repositorio")
	mine.CommitHash = local
	// A prompt sent before this repository had any commit carries no hash.
	// Absence is not evidence, so it stays.
	unstamped := sampleEvent("hook-e-unstamped", "prompt sin commit")
	unstamped.CommitHash = ""

	path := writeTestRegistryFile(t, repository.Root, "user-1",
		[]model.Event{inherited, mine, unstamped})

	discardInheritedRegistryEvents(repository.Root)

	kept := registryPrompts(t, path)
	for _, prompt := range kept {
		if prompt == inherited.Prompt {
			t.Fatalf("a prompt from another repository survived activation: %v", kept)
		}
	}
	if len(kept) != 2 {
		t.Fatalf("kept = %v, want the two prompts this repository can claim", kept)
	}
}

// The pass runs once. A later rebase or branch deletion can orphan a commit a
// legitimate prompt names, and re-running would then delete the worker's own
// work.
func TestInheritedPurgeRunsOncePerClone(t *testing.T) {
	useTestConfigDirectory(t)
	repository := newTestRepository(t, "http://localhost:8080", nil)
	enableTestLocalStore(t, repository)

	discardInheritedRegistryEvents(repository.Root)

	orphaned := sampleEvent("hook-e-orphaned", "prompt de una rama reescrita")
	orphaned.CommitHash = "d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4d4"
	path := writeTestRegistryFile(t, repository.Root, "user-1", []model.Event{orphaned})

	discardInheritedRegistryEvents(repository.Root)

	if kept := registryPrompts(t, path); len(kept) != 1 {
		t.Fatalf("a second pass deleted prompts it had already cleared: %v", kept)
	}
}

// A shallow clone is missing history by design, so a commit it cannot find
// proves nothing at all. Judging one would delete the worker's own prompts.
func TestInheritedPurgeLeavesShallowClonesAlone(t *testing.T) {
	useTestConfigDirectory(t)
	repository := newTestRepository(t, "http://localhost:8080", nil)
	enableTestLocalStore(t, repository)

	if err := os.WriteFile(
		filepath.Join(repository.Root, ".git", "shallow"),
		[]byte("f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0\n"),
		0o644,
	); err != nil {
		t.Fatalf("mark the clone shallow: %v", err)
	}

	unreachable := sampleEvent("hook-e-unreachable", "prompt fuera del historial truncado")
	unreachable.CommitHash = "c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3"
	path := writeTestRegistryFile(t, repository.Root, "user-1", []model.Event{unreachable})

	discardInheritedRegistryEvents(repository.Root)

	if kept := registryPrompts(t, path); len(kept) != 1 {
		t.Fatalf("a shallow clone lost prompts it could not have judged: %v", kept)
	}
	// Writing the one-shot marker here would mean the review never happens, so
	// a shallow clone would keep republishing an inherited register forever.
	marker := filepath.Join(localStoreDir(repository.Root), inheritedRegistryPurgeMarker)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a clone that could not judge marked the review as done")
	}
}

// Never destroy a prompt on the strength of one heuristic. A wrong call has to
// be recoverable, and the company has to be able to audit what was withheld.
func TestWithheldPromptsAreKeptInQuarantine(t *testing.T) {
	useTestConfigDirectory(t)
	repository := newTestRepository(t, "http://localhost:8080", nil)
	enableTestLocalStore(t, repository)

	inherited := sampleEvent("hook-e-inherited", "prompt de otro repositorio")
	inherited.CommitHash = "e5b5b5b5b5b5b5b5b5b5b5b5b5b5b5b5b5b5b5b5"
	writeTestRegistryFile(t, repository.Root, "user-1", []model.Event{inherited})

	discardInheritedRegistryEvents(repository.Root)

	entries, err := os.ReadDir(filepath.Join(localStoreDir(repository.Root), "quarantine"))
	if err != nil {
		t.Fatalf("nothing was quarantined: %v", err)
	}
	for _, entry := range entries {
		contents, err := os.ReadFile(filepath.Join(localStoreDir(repository.Root), "quarantine", entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(contents), inherited.Prompt) {
			return
		}
	}
	t.Fatalf("the withheld prompt is not recoverable from quarantine: %v", entries)
}
