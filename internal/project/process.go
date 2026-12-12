package project

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/khuebt/herdr-runner-kit/internal/fsutil"
	"github.com/khuebt/herdr-runner-kit/internal/redact"
	"github.com/khuebt/herdr-runner-kit/internal/state"
)

// ProcessPath is the committed process standard: the values the user
// recorded for the checklist, links, keys, patterns and short rules only.
const ProcessPath = "handbook/foundation/process.md"

// Team sizes. The process checklist scales with them.
const (
	TeamSolo  = "solo"
	TeamSmall = "small"
	TeamLarge = "large"
)

// Teams lists the team sizes in checklist order.
var Teams = []string{TeamSolo, TeamSmall, TeamLarge}

// TeamHelp describes the team sizes for flags and messages.
const TeamHelp = "team size: solo (one person), small (2-5 people) or large (6 or more)"

// Levels of a checklist item.
const (
	LevelRequired    = "required"
	LevelRecommended = "recommended"
)

// Kinds of a checklist item. A value is answered with process set; a file
// is a committed file or folder, which the scaffold milestone writes.
const (
	KindValue = "value"
	KindFile  = "file"
)

// ProcessItem is one entry of the process checklist.
type ProcessItem struct {
	Key   string
	Kind  string
	Title string
	// Example is a sample answer of a value item.
	Example string
	// Paths are where a file item usually lives; any of them committed
	// satisfies it. A value recorded for the item replaces them.
	Paths []string
	// Levels holds the item's level for each team size in Teams order; ""
	// leaves it off that team's checklist.
	Levels [3]string
	// Forge scopes the item to a repository host with pull requests: it is
	// off the checklist when repo.host is none.
	Forge bool
	// KitWrites marks a file item the kit's own flows write, such as the
	// backlog with the project records or a request's ticket with that
	// request. The check never lists it missing or pending, and neither
	// the scaffold nor the handbook layout writes it.
	KitWrites bool
}

// Level returns the item's level for team, "" when it is not on that
// team's checklist.
func (it ProcessItem) Level(team string) string {
	if i := slices.Index(Teams, team); i >= 0 {
		return it.Levels[i]
	}
	return ""
}

const (
	must   = LevelRequired
	should = LevelRecommended
)

