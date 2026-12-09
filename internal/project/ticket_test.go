package project

import (
	"context"
	"strings"
	"testing"
)

const msg = "docs(project): approve spec v2"

func TestWithTicketFollowsCommitFormat(t *testing.T) {
	for _, c := range []struct {
		name, format, key, want string
	}{
		{"no key leaves the message", "ABC-<n> type(scope): subject", "", msg},
		{"key first", "ABC-<n> type(scope): subject (Conventional Commits)", "ABC-12", "ABC-12 " + msg},
		{"key first, bracketed", "[ABC-<n>] type: subject", "ABC-12", "[ABC-12] " + msg},
		{"key first, colon", "ABC-<n>: type(scope): subject", "ABC-12", "ABC-12: " + msg},
		{"key after the type", "type(scope): ABC-<n> subject", "ABC-12", "docs(project): ABC-12 approve spec v2"},
		{"key after the type, bracketed", "type(scope): [ABC-<n>] subject", "ABC-12", "docs(project): [ABC-12] approve spec v2"},
		{"key last", "type(scope): subject ABC-<n>", "ABC-12", msg + " ABC-12"},
		{"key last, in parentheses", "type: subject (ABC-<n>)", "ABC-12", msg + " (ABC-12)"},
		{"key placeholder", "<ticket> type(scope): subject", "ABC-12", "ABC-12 " + msg},
		{"sample key", "ABC-123 type(scope): subject", "ABC-12", "ABC-12 " + msg},
		{"no format puts the key first", "", "ABC-12", "ABC-12 " + msg},
		{"a format without a key place leaves the message", "type(scope): subject", "ABC-12", msg},
		{"a key already in the message is not repeated", "ABC-<n> type(scope): subject", "ABC-12", msg},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := msg
			if strings.Contains(c.name, "already") {
				m = "ABC-12 " + msg
				c.want = m
			}
			if got := WithTicket(c.format, c.key, m); got != c.want {
				t.Errorf("WithTicket(%q, %q) = %q, want %q", c.format, c.key, got, c.want)
			}
		})
	}
}

func TestTicketKeyByScope(t *testing.T) {
	values := map[string]string{TicketDiscoveryKey: " ABC-12 ", "jira.epic.M0": "ABC-40"}
	for milestone, want := range map[string]string{"": "ABC-12", "M0": "ABC-40", "M1": ""} {
		if got := TicketKey(values, milestone); got != want {
			t.Errorf("TicketKey(%q) = %q, want %q", milestone, got, want)
		}
	}
	if got := TicketKey(nil, ""); got != "" {
		t.Errorf("no values: %q", got)
	}
}

func TestParseProcessValuesTicketKeys(t *testing.T) {
	got, err := ParseProcessValues([]string{"jira.ticket.discovery=ABC-12", "jira.epic.M0=ABC-40", "jira.epic.M12=ABC-41"})
	if err != nil || got["jira.epic.M12"] != "ABC-41" || len(got) != 3 {
		t.Fatalf("ticket keys = %v %v", got, err)
	}
	for _, arg := range []string{"jira.ticket.discovery=abc-12", "jira.epic.M0=ABC", "jira.epic.M0=ABC-1 now", "jira.epic.X=ABC-1", "jira.epic.M=ABC-1"} {
		if _, err := ParseProcessValues([]string{arg}); err == nil {
			t.Errorf("%q was taken", arg)
		}
	}
}

func TestGateAndProcessCommitsCarryTheDiscoveryKey(t *testing.T) {
	values := processValues(TeamSmall, nil)
	values["commit.format"] = "type(scope): ABC-<n> subject"
	values[TicketDiscoveryKey] = "ABC-12"
	s, _, dir := teamProject(t, TeamSmall, values)
	if _, err := decide(s, GateSpec, "approve"); err != nil {
		t.Fatal(err)
	}
	if got := run(t, dir, "log", "-1", "--format=%s"); got != "docs(project): ABC-12 approve spec v1" {
		t.Errorf("gate commit = %q", got)
	}
	if _, err := SetProcess(context.Background(), s, "demo-app", map[string]string{"dod": "tests pass"}); err != nil {
		t.Fatal(err)
	}
	if got := run(t, dir, "log", "-1", "--format=%s"); got != "docs(process): ABC-12 record dod" {
		t.Errorf("process commit = %q", got)
	}
}

func TestProcessSetCommitCarriesTheKeyItRecords(t *testing.T) {
	s, _, dir := teamProject(t, TeamSolo, map[string]string{"commit.format": "ABC-<n> type(scope): subject"})
	if _, err := SetProcess(context.Background(), s, "demo-app", map[string]string{TicketDiscoveryKey: "ABC-12"}); err != nil {
		t.Fatal(err)
	}
	if got := run(t, dir, "log", "-1", "--format=%s"); got != "ABC-12 docs(process): record jira.ticket.discovery" {
		t.Errorf("commit = %q", got)
	}
}

func TestNoKeyLeavesKitCommitsAsTheyWere(t *testing.T) {
	values := processValues(TeamSmall, []string{TicketDiscoveryKey})
	s, _, dir := teamProject(t, TeamSmall, values)
	if _, err := decide(s, GateSpec, "approve"); err != nil {
		t.Fatal(err)
	}
	if got := run(t, dir, "log", "-1", "--format=%s"); got != "docs(project): approve spec v1" {
		t.Errorf("commit = %q", got)
	}
}

func TestMilestoneDoneCarriesTheEpicKeyNotTheDiscoveryKey(t *testing.T) {
	s, p, tasks := closingProject(t, "")
	values := map[string]string{"commit.format": "ABC-<n> type(scope): subject", TicketDiscoveryKey: "ABC-12", "jira.epic.M0": "ABC-40"}
	data, err := RenderProcess(values)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, p.Path, ProcessPath, string(data))
	run(t, p.Path, "add", ProcessPath)
	run(t, p.Path, "commit", "-q", "-m", "docs(process): record")
	run(t, p.Path, "merge", "-q", "--no-ff", "--no-edit", "release/M0")
	if _, err := finish(s, p, tasks, ""); err != nil {
		t.Fatal(err)
	}
	if got := run(t, p.Path, "log", "-1", "--format=%s"); got != "ABC-40 docs(project): M0 done" {
		t.Errorf("done commit = %q", got)
	}
}

func TestPreambleCarriesTheTicketKey(t *testing.T) {
	values := map[string]string{"commit.format": "ABC-<n> type(scope): subject", TicketDiscoveryKey: "ABC-12", "jira.epic.M1": "ABC-41"}
	_, _, dir := teamProject(t, TeamSmall, values)
	rec := NewRecord("demo-app")
	for _, c := range []struct {
		stage string
		want  string // "" means no ticket rule
	}{
		{"spec", "carries the ticket ABC-12"},
		{"M1/plan", "carries the ticket ABC-41"},
		{"M1/close", "carries the ticket ABC-41"},
		{"M1/F1", ""},
		{"M1/integrate", ""},
		{"M0/scaffold", ""},
	} {
		got, err := Preamble("claude", rec, dir, c.stage, false)
		if err != nil {
			t.Fatal(err)
		}
		if has := strings.Contains(got, "carries the ticket"); has != (c.want != "") || (c.want != "" && !strings.Contains(got, c.want)) {
			t.Errorf("%s: preamble ticket rule = %v, want %q:\n%s", c.stage, has, c.want, got)
		}
	}
	if got, err := Preamble("claude", rec, t.TempDir(), "spec", false); err != nil || strings.Contains(got, "carries the ticket") {
		t.Errorf("no process standard: %v\n%s", err, got)
	}
}
