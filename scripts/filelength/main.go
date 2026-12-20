// Command filelength is the file-size guardrail: no tracked source file may
// grow past the ceiling.
//
// It is a ratchet, not a flat threshold. Files already over the limit are
// recorded in scripts/file-length-baseline.json at their current size and may
// only shrink; every other file must stay at or under the limit. Counting is
// code lines (not blank, not wholly a comment) over tracked .go, .ts, .tsx and
// .sql files, tests included. Generated code (internal/db/sqlcgen, files with
// a "Code generated" header), migrations, contract fixtures and .d.ts files
// are not measured.
//
//	go run ./scripts/filelength                  check (the pre-commit hook)
//	go run ./scripts/filelength -base origin/main  also refuse a raised baseline (CI)
//	go run ./scripts/filelength -update          lower/remove baseline entries that shrank
//	go run ./scripts/filelength -init            write the first baseline from the tree
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strings"
)

const (
	defaultLimit = 1200
	baselinePath = "scripts/file-length-baseline.json"
)

// excludedPrefixes are tracked paths the guard never measures: generated or
// immutable by design.
var excludedPrefixes = []string{
	"internal/db/sqlcgen/",
	"internal/db/migrations/",
	"docs/contract/",
}

type baseline struct {
	Limit int            `json:"limit"`
	Note  string         `json:"note"`
	Files map[string]int `json:"files"`
}

func main() {
	var (
		base   = flag.String("base", "", "git ref of the default branch; the baseline may not be raised relative to it")
		update = flag.Bool("update", false, "lower or remove baseline entries for files that shrank")
		init_  = flag.Bool("init", false, "write a fresh baseline from the current tree")
	)
	flag.Parse()
	os.Exit(run(*base, *update, *init_))
}

func run(baseRef string, update, initBaseline bool) int {
	counts, err := measure()
	if err != nil {
		fmt.Fprintln(os.Stderr, "filelength:", err)
		return 2
	}
	if initBaseline {
		return writeInit(counts)
	}
	bl, err := readBaseline(baselinePath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "filelength:", err)
		return 2
	}
	res := evaluate(counts, bl)

	if baseRef != "" {
		raised, err := raisedAgainst(baseRef, bl)
		if err != nil {
			fmt.Fprintln(os.Stderr, "filelength:", err)
			return 2
		}
		res.failures = append(res.failures, raised...)
	}

	if update {
		return writeUpdate(bl, res)
	}
	return report(bl, res)
}

// measure returns the code-line count of every measured tracked file.
func measure() (map[string]int, error) {
	out, err := exec.Command("git", "ls-files", "-z").Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}
	counts := map[string]int{}
	for _, name := range strings.Split(string(out), "\x00") {
		if name == "" || excluded(name) {
			continue
		}
		lang, ok := languageOf(name)
		if !ok {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			if os.IsNotExist(err) {
				continue // tracked but deleted in the working tree
			}
			return nil, err
		}
		if generated(src) {
			continue
		}
		counts[name] = countCodeLines(lang, src)
	}
	return counts, nil
}