// Checklist is the process standard a project must have, scaled by team
// size. Jira items apply to teams; file items are written by the scaffold
// milestone from the values, so they count as missing only once it is done.
// Items added after projects started using the checklist are recommended,
// never required, so a process standard that was complete stays complete.
var Checklist = []ProcessItem{
	{
		Key: "repo.host", Kind: KindValue, Title: "where the repository and its pull requests live: github, gitlab, bitbucket or none",
		Example: "bitbucket", Levels: [3]string{must, must, must},
	},
	{
		Key: "jira.board", Kind: KindValue, Title: "link to the Jira board",
		Example: "https://example.atlassian.net/jira/software/projects/ABC/boards/1", Levels: [3]string{"", must, must},
	},
	{
		Key: "jira.key", Kind: KindValue, Title: "Jira project key",
		Example: "ABC", Levels: [3]string{"", must, must},
	},
	{
		Key: "jira.ticket-pattern", Kind: KindValue, Title: "ticket key pattern",
		Example: "ABC-<n>", Levels: [3]string{"", must, must},
	},
	{
		Key: "jira.statuses", Kind: KindValue, Title: "Jira workflow statuses, in order",
		Example: "To Do > In Progress > In Review > Done", Levels: [3]string{"", must, must},
	},
	{
		Key: TicketDiscoveryKey, Kind: KindValue, Title: "Jira ticket the discovery commits carry (gates, process, stages); a milestone's epic goes in jira.epic.M<n>",
		Example: "ABC-12", Levels: [3]string{"", should, should},
	},
	{
		Key: "branch.model", Kind: KindValue, Title: "long-lived branches, where work is cut from and where it merges",
		Example: "feature branches from main, merged by pull request; release/<date> to main", Levels: [3]string{should, must, must},
	},
	{
		Key: "branch.base", Kind: KindValue, Title: "the branch work is cut from and merges back into; the process tool never commits on it",
		Example: "main", Levels: [3]string{should, should, should},
	},
	{
		Key: "branch.pattern", Kind: KindValue, Title: "branch name pattern, holding the ticket key when there is Jira",
		Example: "feat/ABC-<n>-<slug>", Levels: [3]string{must, must, must},
	},
	{
		Key: "branch.protection", Kind: KindValue, Title: "branches nobody pushes to directly, and how changes land on them",
		Example: "main and develop take pull requests only", Levels: [3]string{should, must, must},
	},
	{
		Key: "commit.format", Kind: KindValue, Title: "commit message format, holding the ticket key when there is Jira",
		Example: "ABC-<n> type(scope): subject (Conventional Commits)", Levels: [3]string{must, must, must},
	},
	{
		Key: "pr.title", Kind: KindValue, Title: "pull request title pattern, holding the ticket key when there is Jira",
		Example: "ABC-<n> <summary>", Levels: [3]string{should, must, must},
	},
	{
		Key: "ci.checks", Kind: KindValue, Title: "checks that must pass before a merge, and where they run",
		Example: "lint, typecheck, tests, build and a secret scan in CI on every pull request", Levels: [3]string{must, must, must},
	},
	{
		Key: "dod", Kind: KindValue, Title: "definition of done, or the document that holds it",
		Example: "tests pass, docs updated, reviewed, deployed to staging", Levels: [3]string{must, must, must},
	},
	{
		Key: "review.process", Kind: KindValue, Title: "who reviews and approves a pull request",
		Example: "one approval from someone other than the author", Levels: [3]string{should, must, must},
	},
	{
		Key: "review.paths", Kind: KindValue, Title: "risk areas that always get an independent review, as comma-separated globs",
		Example: "migrations/**, src/auth/**, src/config/permissions.ts", Levels: [3]string{should, should, should},
	},
	{
		Key: "migration.approval", Kind: KindValue, Title: "who must approve a database migration before it merges",
		Example: "the lead approves every migration; the product owner also approves one that changes customer data", Levels: [3]string{"", should, should},
	},
	{
		Key: "release.process", Kind: KindValue, Title: "how a release is cut, versioned, tagged, deployed and noted in the changelog",
		Example: "release/<date> branch, tag vX.Y.Z, changelog entry", Levels: [3]string{should, should, must},
	},
	{
		// Optional: unset, the kit writes the changelog of a live project.
		Key: releaseNotesKey, Kind: KindValue, Title: "who writes the changelog at a release: kit when the process tool writes it, or the command of the repository's own release tool",
		Example: "pnpm release:prepare",
	},
	{
		Key: "release.branch-pattern", Kind: KindValue, Title: "release branch name pattern, or none when releases ship from the base branch",
		Example: "release/<date>", Levels: [3]string{"", should, should},
	},
	{
		Key: "hooks", Kind: KindValue, Title: "local git hooks and what they check",
		Example: "commit-msg checks the commit format and ticket key", Levels: [3]string{"", should, should},
	},
	{
		Key: "files.agents", Kind: KindFile, Title: "agent and contributor rules: commands, branch, commit and pull request naming",
		Paths: []string{"AGENTS.md"}, Levels: [3]string{must, must, must},
	},
	{
		Key: "files.architecture", Kind: KindFile, Title: "architecture: components, data model, interfaces, deployment view and decisions",
		Paths:  []string{"handbook/foundation/architecture.md", "docs/architecture.md", "docs/system-architecture.md"},
		Levels: [3]string{must, must, must},
	},
	{
		Key: "files.conventions", Kind: KindFile, Title: "naming, folder layout and code conventions",
		Paths:  []string{"handbook/foundation/conventions.md", "docs/conventions.md", "docs/code-standards.md"},
		Levels: [3]string{must, must, must},
	},
	{
		Key: "files.test-strategy", Kind: KindFile, Title: "test strategy, CI checks and definition of done",
		Paths:  []string{"handbook/foundation/test-strategy.md", "handbook/foundation/testing.md", "docs/test-strategy.md", "docs/testing.md"},
		Levels: [3]string{must, must, must},
	},
	{
		Key: "files.workflow", Kind: KindFile, Title: "workflow: branches, Jira, commits and pull requests from ticket to merge",
		Paths:  []string{"handbook/foundation/workflow.md", "handbook/workflow", "docs/workflow.md", "docs/team-workflow.md"},
		Levels: [3]string{should, must, must},
	},
	{
		Key: "files.pr-template", Kind: KindFile, Title: "pull request template",
		Paths: []string{
			".github/pull_request_template.md", ".github/PULL_REQUEST_TEMPLATE.md", ".bitbucket/pull_request_template.md",
			".gitlab/merge_request_templates/Default.md", "docs/pull_request_template.md", "pull_request_template.md",
		},
		Levels: [3]string{must, must, must}, Forge: true,
	},
	{
		Key: "review.owners", Kind: KindValue, Title: "code owners: who must review each area of the code, by person or team",
		Example: "src/api: @acme/backend; src/web: @acme/frontend; everything else: @lead", Levels: [3]string{"", "", must},
	},
	{
		Key: "files.codeowners", Kind: KindFile, Title: "code owners who must review their areas",
		Paths:  []string{"CODEOWNERS", ".github/CODEOWNERS", ".gitlab/CODEOWNERS", ".bitbucket/CODEOWNERS", "docs/CODEOWNERS"},
		Levels: [3]string{"", "", must},
	},
	{
		Key: "files.adr", Kind: KindFile, Title: "architecture decision records",
		Paths: []string{"handbook/adr", "docs/adr", "docs/decisions"}, Levels: [3]string{should, should, must},
	},
	{
		Key: "files.onboarding", Kind: KindFile, Title: "onboarding: access, local setup and first steps",
		Paths: []string{
			"handbook/process/onboarding.md", "handbook/onboarding.md", "handbook/foundation/local-setup.md",
			"docs/onboarding.md", "docs/onboarding-getting-started.md", "CONTRIBUTING.md",
		},
		Levels: [3]string{"", should, must},
	},
	{
		Key: "files.review", Kind: KindFile, Title: "review: who reviews, what a review checks and its turnaround",
		Paths: []string{"handbook/process/review.md", "docs/review.md"}, Levels: [3]string{"", should, must},
	},
	{
		Key: "files.release", Kind: KindFile, Title: "release: versioning, steps and release notes",
		Paths:  []string{"handbook/process/release.md", "handbook/workflow/release-and-qa.md", "docs/release.md", "RELEASING.md"},
		Levels: [3]string{"", should, must},
	},
	{
		Key: "files.runbooks", Kind: KindFile, Title: "runbooks: deployment, rollback and incident response",
		Paths: []string{"handbook/runbooks", "handbook/operations", "docs/runbooks"}, Levels: [3]string{"", should, should},
	},
	{
		Key: "files.changelog", Kind: KindFile, Title: "changelog: what each release changed, written for its users",
		Paths: []string{"CHANGELOG.md", "CHANGES.md", "docs/CHANGELOG.md"}, Levels: [3]string{"", should, should},
	},
	{
		Key: "files.backlog", Kind: KindFile, Title: "backlog of requests and ideas, written with the project records",
		Paths: []string{BacklogPath}, Levels: [3]string{should, should, should}, KitWrites: true,
	},
	{
		// Off every team's checklist: the default folder needs no answer;
		// a repository whose layout rules refuse it records one folder.
		Key: InitiativesKey, Kind: KindFile, Title: "folder of initiative delta packs, one file <slug>-pack-v<n>.md each; unset keeps handbook/product/initiatives/<slug>/pack-v<n>/pack.md",
		Paths: []string{InitiativesDir},
	},
	{
		Key: RequestsKey, Kind: KindFile, Title: "folder of request tickets, one file per ticket key, written as each request is taken in",
		Paths: []string{RequestsDir}, Levels: [3]string{"", should, should}, KitWrites: true,
	},
	{Key: "render.project", Kind: KindValue, Title: "owner of project.md: kit, hand or off", Example: renderKit},
	{Key: "render.decisions", Kind: KindValue, Title: "owner of decisions.md: kit, hand or off", Example: renderKit},
	{Key: "render.backlog", Kind: KindValue, Title: "owner of backlog.md: kit, hand or off", Example: renderKit},
	{Key: "render.roadmap", Kind: KindValue, Title: "owner of roadmap.md: kit, hand or off", Example: renderKit},
}

