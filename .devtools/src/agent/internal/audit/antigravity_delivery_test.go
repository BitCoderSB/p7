package audit

import (
	"strings"
	"testing"

	"github.com/acme/prompt-audit-template/internal/model"
)

// Antigravity has no hook, so the commit is its only path into the register.
// Sweeping it in the background meant the prompts of the very session that
// triggered the commit landed in the NEXT commit instead. Measured on a real
// clone before this changed: commit 1 carried none of them, commit 2 carried
// all five.
func TestCommitDeliverySweepsAntigravitySynchronously(t *testing.T) {
	useTestConfigDirectory(t)
	repository := newTestRepository(t, "http://localhost:8080", nil)
	enableTestLocalStore(t, repository)

	const recovered = "prompt recuperado durante el commit"

	// Stand in for the scanner: record that delivery waited for it, and store
	// the prompt it would have recovered.
	swept := false
	previous := sweepHistoriesBeforeDelivery
	sweepHistoriesBeforeDelivery = func(target RepositoryInfo) {
		swept = true
		event := sampleEvent("antigravity-h-commit-sweep", recovered)
		event.Tool = model.ToolAntigravity
		event.UserID = localUserID(event.UserEmail)
		event.RepositoryName = target.Name
		event.RepositoryRemote = repositoryRemoteForEvent(target)
		if err := writeLocalEvent(target.Root, event); err != nil {
			t.Errorf("the sweep could not store its event: %v", err)
		}
	}
	t.Cleanup(func() { sweepHistoriesBeforeDelivery = previous })

	if err := StageDirectRegistry(repository.Root); err != nil {
		t.Fatalf("StageDirectRegistry: %v", err)
	}
	if !swept {
		t.Fatal("commit-time delivery must sweep Antigravity before publishing")
	}

	// The decisive part: the prompt must be in THIS staged registry, not in the
	// one after it.
	staged := runGit(t, repository.Root, "diff", "--cached", "--name-only")
	if !strings.Contains(staged, ".devtools/registry/") {
		t.Fatalf("the registry was not staged: %q", staged)
	}
	events, err := readRegistryEvents(repository.Root)
	if err != nil {
		t.Fatalf("read registry: %v", err)
	}
	for _, event := range events {
		if event.Tool == model.ToolAntigravity && event.Prompt == recovered {
			return
		}
	}
	t.Fatalf("the swept Antigravity prompt is missing from this commit: %#v", events)
}

// Recovery is a safety net, not a gate: a sweep that finds nothing, or fails
// outright, must never change the outcome of a commit.
func TestCommitDeliverySurvivesAFailingAntigravitySweep(t *testing.T) {
	useTestConfigDirectory(t)
	repository := newTestRepository(t, "http://localhost:8080", nil)
	enableTestLocalStore(t, repository)

	previous := sweepHistoriesBeforeDelivery
	sweepHistoriesBeforeDelivery = func(RepositoryInfo) {
		// Production records the failure and swallows it; this stands in for a
		// scanner that could read nothing at all.
	}
	t.Cleanup(func() { sweepHistoriesBeforeDelivery = previous })

	if err := StageDirectRegistry(repository.Root); err != nil {
		t.Fatalf("a failing sweep must not fail delivery: %v", err)
	}
}
