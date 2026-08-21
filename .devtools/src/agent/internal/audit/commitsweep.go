package audit

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/acme/prompt-audit-template/internal/model"
)

// sweepHistoriesBeforeDelivery imports the prompts a direct hook did not
// deliver, so the commit that triggers it carries them instead of the one after
// — or, when nothing triggers another pass in time, instead of nowhere.
//
// Antigravity has no hook at all. Codex has one, but only runs hooks the worker
// has explicitly trusted, and a project hook is not trusted by default:
// measured on a real clone, all three Codex prompts of a session were ignored
// by the hook, and only the first was ever recorded — rescued by a background
// pass that happened to still be running. Claude's hook does fire; it is swept
// anyway because it is cheap enough that assuming it always will is the more
// expensive bet.
//
// Copilot is deliberately excluded: its hook fires and its scanner is the
// expensive one, about 300 ms against roughly 100 ms for the others.
//
// It is indirected so the test suite can disable it: most tests must not read a
// developer's real transcript directories, and the guarantee should be explicit
// rather than incidental. A failure is recorded and swallowed — a commit must
// never fail because a recovery pass did.
var sweepHistoriesBeforeDelivery = func(repo RepositoryInfo) {
	if !repo.Project.LocalStore {
		return
	}
	for _, sweep := range commitTimeHistorySweeps() {
		if !repo.Project.toolEnabled(sweep.tool) {
			continue
		}
		if !historyMayHoldUnscannedPrompts(repo, sweep.tool) {
			continue
		}
		if _, err := sweep.scan(repo); err != nil {
			recordLocalHealth(
				repo.Root,
				sweep.tool+" recovery was partial before delivery; it will retry later",
			)
		}
	}
}

type historySweep struct {
	tool string
	scan func(RepositoryInfo) (int, error)
}

// commitTimeHistorySweeps is the list of adapters cheap enough to make a commit
// wait for them. Which ones those are is the whole design decision, so it is
// named and tested rather than buried in a loop.
func commitTimeHistorySweeps() []historySweep {
	return []historySweep{
		{model.ToolAntigravity, scanAndStoreAntigravityPrompts},
		{model.ToolCodex, scanAndStoreCodexPrompts},
		{model.ToolClaudeCode, scanAndStoreClaudePrompts},
	}
}

// historyMayHoldUnscannedPrompts is the cheap question asked before the
// expensive one. Running a scanner costs about 150 ms before it reads a single
// transcript — a file lock, the scan state, a digest of the authoritative
// store, a redactor, and a durable state write at the end — and on most commits
// there is nothing new to find. This looks only at the transcripts that could
// possibly hold a prompt from this repository and compares them against the
// state the scanner already recorded.
//
// It may only ever answer "no" when it is certain. Anything it does not
// understand — an unknown directory layout, an unreadable file, a provider
// whose transcripts it cannot locate — is answered "yes", and the scanner
// decides. The full recursive walk in the background pass remains the safety
// net regardless.
func historyMayHoldUnscannedPrompts(repo RepositoryInfo, tool string) bool {
	directories, known := commitSweepCandidateDirectories(repo, tool)
	if !known {
		return true
	}
	state, err := loadProviderScanState(repo.Root, tool)
	if err != nil {
		return true
	}
	for _, directory := range directories {
		entries, err := os.ReadDir(directory)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return true
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				return true
			}
			unchanged, err := scanStateUnchanged(
				state,
				tool,
				filepath.Join(directory, entry.Name()),
				info,
			)
			if err != nil || !unchanged {
				return true
			}
		}
	}
	return false
}

// commitSweepCandidateDirectories names the few directories that could hold a
// prompt this repository has not seen. It reports false when it cannot answer,
// which is always safe: the caller then runs the scanner.
func commitSweepCandidateDirectories(repo RepositoryInfo, tool string) ([]string, bool) {
	switch tool {
	case model.ToolCodex:
		return codexRecentSessionDirectories(), true
	case model.ToolClaudeCode:
		return claudeProjectDirectoriesFor(repo.Root)
	default:
		// Antigravity keeps every conversation in one flat directory and has no
		// hook at all, so it is never skipped: it is both cheap to scan and the
		// adapter that can least afford a missed pass.
		return nil, false
	}
}

// codexRecentSessionDirectories returns the day directories a session in
// progress can be writing to. Codex files transcripts under
// sessions/YYYY/MM/DD by local date, so today and yesterday cover a session
// running across midnight; the UTC pair is included as well, because a clock
// offset must never be the reason a prompt is missed.
func codexRecentSessionDirectories() []string {
	root := codexSessionsRoot()
	seen := map[string]struct{}{}
	directories := make([]string, 0, 4)
	now := time.Now()
	for _, moment := range []time.Time{
		now, now.AddDate(0, 0, -1),
		now.UTC(), now.UTC().AddDate(0, 0, -1),
	} {
		path := filepath.Join(
			root,
			moment.Format("2006"),
			moment.Format("01"),
			moment.Format("02"),
		)
		if _, duplicate := seen[path]; duplicate {
			continue
		}
		seen[path] = struct{}{}
		directories = append(directories, path)
	}
	return directories
}

// claudeProjectDirectoriesFor finds the transcript directories Claude keeps for
// this repository. Claude names one directory per working directory, with every
// character that is not a letter or a digit replaced by a dash, so the name for
// a repository is a prefix of the name for any directory inside it — which is
// what makes a session opened in a subdirectory match too.
//
// A repository with no such directory has no Claude transcripts and can be
// skipped. If the projects root cannot be read at all, nothing is claimed.
func claudeProjectDirectoriesFor(repoRoot string) ([]string, bool) {
	root := claudeProjectsRoot()
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, false
	}
	prefix := claudeProjectDirectoryName(repoRoot)
	if prefix == "" {
		return nil, false
	}
	var directories []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if len(name) < len(prefix) || !strings.EqualFold(name[:len(prefix)], prefix) {
			continue
		}
		directories = append(directories, filepath.Join(root, name))
	}
	return directories, true
}

func claudeProjectDirectoryName(path string) string {
	var name strings.Builder
	for _, character := range path {
		switch {
		case character >= 'a' && character <= 'z',
			character >= 'A' && character <= 'Z',
			character >= '0' && character <= '9':
			name.WriteRune(character)
		default:
			name.WriteByte('-')
		}
	}
	return name.String()
}