// ProcessItemByKey returns the checklist item key.
func ProcessItemByKey(key string) (ProcessItem, bool) {
	i := slices.IndexFunc(Checklist, func(it ProcessItem) bool { return it.Key == key })
	if i < 0 {
		return ProcessItem{}, false
	}
	return Checklist[i], true
}

// CheckTeam refuses a team size that is not one of Teams. "" is allowed:
// a project may not have one yet.
func CheckTeam(team string) error {
	if team != "" && !slices.Contains(Teams, team) {
		return fmt.Errorf("team %q: want one of %s", team, strings.Join(Teams, ", "))
	}
	return nil
}

// ProcessGap is a checklist item the project lacks.
type ProcessGap struct {
	Item  ProcessItem
	Level string
	// Paths are where a file item was looked for; Recorded is set when
	// they are the value the process standard records for it.
	Paths    []string
	Recorded bool
}

// ProcessCheck is the checklist of a project held against its committed
// process standard.
type ProcessCheck struct {
	Project string
	// Team is the record's team size, "" when it is not set; the
	// checklist then holds only the team size itself.
	Team string
	// Missing lists the items the project lacks, in checklist order.
	Missing []ProcessGap
	// Pending lists the file items the scaffold milestone still writes.
	Pending []ProcessGap
	// Handbook is set once the project adopted the standard handbook
	// layout. Before that a missing handbook file only warns.
	Handbook bool
	// Requests is the layout for cards the runners will commit.
	Requests RequestLayout
}

// Required returns the missing required items.
func (c ProcessCheck) Required() []ProcessGap { return c.gaps(LevelRequired) }

// Recommended returns the missing recommended items.
func (c ProcessCheck) Recommended() []ProcessGap { return c.gaps(LevelRecommended) }

func (c ProcessCheck) gaps(level string) []ProcessGap {
	var out []ProcessGap
	for _, g := range c.Missing {
		if g.Level == level {
			out = append(out, g)
		}
	}
	return out
}

// Summary is one line on where the process standard stands.
func (c ProcessCheck) Summary() string {
	if c.Team == "" {
		return "team size not set (required)"
	}
	head := fmt.Sprintf("%s team", c.Team)
	r, o := len(c.Required()), len(c.Recommended())
	switch {
	case r == 0 && o == 0:
		head += ": complete"
	default:
		head += fmt.Sprintf(": %d required and %d recommended item(s) missing", r, o)
	}
	if len(c.Pending) > 0 {
		head += fmt.Sprintf("; %s writes %d file(s)", ScaffoldMilestone, len(c.Pending))
	}
	return head
}

// Lines lists every missing item, then the files the scaffold milestone
// writes, one per line.
func (c ProcessCheck) Lines() []string {
	var lines []string
	for _, g := range c.Missing {
		lines = append(lines, fmt.Sprintf("%-11s %s", g.Level, gapText(g)))
	}
	for _, g := range c.Pending {
		lines = append(lines, fmt.Sprintf("%-11s %s", ScaffoldMilestone+" writes", gapText(g)))
	}
	if !c.Handbook && slices.ContainsFunc(c.Missing, func(g ProcessGap) bool { return handbookItem(g.Item) }) {
		lines = append(lines, fmt.Sprintf("the handbook layout is not adopted, so missing handbook files only warn; see what adopting it adds with: hrk project handbook apply %s --dry-run", c.Project))
	}
	return lines
}

func gapText(g ProcessGap) string {
	if g.Item.Kind == KindFile {
		return fmt.Sprintf("%s: %s (at %s)", g.Item.Key, g.Item.Title, strings.Join(g.Paths, " or "))
	}
	return fmt.Sprintf("%s: %s, such as %q", g.Item.Key, g.Item.Title, g.Item.Example)
}

