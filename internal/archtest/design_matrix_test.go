package archtest

import (
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const designMatrix = "docs/design/remote-runners-matrix.md"

// runShippedEnv makes TestShippedMatrixTestsPass run the tests that shipped
// rows name. CI sets it in a step of its own.
const runShippedEnv = "HRK_RUN_SHIPPED_MATRIX_TESTS"

var (
	matrixID   = regexp.MustCompile(`^[A-Z]{2}-[0-9]+$`)
	matrixRule = regexp.MustCompile(`^:?-+:?$`)
	// goTestName matches one entry of a row's list of Go tests.
	goTestName = regexp.MustCompile("^`(Test[A-Za-z0-9_]+)`$")
	// looksLikeTest finds a test name where none belongs.
	looksLikeTest = regexp.MustCompile(`\bTest[A-Z0-9_]\w*`)
	// goLevel matches the levels that a Go test proves, with the operating
	// system the test needs, if any.
	goLevel     = regexp.MustCompile(`^[US](?: \((\w+)\))?$`)
	otherLevels = []string{"M", "C", "CI"} // proven by a checklist or a CI job
)

// designRow is one row of the behaviour matrix.
type designRow struct {
	id, status string
	tests      []string // Go tests the row names
	goos       string   // where its tests must pass; empty means the Linux job
}

// parseMatrix reads the rows of every table and lists what it cannot read, so
// that a badly written row is an error and never a row that nobody checks.
func parseMatrix(text string) (rows []designRow, problems []string) {
	var header []string
	seen := map[string]bool{}
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		// A table ends at a blank line; until then every line is a row.
		if line == "" {
			header = nil
			continue
		}
		cells := strings.Split(strings.TrimSuffix(strings.TrimPrefix(line, "|"), "|"), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		if header == nil && len(cells) > 1 && cells[0] == "ID" {
			header = cells
			continue
		}
		if !slices.ContainsFunc(cells, func(c string) bool { return !matrixRule.MatchString(c) }) {
			// The outer bars are optional in Markdown, so the ruled line is
			// what tells a table with an unknown header from prose.
			if header == nil && len(cells) > 1 {
				problems = append(problems, fmt.Sprintf("a table without an ID header, at the line %q", line))
			}
			continue
		}
		if header == nil && !strings.HasPrefix(line, "|") {
			continue // prose
		}
		id := cells[0]
		fail := func(format string, args ...any) {
			problems = append(problems, id+": "+fmt.Sprintf(format, args...))
		}
		if !matrixID.MatchString(id) {
			fail("not a row id, in the line %q", line)
			continue
		}
		status, level, test := slices.Index(header, "Status"), slices.Index(header, "Level"), slices.Index(header, "Test")
		if len(cells) != len(header) || status < 0 || level < 0 || test < 0 {
			fail("the row does not fit a header with Status, Level and Test")
			continue
		}
		if seen[id] {
			fail("the id is used twice")
		}
		seen[id] = true

		row := designRow{id: id, status: cells[status]}
		if !slices.Contains([]string{"planned", "shipped", "retired"}, row.status) {
			fail("unknown status %q", row.status)
		}
		goos, needsGo, err := parseLevel(cells[level])
		if err != nil {
			fail("%v", err)
		}
		row.goos = goos
		if cells[level] == "-" && row.status == "shipped" {
			fail(`level "-" proves nothing; name the level that does`)
		}
		if row.tests, err = parseTests(cells[test], needsGo); err != nil {
			fail("level %q: %v", cells[level], err)
		}
		if cells[test] == "" || cells[test] == "-" && row.status == "shipped" {
			fail("it names no test, checklist or job")
		}
		rows = append(rows, row)
	}
	return rows, problems
}

// parseLevel reads a Level cell: whether a Go test proves the row, and the
// operating system that test needs. A lone "-" is a row nothing proves yet,
// which cannot be shipped.
func parseLevel(cell string) (goos string, needsGo bool, err error) {
	if cell == "-" {
		return "", false, nil
	}
	systems := map[string]bool{}
	for l := range strings.SplitSeq(cell, ",") {
		l = strings.TrimSpace(l)
		if slices.Contains(otherLevels, l) {
			continue
		}
		m := goLevel.FindStringSubmatch(l)
		if m == nil {
			return "", false, fmt.Errorf("unknown level %q", l)
		}
		switch m[1] {
		case "", "Linux":
			systems[""] = true
		case "macOS":
			systems["darwin"] = true
		default:
			return "", false, fmt.Errorf("unknown operating system in level %q", l)
		}
	}
	if len(systems) > 1 {
		return "", true, errors.New("its tests need two operating systems; split the row")
	}
	for goos = range systems {
		needsGo = true
	}
	return goos, needsGo, nil
}

// parseTests reads a Test cell. With needsGo it starts with a comma-separated
// list of Go tests, each in backquotes; a checklist or a job may follow after
// a semicolon. Without it the cell names a checklist or a job only.
func parseTests(cell string, needsGo bool) (tests []string, err error) {
	rest := cell
	if needsGo {
		var list string
		list, rest, _ = strings.Cut(cell, ";")
		for name := range strings.SplitSeq(list, ",") {
			m := goTestName.FindStringSubmatch(strings.TrimSpace(name))
			if m == nil {
				return tests, fmt.Errorf("it needs a Go test in backquotes, not %q", strings.TrimSpace(name))
			}
			tests = append(tests, m[1])
		}
	}
	if name := looksLikeTest.FindString(rest); name != "" {
		return tests, fmt.Errorf("%s is not in the list of Go tests", name)
	}
	return tests, nil
}

// checkStatus compares each row's status with the tests that exist; tests maps
// a test name to the packages that hold it.
func checkStatus(rows []designRow, tests map[string][]string) (problems []string) {
	for _, r := range rows {
		var missing []string
		for _, name := range r.tests {
			switch pkgs := tests[name]; {
			case len(pkgs) == 0:
				missing = append(missing, name)
			case len(pkgs) > 1 && r.status != "retired":
				// A row names a test without its package, so a pass in one
				// package could stand in for a test that did not run in another.
				problems = append(problems, fmt.Sprintf("%s: %s is in %s; rename one", r.id, name, strings.Join(pkgs, " and ")))
			}
		}
		switch {
		case r.status == "shipped" && len(missing) > 0:
			problems = append(problems, fmt.Sprintf("%s: shipped, but there is no %s", r.id, strings.Join(missing, ", ")))
		case r.status == "planned" && len(r.tests) > 0 && len(missing) == 0:
			problems = append(problems, r.id+": all of its tests exist; mark this row shipped")
		}
	}
	return problems
}

// goTests maps every test function under internal to the packages holding it.
func goTests(t *testing.T) map[string][]string {
	t.Helper()
	fset := token.NewFileSet()
	tests := map[string][]string{}
	err := filepath.WalkDir(filepath.Join(root, "internal"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == "testdata" {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		dir, err := filepath.Rel(root, filepath.Dir(path))
		if err != nil {
			return err
		}
		pkg := "./" + filepath.ToSlash(dir)
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || !strings.HasPrefix(fn.Name.Name, "Test") {
				continue
			}
			// Files for different systems may each hold the same test.
			if name := fn.Name.Name; !slices.Contains(tests[name], pkg) {
				tests[name] = append(tests[name], pkg)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tests
}

func readMatrix(t *testing.T) []designRow {
	t.Helper()
	text, err := os.ReadFile(filepath.Join(root, designMatrix))
	if err != nil {
		t.Fatal(err)
	}
	rows, problems := parseMatrix(string(text))
	for _, p := range problems {
		t.Errorf("%s: %s", designMatrix, p)
	}
	if len(rows) == 0 {
		t.Fatalf("%s has no rows", designMatrix)
	}
	return rows
}

// TestDesignMatrixNamesExistingTests ties the behaviour matrix to the tests:
// a shipped row names tests that exist, and a row whose tests all exist is
// no longer planned.
func TestDesignMatrixNamesExistingTests(t *testing.T) {
	for _, p := range checkStatus(readMatrix(t), goTests(t)) {
		t.Errorf("%s: %s", designMatrix, p)
	}
}

// notPassed reads `go test -json` output and says, for each name that did not
// pass, what happened. A skip anywhere inside a test counts against it,
// and only the test itself, not one of its subtests, can pass it.
func notPassed(events io.Reader, names []string) (map[string]string, error) {
	passed, bad := map[string]bool{}, map[string]string{}
	for dec := json.NewDecoder(events); ; {
		var e struct{ Action, Test string }
		if err := dec.Decode(&e); err == io.EOF {
			break
		} else if err != nil {
			return nil, err
		}
		name, _, _ := strings.Cut(e.Test, "/")
		switch e.Action {
		case "pass":
			passed[e.Test] = true
		case "skip":
			bad[name] = "skipped " + e.Test
		case "fail":
			bad[name] = "failed"
		}
	}
	result := map[string]string{}
	for _, name := range names {
		if why, ok := bad[name]; ok {
			result[name] = why
		} else if !passed[name] {
			result[name] = "did not run on " + runtime.GOOS
		}
	}
	return result, nil
}

// TestShippedMatrixTestsPass runs the tests that shipped rows name and
// requires a pass for each, so that a skipped test or one that was not built
// cannot stand behind a shipped row.
func TestShippedMatrixTestsPass(t *testing.T) {
	if os.Getenv(runShippedEnv) == "" {
		t.Skipf("runs other tests again; set %s=1 to run it", runShippedEnv)
	}
	tests := goTests(t)
	names, pkgs := map[string]bool{}, map[string]bool{}
	shipped := 0
	for _, r := range readMatrix(t) {
		if r.status != "shipped" || len(r.tests) == 0 || (r.goos == "darwin") != (runtime.GOOS == "darwin") {
			continue
		}
		shipped++
		for _, name := range r.tests {
			names[name] = true
			for _, pkg := range tests[name] {
				pkgs[pkg] = true
			}
		}
	}
	t.Logf("%d rows", shipped)
	if shipped == 0 {
		return
	}
	want := slices.Sorted(maps.Keys(names))
	args := []string{"test", "-json", "-count=1", "-run", "^(" + strings.Join(want, "|") + ")$"}
	cmd := exec.Command("go", append(args, slices.Sorted(maps.Keys(pkgs))...)...)
	cmd.Dir = root
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, runErr := cmd.Output()
	missing, err := notPassed(strings.NewReader(string(out)), want)
	if err != nil {
		t.Fatalf("reading the test output: %v\n%s", err, stderr.String())
	}
	for _, name := range slices.Sorted(maps.Keys(missing)) {
		t.Errorf("%s: %s", name, missing[name])
	}
	if runErr != nil {
		t.Errorf("go test: %v\n%s%s", runErr, stderr.String(), out)
	}
}

func TestMatrixChecksFindBadRows(t *testing.T) {
	const head = "| ID | Status | Level | Test |\n|---|---|---|---|\n"
	tests := map[string][]string{"TestHere": {"./a"}, "TestAlsoHere": {"./a"}, "TestTwice": {"./a", "./b"}}
	for _, c := range []struct{ name, rows, want string }{
		{"shipped with its tests", "| XX-1 | shipped | U, M | `TestHere`, `TestAlsoHere`; checklist |", ""},
		{"shipped with a missing test", "| XX-1 | shipped | U | `TestHere`, `TestGone` |", "there is no TestGone"},
		{"planned with a missing test", "| XX-1 | planned | S | `TestHere`, `TestGone` |", ""},
		{"planned with all its tests", "| XX-1 | planned | U | `TestHere` |", "mark this row shipped"},
		{"retired without its test", "| XX-1 | retired | U | `TestGone` |", ""},
		{"planned checklist", "| XX-1 | planned | M | checklist |", ""},
		{"shipped checklist", "| XX-1 | shipped | M | checklist |", ""},
		{"shipped without a checklist", "| XX-1 | shipped | M | - |", "names no test, checklist or job"},
		{"Go level without a test", "| XX-1 | planned | U | checklist |", "needs a Go test"},
		{"unknown status", "| XX-1 | done | U | `TestGone` |", `unknown status "done"`},
		{"unknown system", "| XX-1 | planned | U (Plan9) | `TestGone` |", "unknown operating system"},
		{"two systems", "| XX-1 | planned | U, S (macOS) | `TestGone` |", "split the row"},
		{"repeated id", "| XX-1 | planned | M | a |\n| XX-1 | planned | M | b |", "used twice"},
		{"extra spaces around the id", "| XX-1  | shipped | U | `TestGone` |", "there is no TestGone"},
		{"no spaces around the cells", "|XX-1|shipped|U|`TestGone`|", "there is no TestGone"},
		{"no outer bars", "XX-1 | shipped | U | `TestGone`", "there is no TestGone"},
		{"second table without outer bars", "| XX-1 | shipped | U | `TestHere` |\n\nID | Status | Level | Test\n---|---|---|---\nXX-2 | shipped | U | `TestGone`", "XX-2: shipped, but there is no TestGone"},
		{"table without outer bars or an ID header", "\nId | Status | Level | Test\n---|---|---|---\nXX-1 | shipped | U | `TestGone`", "a table without an ID header"},
		{"prose with a bar and a rule", "\nID or name | either\n\n---\n", ""},
		{"broken id", "| XX1 | shipped | U | `TestHere` |", "not a row id"},
		{"lower-case id", "| xx-1 | shipped | U | `TestHere` |", "not a row id"},
		{"row outside a table", "\n| XX-1 | shipped | U | `TestHere` |", "does not fit"},
		{"second test without backquotes", "| XX-1 | shipped | U | `TestHere`, TestGone |", `not "TestGone"`},
		{"subtest", "| XX-1 | shipped | U | `TestHere`, `TestGone/sub` |", "not \"`TestGone/sub`\""},
		{"test after the semicolon", "| XX-1 | shipped | U, M | `TestHere`; `TestGone` |", "TestGone is not in the list"},
		{"levels without a space", "| XX-1 | planned | U,M | checklist |", "needs a Go test"},
		{"unknown level", "| XX-1 | shipped | X | `TestHere` |", `unknown level "X"`},
		{"shipped without a level", "| XX-1 | shipped | - | checklist |", `level "-" proves nothing`},
		{"planned without a level", "| XX-1 | planned | - | - |", ""},
		{"empty level", "| XX-1 | shipped | | checklist |", `unknown level ""`},
		{"checklist level with a Go test", "| XX-1 | shipped | M | `TestGone` |", "TestGone is not in the list"},
		{"test in two packages", "| XX-1 | shipped | U | `TestTwice` |", "is in ./a and ./b"},
		{"missing cell", "| XX-1 | planned | `TestGone` |", "does not fit"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rows, problems := parseMatrix(head + c.rows + "\n")
			problems = append(problems, checkStatus(rows, tests)...)
			got := strings.Join(problems, "\n")
			if c.want == "" && got != "" || !strings.Contains(got, c.want) {
				t.Errorf("problems = %q, want %q", got, c.want)
			}
		})
	}
	rows, _ := parseMatrix(head + "| XX-1 | shipped | U (macOS), M | `TestHere` |\n")
	if len(rows) != 1 || rows[0].goos != "darwin" {
		t.Errorf("rows = %+v, want one that needs darwin", rows)
	}
}

func TestNotPassedNeedsAPass(t *testing.T) {
	events := `{"Action":"pass","Test":"TestGood"}
{"Action":"skip","Test":"TestSkipped"}
{"Action":"skip","Test":"TestPartly/case"}
{"Action":"pass","Test":"TestPartly"}
{"Action":"fail","Test":"TestBroken"}
{"Action":"pass","Test":"TestUnfinished/case"}
{"Action":"pass"}
`
	got, err := notPassed(strings.NewReader(events), []string{"TestGood", "TestSkipped", "TestPartly", "TestBroken", "TestUnfinished", "TestNotBuilt"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"TestSkipped":    "skipped TestSkipped",
		"TestPartly":     "skipped TestPartly/case",
		"TestBroken":     "failed",
		"TestUnfinished": "did not run on " + runtime.GOOS,
		"TestNotBuilt":   "did not run on " + runtime.GOOS,
	}
	if !maps.Equal(got, want) {
		t.Errorf("notPassed = %v, want %v", got, want)
	}
}
