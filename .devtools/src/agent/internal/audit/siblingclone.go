package audit

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// A provider records the folder a chat session was born in, once, and keeps
// writing that same folder for the life of the session. Reopening an old chat
// while working in a second clone of the same repository therefore produces
// prompts stamped with the first clone's path — measured on a real Codex
// session, all 94 lines of it named the original folder, including the two
// prompts typed from the other clone.
//
// Folder identity is the wrong question. The worker is working on a project,
// and two clones of one repository are that same project. So a folder outside
// this checkout is still in scope when it is another clone of this very
// repository.
//
// The comparison is the real origin URL and nothing else. It deliberately does
// NOT use RepositoryInfo.Remote, which falls back to the compiled
// organization/project pair when a clone has no origin: every repository
// generated from this template carries the identical fallback, so comparing it
// would make every one of them a sibling of every other. That is exactly the
// leak this project already had once, and it is not being reintroduced here.
func sameRepositoryClone(cwd, repoRoot string) bool {
	origin := originRemoteOfCheckout(repoRoot)
	if origin == "" {
		return false
	}
	other := originRemoteOfCheckout(gitCheckoutContaining(cwd))
	return other != "" && other == origin
}

// gitCheckoutContaining walks up from a directory to the checkout that owns it.
// An empty result means the path is not inside a repository this process can
// see, which is answered as "not a sibling" rather than guessed at.
func gitCheckoutContaining(path string) string {
	current := strings.TrimSpace(path)
	if current == "" || !filepath.IsAbs(current) {
		return ""
	}
	for {
		if _, err := os.Lstat(filepath.Join(current, ".git")); err == nil {
			return current
		}
		parent := filepath.Dir(current)
		if parent == current {
			return ""
		}
		current = parent
	}
}

var originRemoteCache sync.Map

// originRemoteOfCheckout reads the origin URL straight from the repository's
// config file. Git is not invoked: this runs inside the pre-commit path, once
// per distinct folder seen across a worker's transcripts, and each spawn costs
// about 100 ms on Windows. Anything it cannot parse is reported as no origin,
// which keeps the caller on the safe side.
func originRemoteOfCheckout(root string) string {
	if root == "" {
		return ""
	}
	if cached, ok := originRemoteCache.Load(root); ok {
		return cached.(string)
	}
	remote := sanitizeRemote(readOriginRemote(root))
	originRemoteCache.Store(root, remote)
	return remote
}

func readOriginRemote(root string) string {
	configPath, ok := gitConfigPath(root)
	if !ok {
		return ""
	}
	contents, err := os.ReadFile(configPath)
	if err != nil {
		return ""
	}
	inOrigin := false
	for _, line := range strings.Split(string(contents), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") {
			// Section headers are written both as [remote "origin"] and, in
			// hand-edited files, with varying inner spacing.
			normalized := strings.Join(strings.Fields(trimmed), " ")
			inOrigin = strings.EqualFold(normalized, `[remote "origin"]`)
			continue
		}
		if !inOrigin {
			continue
		}
		key, value, found := strings.Cut(trimmed, "=")
		if !found || !strings.EqualFold(strings.TrimSpace(key), "url") {
			continue
		}
		return strings.TrimSpace(value)
	}
	return ""
}

// gitConfigPath resolves the config file for a checkout, including a linked
// worktree, whose .git is a file pointing at the real directory.
func gitConfigPath(root string) (string, bool) {
	marker := filepath.Join(root, ".git")
	info, err := os.Lstat(marker)
	if err != nil {
		return "", false
	}
	if info.IsDir() {
		return filepath.Join(marker, "config"), true
	}
	contents, err := os.ReadFile(marker)
	if err != nil {
		return "", false
	}
	line := strings.TrimSpace(string(contents))
	target, found := strings.CutPrefix(line, "gitdir:")
	if !found {
		return "", false
	}
	target = strings.TrimSpace(target)
	if !filepath.IsAbs(target) {
		target = filepath.Join(root, target)
	}
	// A worktree's gitdir is .git/worktrees/<name>; the shared config that
	// carries the remotes lives two levels up, in the common directory.
	if base := filepath.Base(filepath.Dir(target)); strings.EqualFold(base, "worktrees") {
		target = filepath.Dir(filepath.Dir(target))
	}
	return filepath.Join(target, "config"), true
}