// SetCommand is the command that records the missing values, for messages.
func (c ProcessCheck) SetCommand() string {
	if c.Team == "" {
		return fmt.Sprintf("hrk project team <%s> --project %s", strings.Join(Teams, "|"), c.Project)
	}
	return fmt.Sprintf("hrk project process set --project %s key=value ...", c.Project)
}

// Err refuses work while a required item is missing. A missing team size
// is asked first, since the checklist depends on it.
func (c ProcessCheck) Err() error {
	if c.Team == "" {
		return fmt.Errorf("project %s has no team size, which its process checklist depends on; ask the user (%s), then record it with: %s",
			c.Project, TeamHelp, c.SetCommand())
	}
	missing := c.Required()
	if len(missing) == 0 {
		return nil
	}
	keys := make([]string, len(missing))
	for i, g := range missing {
		keys[i] = g.Item.Key
	}
	return fmt.Errorf("the process standard of %s (%s team) misses %d required item(s): %s; %s, then retry; hrk project check %s lists them",
		c.Project, c.Team, len(missing), strings.Join(keys, ", "), c.fillSteps(missing, ""), c.Project)
}

// filesOnly reports whether every missing required item is a file.
func (c ProcessCheck) filesOnly() bool {
	return !slices.ContainsFunc(c.Required(), func(g ProcessGap) bool { return g.Item.Kind != KindFile })
}

// fillSteps says how to fill the missing items: ask the user for the
// values and record them, and create and commit each missing file, or
// record where it lives when no path is recorded for it yet. also widens
// the values asked for, such as to the recommended ones.
func (c ProcessCheck) fillSteps(missing []ProcessGap, also string) string {
	var values, steps []string
	for _, g := range missing {
		switch {
		case g.Item.Kind != KindFile:
			values = append(values, g.Item.Key)
		case g.Recorded:
			steps = append(steps, fmt.Sprintf("create and commit %s, the path %s records", strings.Join(g.Paths, " or "), g.Item.Key))
		default:
			steps = append(steps, fmt.Sprintf("create and commit %s, or record where the repository keeps it: hrk project process set --project %s %s=<path>",
				strings.Join(g.Paths, " or "), c.Project, g.Item.Key))
		}
	}
	if len(values) > 0 {
		steps = append([]string{fmt.Sprintf("ask the user for every missing value (%s)%s in one message, record them with: %s", strings.Join(values, ", "), also, c.SetCommand())}, steps...)
	}
	return strings.Join(steps, "; ")
}

// Warning is the note on missing recommended items, "" when none.
func (c ProcessCheck) Warning() string {
	missing := c.Recommended()
	if len(missing) == 0 {
		return ""
	}
	keys := make([]string, len(missing))
	for i, g := range missing {
		keys[i] = g.Item.Key
	}
	return fmt.Sprintf("warning: the process standard of %s lacks %d recommended item(s): %s; record them with: %s",
		c.Project, len(missing), strings.Join(keys, ", "), c.SetCommand())
}

// processFile is the front matter of the process standard.
type processFile struct {
	Values map[string]string `yaml:"values"`
}

// ParseProcess reads the values of a process standard. Keys the checklist
// does not know are kept, so a newer checklist's values survive.
func ParseProcess(data []byte) (map[string]string, error) {
	front, _, err := splitFrontMatter(data)
	if err != nil {
		return nil, fmt.Errorf("%s %w", ProcessPath, err)
	}
	var f processFile
	if err := yaml.Unmarshal(front, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", ProcessPath, err)
	}
	if f.Values == nil {
		f.Values = map[string]string{}
	}
	return f.Values, nil
}

// CommittedProcess reads the process standard committed at HEAD of root;
// none yet, or no commit yet, reads as no values.
func CommittedProcess(ctx context.Context, root string) (map[string]string, error) {
	if _, err := git(ctx, root, "rev-parse", "--verify", "-q", "HEAD"); err != nil {
		return map[string]string{}, nil
	}
	data, ok, err := committedFile(ctx, root, ProcessPath)
	if err != nil || !ok {
		return map[string]string{}, err
	}
	values, err := ParseProcess(data)
	if err != nil && !errors.Is(err, errNoFrontMatter) {
		return nil, fmt.Errorf("%w. Restore or repair the values front matter in %s, including any render.* keys, commit the file, then run hrk project check and retry", err, ProcessPath)
	}
	return values, err
}

