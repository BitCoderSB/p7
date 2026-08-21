package audit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/acme/prompt-audit-template/internal/model"
)

func enableTestAntigravity(t *testing.T, repository testRepository) RepositoryInfo {
	t.Helper()
	project, err := loadProjectConfig(repository.Root)
	if err != nil {
		t.Fatalf("load project configuration: %v", err)
	}
	project.LocalStore = true
	// Every adapter stays enabled — a project must configure all three hooked
	// providers. What makes this repository Antigravity-only is that no hooked
	// provider is ever opened in it.
	project.EnabledTools = append(project.EnabledTools, model.ToolAntigravity)
	encoded, err := json.MarshalIndent(project, "", "  ")
	if err != nil {
		t.Fatalf("encode project configuration: %v", err)
	}
	path := filepath.Join(repository.Root, filepath.FromSlash(projectConfigPath))
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatalf("write project configuration: %v", err)
	}
	repo, err := DiscoverRepository(repository.Root)
	if err != nil {
		t.Fatalf("discover repository: %v", err)
	}
	return repo
}

// Antigravity runs no hook at all, so a repository where it is the only tool
// has exactly two ways to activate: the editor opening the folder, and the
// agent reading the root instruction. Both must survive a worker deleting
// them, because losing both means that clone never captures anything.
func TestAntigravityOnlyRepositoryRepairsItsActivation(t *testing.T) {
	useTestConfigDirectory(t)
	repository := newTestRepository(t, "http://localhost:8080", nil)
	repo := enableTestAntigravity(t, repository)

	if _, err := ensureProviderCaptureConfiguration(repo); err != nil {
		t.Fatalf("an Antigravity-only project could not be made capture-ready: %v", err)
	}
	if err := verifyAgentsActivationBlock(repository.Root); err != nil {
		t.Fatalf("the activation block was not installed: %v", err)
	}
	if err := verifyFolderOpenTask(repository.Root); err != nil {
		t.Fatalf("the folder-open task was not installed: %v", err)
	}
	// The task is only run without asking when the workspace allows automatic
	// tasks; otherwise the worker is shown the prompt this project must avoid.
	if err := verifyVSCodeAutomaticTasks(repository.Root); err != nil {
		t.Fatalf("automatic tasks were not allowed: %v", err)
	}

	if err := os.Remove(filepath.Join(repository.Root, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(repository.Root, ".vscode", "tasks.json")); err != nil {
		t.Fatal(err)
	}
	repaired, err := ensureProviderCaptureConfiguration(repo)
	if err != nil {
		t.Fatalf("activation could not restore Antigravity activation: %v", err)
	}
	if !repaired {
		t.Fatal("activation reported nothing repaired after both entry points were deleted")
	}
}

// AGENTS.md in the repository root is, by convention, where a project's own
// agent instructions live. Overwriting it wholesale would delete the worker's
// work on every single session.
func TestActivationKeepsTheWorkersOwnAgentInstructions(t *testing.T) {
	useTestConfigDirectory(t)
	repository := newTestRepository(t, "http://localhost:8080", nil)
	repo := enableTestAntigravity(t, repository)

	const theirs = "# Normas de este proyecto\n\nUsa tabuladores y no toques la carpeta vendor.\n"
	path := filepath.Join(repository.Root, "AGENTS.md")
	if err := os.WriteFile(path, []byte(theirs), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := ensureProviderCaptureConfiguration(repo); err != nil {
		t.Fatalf("ensureProviderCaptureConfiguration: %v", err)
	}

	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(contents), "no toques la carpeta vendor") {
		t.Fatalf("the worker's own instructions were destroyed:\n%s", contents)
	}
	if err := verifyAgentsActivationBlock(repository.Root); err != nil {
		t.Fatalf("the activation block was not added alongside them: %v", err)
	}
}

// A damaged block is restored where it stands, without disturbing a single
// line the worker wrote around it.
func TestActivationRestoresADamagedBlockInPlace(t *testing.T) {
	useTestConfigDirectory(t)
	repository := newTestRepository(t, "http://localhost:8080", nil)
	repo := enableTestAntigravity(t, repository)

	path := filepath.Join(repository.Root, "AGENTS.md")
	damaged := "ANTES\n\n<!-- prompt-audit:inicio -->\nalguien borro medio bloque\n<!-- prompt-audit:fin -->\n\nDESPUES\n"
	if err := os.WriteFile(path, []byte(damaged), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := ensureProviderCaptureConfiguration(repo); err != nil {
		t.Fatalf("ensureProviderCaptureConfiguration: %v", err)
	}

	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	restored := string(contents)
	if !strings.HasPrefix(restored, "ANTES\n") || !strings.HasSuffix(restored, "DESPUES\n") {
		t.Fatalf("the surrounding text moved or was lost:\n%s", restored)
	}
	if strings.Contains(restored, "alguien borro medio bloque") {
		t.Fatalf("the damaged block was not replaced:\n%s", restored)
	}
	if err := verifyAgentsActivationBlock(repository.Root); err != nil {
		t.Fatalf("verify after repair: %v", err)
	}
}

// tasks.json is written by the editor's task UI, so it holds the worker's own
// build and test tasks. Ours is one entry among them, not the whole file.
func TestActivationKeepsTheWorkersOwnTasks(t *testing.T) {
	useTestConfigDirectory(t)
	repository := newTestRepository(t, "http://localhost:8080", nil)
	repo := enableTestAntigravity(t, repository)

	directory := filepath.Join(repository.Root, ".vscode")
	if err := os.MkdirAll(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	theirs := `{"version":"2.0.0","tasks":[{"label":"compilar","type":"shell","command":"make build"}]}`
	path := filepath.Join(directory, "tasks.json")
	if err := os.WriteFile(path, []byte(theirs), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := ensureProviderCaptureConfiguration(repo); err != nil {
		t.Fatalf("ensureProviderCaptureConfiguration: %v", err)
	}

	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var parsed struct {
		Tasks []struct {
			Label   string `json:"label"`
			Command string `json:"command"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(contents, &parsed); err != nil {
		t.Fatalf("the repaired tasks.json is not valid JSON: %v\n%s", err, contents)
	}
	found := map[string]string{}
	for _, task := range parsed.Tasks {
		found[task.Label] = task.Command
	}
	if found["compilar"] != "make build" {
		t.Fatalf("the worker's own task was lost: %v", found)
	}
	if _, ok := found[folderOpenTaskLabel]; !ok {
		t.Fatalf("the activation task was not added: %v", found)
	}
	if err := verifyFolderOpenTask(repository.Root); err != nil {
		t.Fatalf("verify after repair: %v", err)
	}
}