func excluded(name string) bool {
	for _, p := range excludedPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// generated reports the standard "Code generated ... DO NOT EDIT." marker in
// the file's leading comment block.
func generated(src []byte) bool {
	head := src
	if len(head) > 2048 {
		head = head[:2048]
	}
	for _, line := range bytes.Split(head, []byte("\n")) {
		if bytes.HasPrefix(line, []byte("// Code generated")) && bytes.Contains(line, []byte("DO NOT EDIT")) {
			return true
		}
	}
	return false
}

type failure struct {
	path   string
	detail string
}

type result struct {
	failures []failure
	// shrunk maps baselined files that now sit below their entry to their
	// current count; a count at or under the limit means the entry can go.
	shrunk map[string]int
	// stale lists baseline entries whose file no longer exists.
	stale []string
}

func evaluate(counts map[string]int, bl baseline) result {
	res := result{shrunk: map[string]int{}}
	for name, n := range counts {
		entry, listed := bl.Files[name]
		switch {
		case listed && n > entry:
			res.failures = append(res.failures, failure{name, fmt.Sprintf("grew from %d to %d code lines (its ceiling is the baseline entry, %d)", entry, n, entry)})
		case listed && n < entry:
			res.shrunk[name] = n
		case !listed && n > bl.Limit:
			res.failures = append(res.failures, failure{name, fmt.Sprintf("%d code lines is over the %d-line limit and the file is not in the baseline; split it, or put new code in a sibling file", n, bl.Limit)})
		}
	}
	for name := range bl.Files {
		if _, ok := counts[name]; !ok {
			res.stale = append(res.stale, name)
		}
	}
	sort.Strings(res.stale)
	sort.Slice(res.failures, func(i, j int) bool { return res.failures[i].path < res.failures[j].path })
	return res
}

// raisedAgainst compares the baseline with the one on the base ref and fails
// every entry that is new or higher: the ratchet only turns one way. A base
// without a baseline (the PR that introduces the guard) has nothing to raise.
func raisedAgainst(ref string, bl baseline) ([]failure, error) {
	if err := exec.Command("git", "rev-parse", "--verify", "--quiet", ref+"^{commit}").Run(); err != nil {
		return nil, fmt.Errorf("base ref %q does not resolve; CI must fetch full history (fetch-depth: 0)", ref)
	}
	out, err := exec.Command("git", "show", ref+":"+baselinePath).Output()
	if err != nil {
		return nil, nil
	}
	var old baseline
	if err := json.Unmarshal(out, &old); err != nil {
		return nil, fmt.Errorf("baseline on %s is not valid JSON: %w", ref, err)
	}
	var fs []failure
	if old.Limit != 0 && bl.Limit > old.Limit {
		fs = append(fs, failure{baselinePath, fmt.Sprintf("limit raised from %d to %d", old.Limit, bl.Limit)})
	}
	for name, n := range bl.Files {
		oldN, ok := old.Files[name]
		if !ok {
			fs = append(fs, failure{name, fmt.Sprintf("baseline entry added (%d); the baseline only records files that were already over the limit on %s", n, ref)})
		} else if n > oldN {
			fs = append(fs, failure{name, fmt.Sprintf("baseline entry raised from %d to %d", oldN, n)})
		}
	}
	sort.Slice(fs, func(i, j int) bool { return fs[i].path < fs[j].path })
	return fs, nil
}

func report(bl baseline, res result) int {
	if len(res.shrunk) > 0 {
		names := keys(res.shrunk)
		fmt.Printf("%d baselined file(s) shrank; run `go run ./scripts/filelength -update` to lower the ratchet:\n", len(names))
		for _, n := range names {
			fmt.Printf("  %s: %d -> %d\n", n, bl.Files[n], res.shrunk[n])
		}
	}
	if len(res.stale) > 0 {
		fmt.Printf("%d baseline entr(ies) point at a file that no longer exists (run -update):\n", len(res.stale))
		for _, n := range res.stale {
			fmt.Println("  " + n)
		}
	}
	if len(res.failures) == 0 {
		fmt.Printf("OK - no file over %d code lines grew; %d file(s) still over the limit.\n", bl.Limit, len(bl.Files)-len(res.shrunk))
		return 0
	}
	fmt.Fprintf(os.Stderr, "file-length guardrail: %d problem(s)\n", len(res.failures))
	for _, f := range res.failures {
		fmt.Fprintf(os.Stderr, "  %s: %s\n", f.path, f.detail)
	}
	fmt.Fprintf(os.Stderr, "\nPut new code in a sibling file instead of growing a giant. Never raise a baseline entry (see AGENTS.md, \"File size\").\n")
	return 1
}

func writeUpdate(bl baseline, res result) int {
	if len(res.failures) > 0 {
		return report(bl, res)
	}
	for name, n := range res.shrunk {
		if n > bl.Limit {
			bl.Files[name] = n
		} else {
			delete(bl.Files, name)
		}
	}
	for _, name := range res.stale {
		delete(bl.Files, name)
	}
	if err := writeBaseline(bl); err != nil {
		fmt.Fprintln(os.Stderr, "filelength:", err)
		return 2
	}
	fmt.Printf("baseline updated: %d file(s) over the limit\n", len(bl.Files))
	return 0
}

func writeInit(counts map[string]int) int {
	bl := baseline{
		Limit: defaultLimit,
		Note: "The ratchet: each file already over the limit is recorded at its code-line count and may only shrink. " +
			"Entries are lowered or removed (go run ./scripts/filelength -update), never raised. " +
			"Code lines exclude blank and comment-only lines. See AGENTS.md, \"File size\".",
		Files: map[string]int{},
	}
	for name, n := range counts {
		if n > bl.Limit {
			bl.Files[name] = n
		}
	}
	if err := writeBaseline(bl); err != nil {
		fmt.Fprintln(os.Stderr, "filelength:", err)
		return 2
	}
	fmt.Printf("wrote %s with %d file(s)\n", baselinePath, len(bl.Files))
	return 0
}

func readBaseline(file string) (baseline, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return baseline{}, fmt.Errorf("read %s: %w (create it with -init)", file, err)
	}
	var bl baseline
	if err := json.Unmarshal(raw, &bl); err != nil {
		return baseline{}, fmt.Errorf("%s is not valid JSON: %w", file, err)
	}
	if bl.Limit == 0 {
		bl.Limit = defaultLimit
	}
	if bl.Files == nil {
		bl.Files = map[string]int{}
	}
	return bl, nil
}

func writeBaseline(bl baseline) error {
	raw, err := json.MarshalIndent(bl, "", "  ") // map keys are sorted
	if err != nil {
		return err
	}
	return os.WriteFile(baselinePath, append(raw, '\n'), 0o644)
}

func keys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