// CheckProcess holds rec's checklist against the process standard
// committed at HEAD of root. A file item is looked for at HEAD; before the
// scaffold milestone is done, one that is not there is pending, as the
// scaffold writes it. Until the project adopts the handbook layout, a
// handbook file is at most recommended.
func CheckProcess(ctx context.Context, root string, rec Record) (ProcessCheck, error) {
	c := ProcessCheck{Project: rec.Name, Team: rec.Team, Handbook: rec.Handbook > 0}
	values, err := CommittedProcess(ctx, root)
	if err != nil {
		return c, err
	}
	if c.Requests, err = requestLayout(values); err != nil {
		return c, err
	}
	if values[RequestsKey] != "" {
		if err := checkRequestFolderAt(ctx, root, "HEAD", c.Requests.Dir()); err != nil {
			return c, err
		}
		if err := c.Requests.checkIgnored(ctx, root); err != nil {
			return c, err
		}
	}
	if rec.Team == "" {
		return c, nil
	}
	// A live project, or one being adopted, has no scaffold milestone to
	// write its files: a file it lacks is missing.
	scaffolded := scaffoldDone(rec) || rec.Live() || rec.Adoption != nil
	for _, it := range Checklist {
		level := it.Level(rec.Team)
		if level == "" || (it.Forge && noForge(values)) {
			continue
		}
		if !c.Handbook && handbookItem(it) {
			level = LevelRecommended
		}
		v := strings.TrimSpace(values[it.Key])
		if it.Kind == KindValue {
			if v == "" {
				c.Missing = append(c.Missing, ProcessGap{Item: it, Level: level})
			}
			continue
		}
		if it.KitWrites {
			continue
		}
		paths := it.Paths
		if v != "" {
			paths = []string{v}
		}
		found, err := anyCommitted(ctx, root, paths)
		if err != nil {
			return c, err
		}
		gap := ProcessGap{Item: it, Level: level, Paths: paths, Recorded: v != ""}
		switch {
		case found:
		case scaffolded:
			c.Missing = append(c.Missing, gap)
		default:
			c.Pending = append(c.Pending, gap)
		}
	}
	return c, nil
}

// noForge reports whether the recorded repo.host is none.
func noForge(values map[string]string) bool {
	return strings.EqualFold(strings.TrimSpace(values["repo.host"]), "none")
}

// RequireProcess refuses work while rec's process standard misses a
// required item.
func RequireProcess(ctx context.Context, root string, rec Record) error {
	c, err := CheckProcess(ctx, root, rec)
	if err != nil {
		return fmt.Errorf("read the process standard: %w", err)
	}
	return c.Err()
}

// scaffoldDone reports whether the scaffold milestone of rec is done.
func scaffoldDone(rec Record) bool {
	return slices.ContainsFunc(rec.Milestones, func(m Milestone) bool {
		return m.ID == ScaffoldMilestone && m.Status == MilestoneDone
	})
}

// anyCommitted reports whether HEAD of root holds one of paths, a file or
// a folder. A repository without commits holds none.
func anyCommitted(ctx context.Context, root string, paths []string) (bool, error) {
	if _, err := git(ctx, root, "rev-parse", "--verify", "-q", "HEAD"); err != nil {
		return false, nil
	}
	for _, p := range paths {
		id, err := committedID(ctx, root, p)
		if err != nil {
			return false, err
		}
		if id != "" {
			return true, nil
		}
	}
	return false, nil
}

// maxProcessValue bounds one recorded value: a link, key, pattern or
// short rule, never a document.
const maxProcessValue = 300

