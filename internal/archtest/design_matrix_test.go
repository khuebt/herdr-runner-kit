package archtest

import (
	"encoding/json"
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
	matrixRow      = regexp.MustCompile(`^\| [A-Z]{2}-[0-9]+ \|`)
	matrixTestName = regexp.MustCompile("`(Test[A-Za-z0-9_]+)`")
	// goLevel matches the levels that a Go test proves, with the operating
	// system the test needs, if any.
	goLevel = regexp.MustCompile(`^[US](?: \((\w+)\))?$`)
)

// designRow is one row of the behaviour matrix.
type designRow struct {
	id, status string
	tests      []string // Go tests the row names
	goos       string   // where its tests must pass; empty means the Linux job
}

// parseMatrix reads the rows of every table and lists the malformed ones.
func parseMatrix(text string) (rows []designRow, problems []string) {
	var header []string
	seen := map[string]bool{}
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		cells := strings.Split(strings.Trim(line, "|"), " | ")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		if strings.HasPrefix(line, "| ID |") {
			header = cells
			continue
		}
		if !matrixRow.MatchString(line) {
			continue
		}
		id := cells[0]
		fail := func(format string, args ...any) {
			problems = append(problems, id+": "+fmt.Sprintf(format, args...))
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
		for _, m := range matrixTestName.FindAllStringSubmatch(cells[test], -1) {
			row.tests = append(row.tests, m[1])
		}
		systems := map[string]bool{}
		for l := range strings.SplitSeq(cells[level], ", ") {
			m := goLevel.FindStringSubmatch(l)
			if m == nil {
				continue
			}
			switch m[1] {
			case "", "Linux":
				systems[""] = true
			case "macOS":
				systems["darwin"] = true
			default:
				fail("unknown operating system in level %q", l)
			}
		}
		if len(systems) > 1 {
			fail("its tests need two operating systems; split the row")
		}
		for goos := range systems {
			row.goos = goos
		}
		if len(systems) > 0 && len(row.tests) == 0 {
			fail("level %q needs a Go test", cells[level])
		}
		if cells[test] == "" || cells[test] == "-" && row.status == "shipped" {
			fail("it names no test, checklist or job")
		}
		rows = append(rows, row)
	}
	return rows, problems
}

// checkStatus compares each row's status with the tests that exist.
func checkStatus(rows []designRow, exists func(test string) bool) (problems []string) {
	for _, r := range rows {
		missing := slices.DeleteFunc(slices.Clone(r.tests), exists)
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
		for _, decl := range f.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && strings.HasPrefix(fn.Name.Name, "Test") {
				tests[fn.Name.Name] = append(tests[fn.Name.Name], "./"+filepath.ToSlash(dir))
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
	tests := goTests(t)
	for _, p := range checkStatus(readMatrix(t), func(name string) bool { return tests[name] != nil }) {
		t.Errorf("%s: %s", designMatrix, p)
	}
}

// notPassed reads `go test -json` output and says, for each name that did not
// pass, what happened. A skip anywhere inside a test counts against it.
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
			passed[name] = true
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
	exists := func(name string) bool { return name == "TestHere" || name == "TestAlsoHere" }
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
		{"missing cell", "| XX-1 | planned | `TestGone` |", "does not fit"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rows, problems := parseMatrix(head + c.rows + "\n")
			problems = append(problems, checkStatus(rows, exists)...)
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
{"Action":"pass"}
`
	got, err := notPassed(strings.NewReader(events), []string{"TestGood", "TestSkipped", "TestPartly", "TestBroken", "TestNotBuilt"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"TestSkipped":  "skipped TestSkipped",
		"TestPartly":   "skipped TestPartly/case",
		"TestBroken":   "failed",
		"TestNotBuilt": "did not run on " + runtime.GOOS,
	}
	if !maps.Equal(got, want) {
		t.Errorf("notPassed = %v, want %v", got, want)
	}
}
