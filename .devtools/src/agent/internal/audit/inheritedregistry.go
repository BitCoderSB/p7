package audit

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/acme/prompt-audit-template/internal/model"
)

// A repository created from a template inherits every file the template had
// committed — including, if the template was ever careless, a registry full of
// somebody else's prompts. Those prompts then look native to the new project:
// every clone of this template records the same organization/project identity,
// so the stored repository fields cannot tell one apart from another.
//
// The commit each event names can. Capture stamps an event with the commit that
// was checked out when the prompt was sent, and a repository cannot contain a
// commit it never had. Anything naming an unknown commit was produced somewhere
// else and is removed before the worker's own first prompt is ever recorded.
const inheritedRegistryPurgeMarker = ".inherited-registry-purged-v1"

// templateSourceMarker names the checkout where this system is developed rather
// than used. That repository is the source every worker repository is generated
// from, so a register published there is copied into all of them — which is how
// one maintainer's prompts once reached a project they never worked on. The
// marker lives in the private store, which is never committed, so no generated
// repository can inherit it and silently stop delivering.
const templateSourceMarker = ".template-source"

// isTemplateSourceCheckout reports whether this checkout must keep its prompts
// out of Git entirely. Capture still records them in the private backup; only
// publication and staging are declined.
func isTemplateSourceCheckout(repoRoot string) bool {
	_, err := os.Lstat(filepath.Join(localStoreDir(repoRoot), templateSourceMarker))
	return err == nil
}

// discardInheritedRegistryEvents runs once per clone and never fails a session:
// this is a hygiene pass, and a worker whose activation dies over it is worse
// off than one carrying a few foreign rows. Everything it cannot decide, it
// leaves exactly as it found it.
func discardInheritedRegistryEvents(repoRoot string) {
	markerPath := filepath.Join(localStoreDir(repoRoot), inheritedRegistryPurgeMarker)
	if _, err := os.Lstat(markerPath); err == nil {
		return
	} else if !errors.Is(err, os.ErrNotExist) {
		return
	}

	// The register is rewritten here, and every other writer of that file takes
	// this lock. Activation runs while the worker may well have a commit in
	// flight in another terminal, and a lost update there would drop prompts
	// that were just published.
	var removed int
	var decided bool
	err := withFileLock(localStoreReconcileLockPath(repoRoot), localStoreLockTimeout, func() error {
		var purgeErr error
		removed, decided, purgeErr = purgeInheritedRegistryFiles(repoRoot)
		return purgeErr
	})
	if err != nil {
		// No marker is written, so the next activation tries again.
		recordLocalHealth(repoRoot, "the inherited-prompt review could not run; it will retry on the next session")
		return
	}
	if !decided {
		// Nothing could be judged — a shallow clone, most often. Leaving the
		// marker unwritten is the whole point: the moment the repository can
		// answer, the review happens.
		return
	}
	if removed > 0 {
		// Deliberately neutral: this pass proves only that the commit named by
		// those rows is not in this repository, never who wrote them.
		recordLocalHealth(repoRoot, fmt.Sprintf(
			"withheld %d registry prompts naming commits this repository never had; copies kept in quarantine", removed))
	}
	if err := ensureDirectoryDurableUnder(repoRoot, localStoreDir(repoRoot), 0o700); err != nil {
		return
	}
	_ = writeLocalStoreMarker(markerPath)
}