var jiraKey = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,9}$`)

// ParseProcessValues reads key=value arguments. A value is one line of at
// most maxProcessValue characters; an empty one removes the key. A value
// that looks like a secret is refused, naming only its key.
func ParseProcessValues(args []string) (map[string]string, error) {
	if len(args) == 0 {
		return nil, errors.New("give at least one key=value")
	}
	out := map[string]string{}
	for _, a := range args {
		key, value, ok := strings.Cut(a, "=")
		key = strings.TrimSpace(key)
		if !ok || key == "" {
			return nil, fmt.Errorf("%q: want key=value", firstWord(a))
		}
		it, known := ProcessItemByKey(key)
		if epicKey.MatchString(key) {
			it, known = ProcessItem{Key: key, Kind: KindValue, Example: "ABC-40"}, true
		}
		if !known {
			return nil, fmt.Errorf("unknown process key %q: want one of %s, or jira.epic.M<n>", key, strings.Join(ProcessKeys(), ", "))
		}
		if _, twice := out[key]; twice {
			return nil, fmt.Errorf("%s is given twice", key)
		}
		value = oneLine(value)
		if err := checkProcessValue(it, value); err != nil {
			return nil, err
		}
		out[key] = value
	}
	return out, nil
}

// firstWord shortens an argument for an error, so a stray value is never
// echoed whole.
func firstWord(s string) string {
	if f := strings.Fields(s); len(f) > 0 {
		return clip(redact.Secrets(f[0]), 40)
	}
	return ""
}

func checkProcessValue(it ProcessItem, v string) error {
	switch {
	case v == "":
		return nil
	case len([]rune(v)) > maxProcessValue:
		return fmt.Errorf("%s is longer than %d characters; record a link to the document that holds it instead", it.Key, maxProcessValue)
	case hasSecret(v):
		return fmt.Errorf("%s looks like it holds a secret; the process standard keeps links, keys and rules only, never credentials", it.Key)
	case strings.HasPrefix(it.Key, "render."):
		return checkRenderOwner(it.Key, v)
	case it.Key == "jira.key" && !jiraKey.MatchString(v):
		return fmt.Errorf("jira.key %q: want the project key, 2-10 capital letters, digits or _ starting with a letter, such as ABC", v)
	case (it.Key == TicketDiscoveryKey || epicKey.MatchString(it.Key)) && !ticketValue.MatchString(v):
		return fmt.Errorf("%s %q: want a ticket key, the Jira project key, a dash and a number, such as ABC-12", it.Key, v)
	case it.Key == "branch.base":
		if err := CheckBranchName(v); err != nil {
			return fmt.Errorf("%s %w", it.Key, err)
		}
	case it.Key == "review.paths":
		return checkGlobList(it, v)
	case it.KitWrites && it.Key != RequestsKey && v != it.Paths[0]:
		return fmt.Errorf("%s: the kit writes it at %s and reads no other path yet, so another path cannot be recorded; leave it unset", it.Key, it.Paths[0])
	case it.Kind == KindFile:
		clean := path.Clean(v)
		if path.IsAbs(v) || filepath.IsAbs(v) || clean != v || clean == "." || strings.HasPrefix(clean, "../") || clean == ".." {
			return fmt.Errorf("%s %q: want a clean path relative to the repository root, such as %s", it.Key, v, it.Paths[0])
		}
		if (it.Key == InitiativesKey || it.Key == RequestsKey) && !plainRecordedPath(v) ||
			it.Key == RequestsKey && strings.ContainsRune(v, '\\') {
			return fmt.Errorf("%s %q: want a plain folder path outside guarded folders", it.Key, v)
		}
		if it.Key == "files.changelog" {
			return checkChangelogPath(it, v, RequestLayout{})
		}
	}
	return nil
}

// checkChangelogPath refuses a changelog path release notes must not
// write: a file that is not markdown, or one the kit writes for another
// purpose, such as the rendered records, the process standard or a
// request card.
func checkChangelogPath(it ProcessItem, v string, requests RequestLayout) error {
	if ext := strings.ToLower(path.Ext(v)); ext != ".md" && ext != ".markdown" {
		return fmt.Errorf("%s %q: want a markdown file, such as %s", it.Key, v, it.Paths[0])
	}
	if slices.Contains(RenderedPaths, v) || v == ProcessPath ||
		underDir(v, (RequestLayout{}).Dir()+"/") || underDir(v, requests.Dir()+"/") {
		return fmt.Errorf("%s %q is a file the kit writes for another purpose; want a changelog of its own, such as %s", it.Key, v, it.Paths[0])
	}
	return nil
}

// CheckBranchName refuses a name that is not one local branch name, as
// git check-ref-format --branch would, or that names a remote or ref, such
// as origin/main or refs/heads/main. It is the rule for branch.base.
func CheckBranchName(v string) error {
	bad := strings.ContainsFunc(v, func(r rune) bool { return r <= ' ' || r == 0x7f || strings.ContainsRune("~^:?*[\\", r) }) ||
		v == "@" || v == "HEAD" || strings.HasPrefix(v, "-") || strings.HasSuffix(v, ".") ||
		strings.Contains(v, "..") || strings.Contains(v, "@{")
	for _, part := range strings.Split(v, "/") {
		bad = bad || part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock")
	}
	switch {
	case bad:
		return fmt.Errorf("%q: want one branch name, such as main", v)
	case strings.HasPrefix(v, "refs/") || strings.HasPrefix(v, "origin/") || strings.HasPrefix(v, "remotes/"):
		return fmt.Errorf("%q: want the branch name without a remote or refs/ prefix, such as main", v)
	}
	return nil
}

// checkGlobList refuses a value that is not a comma-separated list of
// clean globs relative to the repository root, each given once. Braces
// are refused: glob matching has no {a,b} syntax, and the comma inside
// would split one glob into two wrong ones.
func checkGlobList(it ProcessItem, v string) error {
	if strings.ContainsAny(v, "{}") {
		return fmt.Errorf("%s holds a brace; globs have no {a,b} syntax, so list each path as its own glob, such as %s", it.Key, it.Example)
	}
	seen := map[string]bool{}
	for _, g := range strings.Split(v, ",") {
		g = strings.TrimSpace(g)
		clean := path.Clean(g)
		switch {
		case g == "":
			return fmt.Errorf("%s holds an empty glob; separate globs with one comma, such as %s", it.Key, it.Example)
		case strings.ContainsFunc(g, func(r rune) bool { return r <= ' ' || r == 0x7f }):
			return fmt.Errorf("%s glob %q holds a space; separate globs with commas, such as %s", it.Key, g, it.Example)
		case path.IsAbs(g) || filepath.IsAbs(g) || clean != g || clean == "." || clean == ".." || strings.HasPrefix(clean, "../"):
			return fmt.Errorf("%s glob %q: want a clean path relative to the repository root, such as %s", it.Key, g, it.Example)
		case seen[g]:
			return fmt.Errorf("%s glob %q is given twice", it.Key, g)
		}
		if _, err := path.Match(g, ""); err != nil {
			return fmt.Errorf("%s glob %q is not a valid glob: %w", it.Key, g, err)
		}
		seen[g] = true
	}
	return nil
}

var urlRe = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://\S+`)

// hasSecret reports whether a process value holds a secret. A URL is judged
// by its parts: a password or token in the userinfo, query or fragment is a
// secret, but its path is not, so a document link whose id is long is kept
// and ssh://git@host/... is not read as holding a password.
func hasSecret(v string) bool {
	rest := v
	for _, raw := range urlRe.FindAllString(v, -1) {
		rest = strings.Replace(rest, raw, " ", 1)
		u, err := url.Parse(raw)
		if err != nil {
			return true
		}
		if u.User != nil {
			if _, has := u.User.Password(); has || redact.Found(u.User.Username()) {
				return true
			}
		}
		if redact.Found(u.RawQuery) || redact.Found(u.Fragment) {
			return true
		}
	}
	return redact.Found(rest)
}

// ProcessKeys lists the checklist keys in order.
func ProcessKeys() []string {
	keys := make([]string, len(Checklist))
	for i, it := range Checklist {
		keys[i] = it.Key
	}
	return keys
}

// The opening lines of the process standard. They name no tool, and say
// what is true: the values are recorded through the process tool or by
// hand, and the table is rewritten from them when the tool records one.
const (
	processHeader = "<!-- The project's process standard: links, keys, patterns and short rules, never a secret. The values in the front matter are recorded with the process tool or edited by hand; the table below is rewritten from them when the tool records a value. -->"
	processIntro  = "The team size is kept in the project record, and the process tool's check lists what is missing for it."
)

// legacyProcessLines are the opening lines earlier releases wrote into the
// process standard, which named the kit, each with the line replacing it.
var legacyProcessLines = [][2]string{
	{"<!-- written by herdr-runner-kit; record values with hrk project process set. Links, keys, patterns and short rules only: never a secret. -->", processHeader},
	{"The team size is kept in the project record. `hrk project check` lists what is missing for it.", processIntro},
}

// refreshProcessHeader replaces the opening lines an earlier release
// wrote into the process standard committed at root, leaving its values
// and every other line as they are. It touches the file only while it is
// carries a generated header and is unchanged since HEAD, staged or not, so a change of the user's never
// joins a kit commit, and reports whether it rewrote it.
func refreshProcessHeader(ctx context.Context, root string) (bool, error) {
	committed, ok, err := committedFile(ctx, root, ProcessPath)
	if err != nil || !ok {
		return false, nil //nolint:nilerr // no commit yet, or none holds it: nothing to refresh
	}
	full := filepath.Join(root, ProcessPath)
	current, err := os.ReadFile(full)
	if err != nil || !bytes.Equal(current, committed) {
		return false, nil //nolint:nilerr // a missing or changed file is the user's to commit
	}
	if changed, err := staged(ctx, root, []string{ProcessPath}); err != nil || changed {
		return false, err
	}
	out := committed
	for _, l := range legacyProcessLines {
		out = bytes.Replace(out, []byte(l[0]+"\n"), []byte(l[1]+"\n"), 1)
	}
	if bytes.Equal(out, committed) {
		return false, nil
	}
	paths, err := writable(root, []string{ProcessPath})
	if err != nil || len(paths) == 0 {
		return false, err
	}
	if err := fsutil.WriteFileAtomic(full, out, 0o644); err != nil {
		return false, fmt.Errorf("write %s: %w", ProcessPath, err)
	}
	return true, nil
}

// RenderProcess writes the process standard: the values as front matter,
// which ParseProcess reads back, then a table of the whole checklist with its
// level for each team size.
func RenderProcess(values map[string]string) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString("---\n")
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(processFile{Values: values}); err != nil {
		return nil, fmt.Errorf("encode %s: %w", ProcessPath, err)
	}
	if err := enc.Close(); err != nil {
		return nil, fmt.Errorf("encode %s: %w", ProcessPath, err)
	}
	b.WriteString("---\n")
	b.WriteString(processHeader + "\n\n")
	b.WriteString("# Process standard\n\n")
	b.WriteString(processIntro + "\n\n")
	b.WriteString(ProcessTable(values))
	return b.Bytes(), nil
}

// ProcessTable is the checklist as a markdown table with each item's level
// per team size and recorded value, or a file item's usual paths. It does
// not depend on the team size, so it never goes stale when that changes.
func ProcessTable(values map[string]string) string {
	var b strings.Builder
	b.WriteString("| Item | What | Solo | Small | Large | Value |\n|---|---|---|---|---|---|\n")
	for _, it := range Checklist {
		v := values[it.Key]
		if v == "" && it.Kind == KindFile {
			v = "default: " + strings.Join(it.Paths, " or ")
		} else if v == "" && strings.HasPrefix(it.Key, "render.") {
			v = "default: " + renderKit
		}
		fmt.Fprintf(&b, "| `%s` | %s | %s | %s | %s | %s |\n", it.Key, cell(it.Title),
			orDash(it.Levels[0]), orDash(it.Levels[1]), orDash(it.Levels[2]), cell(orDash(v)))
	}
	return b.String()
}

func cell(s string) string { return strings.ReplaceAll(oneLine(s), "|", `\|`) }

// ProcessSet is what SetProcess recorded.
type ProcessSet struct {
	// Commit is the commit that holds the process standard, "" when the
	// values were already recorded.
	Commit string
	Check  ProcessCheck
}

// SetProcess records values in the process standard of project name and
// commits that file alone. It refuses while the main checkout is busy.
func SetProcess(ctx context.Context, s *state.Store, name string, values map[string]string) (ProcessSet, error) {
	return setProcess(ctx, s, name, values, false)
}