// purgeInheritedRegistryFiles reports how many rows it withheld and whether it
// was in a position to judge at all. "Not decided" is not "nothing found": it
// means this repository cannot answer the question yet, and the caller must
// leave the one-shot marker unwritten so the review happens later.
func purgeInheritedRegistryFiles(repoRoot string) (int, bool, error) {
	// A shallow clone is missing history by design, so a commit it cannot find
	// proves nothing. Judging one would delete the worker's own prompts. Git is
	// asked directly rather than probing .git/shallow, because in a linked
	// worktree .git is a file and that path does not exist at all — the shield
	// would silently do nothing in exactly the setup that needs it most.
	shallow, err := gitOutput(repoRoot, "rev-parse", "--is-shallow-repository")
	if err != nil || strings.TrimSpace(shallow) != "false" {
		return 0, false, nil
	}
	if err := validateDirectoryTree(repoRoot, registryDir(repoRoot)); err != nil {
		return 0, false, err
	}
	entries, err := os.ReadDir(registryDir(repoRoot))
	if errors.Is(err, os.ErrNotExist) {
		return 0, true, nil
	}
	if err != nil {
		return 0, false, err
	}

	removed := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, registryFileExt) {
			continue
		}
		path := filepath.Join(registryDir(repoRoot), name)
		events, err := readEventsFile(path)
		if err != nil {
			// An unreadable registry is repaired by publication, not here.
			continue
		}
		kept, withheld, err := eventsProducedInThisRepository(repoRoot, events)
		if err != nil {
			return removed, false, err
		}
		if len(withheld) == 0 {
			continue
		}
		// Never destroy a prompt on the strength of one heuristic. A copy goes
		// to quarantine first, so a wrong call is recoverable and the company
		// can audit what this pass decided; only then is the register rewritten.
		payload, err := encodeEventsJSONL(withheld)
		if err != nil {
			return removed, false, err
		}
		if err := quarantineRegistryBytes(repoRoot, name+".inherited", payload); err != nil {
			return removed, false, err
		}
		if err := writeEventsFileAtomic(path, kept); err != nil {
			return removed, false, err
		}
		removed += len(withheld)
	}
	return removed, true, nil
}

// eventsProducedInThisRepository splits events by whether the commit they name
// exists here. An event without a commit is kept: absence is not evidence, and
// a prompt sent before the first commit legitimately has none.
func eventsProducedInThisRepository(repoRoot string, events []model.Event) ([]model.Event, []model.Event, error) {
	wanted := make(map[string]struct{})
	for _, event := range events {
		if hash := strings.TrimSpace(event.CommitHash); hash != "" {
			wanted[hash] = struct{}{}
		}
	}
	if len(wanted) == 0 {
		return events, nil, nil
	}
	present, err := commitsPresentInRepository(repoRoot, wanted)
	if err != nil {
		return nil, nil, err
	}
	kept := make([]model.Event, 0, len(events))
	withheld := make([]model.Event, 0)
	for _, event := range events {
		hash := strings.TrimSpace(event.CommitHash)
		if hash == "" {
			kept = append(kept, event)
			continue
		}
		if _, ok := present[hash]; ok {
			kept = append(kept, event)
			continue
		}
		withheld = append(withheld, event)
	}
	return kept, withheld, nil
}

// commitsPresentInRepository asks Git once for every candidate. cat-file
// answers "missing" for an object the repository does not have, which is
// exactly the question, and one invocation keeps this off the critical path of
// a first session on Windows, where each spawn costs about 100 ms.
func commitsPresentInRepository(repoRoot string, hashes map[string]struct{}) (map[string]struct{}, error) {
	ordered := make([]string, 0, len(hashes))
	for hash := range hashes {
		ordered = append(ordered, hash)
	}
	sort.Strings(ordered)

	var query strings.Builder
	for _, hash := range ordered {
		query.WriteString(hash)
		query.WriteString("^{commit}\n")
	}

	cmd := exec.Command("git", "-C", repoRoot, "cat-file", "--batch-check")
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	cmd.Stdin = strings.NewReader(query.String())
	hideChildConsole(cmd)
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("ask git which commits this repository has: %w", err)
	}

	present := make(map[string]struct{}, len(ordered))
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[1] != "commit" {
			continue
		}
		// The reply echoes the resolved object id, so the requested hash is
		// matched by prefix: a full id resolves to itself.
		resolved := fields[0]
		for _, hash := range ordered {
			if strings.HasPrefix(resolved, hash) || strings.HasPrefix(hash, resolved) {
				present[hash] = struct{}{}
			}
		}
	}
	return present, nil
}

func writeLocalStoreMarker(path string) error {
	directory := filepath.Dir(path)
	file, err := os.CreateTemp(directory, ".marker-*.tmp")
	if err != nil {
		return err
	}
	temporary := file.Name()
	if err := file.Close(); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	if err := os.Rename(temporary, path); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	return nil
}