// setProcess is SetProcess; goingLive guards the commit as on a live
// project, for an adoption that applies its decisions before it goes live.
func setProcess(ctx context.Context, s *state.Store, name string, values map[string]string, goingLive bool) (ProcessSet, error) {
	p, err := s.ProjectByName(name)
	if err != nil {
		return ProcessSet{}, err
	}
	if p.Reserved {
		return ProcessSet{}, fmt.Errorf("project %s is still being set up", name)
	}
	unlock, err := s.LockProject(name, "checkout")
	if err != nil {
		return ProcessSet{}, err
	}
	defer unlock()
	if err := checkCheckout(ctx, s, p); err != nil {
		return ProcessSet{}, err
	}
	rec, err := Load(s, name)
	if err != nil {
		return ProcessSet{}, err
	}
	full := filepath.Join(p.Path, ProcessPath)
	current, err := CommittedProcess(ctx, p.Path)
	if err != nil {
		return ProcessSet{}, fmt.Errorf("%w; fix the file or remove it, then retry", err)
	}
	guard := rec
	if goingLive {
		guard.Mode = ModeLive
	}
	// Neither the base the committed values give nor the one being
	// recorded may take the commit; a broken committed base is skipped
	// so it can be put right.
	if err := checkLiveOldBase(ctx, p.Path, guard, current, branchHint{slug: "process-standard"}); err != nil {
		return ProcessSet{}, err
	}
	var ownership []string
	for k, v := range values {
		if strings.HasPrefix(k, "render.") && v != current[k] {
			owner := v
			if owner == "" {
				owner = renderKit
			}
			if err := checkRenderOwner(k, owner); err != nil {
				return ProcessSet{}, err
			}
			ownership = append(ownership, fmt.Sprintf("Record %s=%s.", k, owner))
		}
		if v == "" {
			delete(current, k)
		} else {
			current[k] = v
		}
	}
	layout, err := requestLayout(current)
	if err != nil {
		return ProcessSet{}, err
	}
	if current[RequestsKey] != "" {
		if err := checkRequestFolderAt(ctx, p.Path, "HEAD", layout.Dir()); err != nil {
			return ProcessSet{}, err
		}
	}
	if values[RequestsKey] != "" {
		if err := checkRequestFolders(p.Path, layout.Dir()); err != nil {
			return ProcessSet{}, err
		}
		if err := layout.checkIgnored(ctx, p.Path); err != nil {
			return ProcessSet{}, err
		}
	}
	if _, requestsChanged := values[RequestsKey]; requestsChanged || values["files.changelog"] != "" {
		if _, err := ChangelogPath(current); err != nil {
			return ProcessSet{}, err
		}
	}
	if err := checkLiveBaseWith(ctx, p.Path, guard, current, branchHint{slug: "process-standard"}); err != nil {
		return ProcessSet{}, err
	}
	if v, ok := values["branch.pattern"]; ok {
		if w := branchPatternWarning(v); w != "" {
			fmt.Fprintf(noKeyOut, "warning: %s\n", w)
		}
	}
	data, err := RenderProcess(current)
	if err != nil {
		return ProcessSet{}, err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return ProcessSet{}, fmt.Errorf("create %s: %w", filepath.Dir(ProcessPath), err)
	}
	if err := fsutil.WriteFileAtomic(full, data, 0o644); err != nil {
		return ProcessSet{}, fmt.Errorf("write %s: %w", ProcessPath, err)
	}
	if out, err := gitLocked(ctx, p.Path, "add", "--", ProcessPath); err != nil {
		return ProcessSet{}, fmt.Errorf("git add: %s", firstLine(out, err))
	}
	var set ProcessSet
	changed, err := staged(ctx, p.Path, []string{ProcessPath})
	if err != nil {
		return ProcessSet{}, err
	}
	if changed {
		keys := make([]string, 0, len(values))
		for k := range values {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		// The standard being written counts: a key recorded here is the
		// one this commit carries. The subject stays within 100
		// characters, ticket included; when the keys do not fit, it
		// counts them and the body lists them, never cut short.
		msg := kitMessage(ctx, p.Path, guard, current, "docs(process): record "+strings.Join(keys, ", "))
		if len([]rune(msg)) > 100 {
			msg = kitMessage(ctx, p.Path, guard, current, fmt.Sprintf("docs(process): record %d process values", len(keys))) +
				"\n\n" + strings.Join(keys, ", ")
		}
		if set.Commit, err = commitPaths(ctx, p.Path, msg, []string{ProcessPath}); err != nil {
			return ProcessSet{}, err
		}
		if len(ownership) > 0 {
			slices.Sort(ownership)
			if err := AddDecision(s, name, strings.Join(ownership, " "), time.Now()); err != nil {
				return set, fmt.Errorf("committed %s, but could not log the render ownership decision: %w", set.Commit, err)
			}
		}
	}
	set.Check, err = CheckProcess(ctx, p.Path, rec)
	return set, err
}

// SetTeam records the team size of project name, as one more change for
// the next commit.
func SetTeam(s *state.Store, name, team string) (Record, error) {
	if team == "" {
		return Record{}, fmt.Errorf("give the %s", TeamHelp)
	}
	if err := CheckTeam(team); err != nil {
		return Record{}, err
	}
	r, err := Update(s, name, func(r *Record) error {
		if r.Team == team {
			return errUnchangedRecord
		}
		r.Decisions = append(r.Decisions, Decision{At: stamp(time.Now()), Text: "team size set to " + team})
		r.Team = team
		return nil
	})
	if errors.Is(err, errUnchangedRecord) {
		return Load(s, name)
	}
	return r, err
}

// ProcessItemsText lists the checklist of team for a runner, one item per
// line: its key, level and kind, what it is, and a file item's usual
// paths. It leaves out the files the kit's own flows write, which the
// scaffold must not. It is "" when team is not set.
func ProcessItemsText(team string) string {
	var lines []string
	for _, it := range Checklist {
		level := it.Level(team)
		if level == "" || it.KitWrites {
			continue
		}
		line := fmt.Sprintf("- %s (%s %s): %s", it.Key, level, it.Kind, it.Title)
		if it.Kind == KindFile {
			line += "; usually at " + strings.Join(it.Paths, " or ")
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}
