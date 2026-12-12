package project

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/khuebt/herdr-runner-kit/internal/state"
)

func openStore(t *testing.T) *state.Store {
	t.Helper()
	s, err := state.Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// fullRecord sets every field, so a round trip covers the whole schema.
func fullRecord() Record {
	at := time.Date(2026, 10, 14, 9, 30, 0, 0, time.UTC)
	rec := NewRecord("demo-app")
	rec.Type, rec.Track, rec.ReferenceRepo = "ui", "lite", "../reference-app"
	rec.Share = Share{Stitch: true}
	rec.Gates.Spec = Gate{Status: "approved", Version: "v2", By: "Lan", At: at, Note: "ok", Content: "3b18e512dba79e4c8300dd08aeb37f8e728b8dad"}
	rec.Gates.Pack = Gate{At: at, Waived: true}
	rec.Reapproval = Reapproval{Needed: true, Reason: "scope grew"}
	rec.Milestones = []Milestone{{
		ID: "M1", Title: "Reading lists", Status: MilestoneInProgress, Planned: at, Started: at, Branch: "release/M1",
		Features: []Feature{{ID: "F1", Title: "Add a list"}, {ID: "F2", Title: "Share a list", DependsOn: []string{"F1"}}},
	}}
	rec.Changes = []Change{{
		ID: "CR-1", Title: "Export to CSV", Class: "scope", Status: "open", Blocking: true, Milestone: "M1", At: at,
		Path: "handbook/product/changes/CR-1-export-to-csv.md", Task: "t7",
	}}
	rec.Backlog = []BacklogItem{{ID: "B1", Text: "Dark mode", At: at, Status: "moved", To: "M2"}}
	rec.Dependencies = []Dependency{{
		ID: "D1", Name: "Mail API key", Owner: "ops", Status: "waiting", Milestone: "M1",
		Workaround: "log mails", SecretLocation: "team vault",
	}}
	rec.Decisions = []Decision{{At: at, Text: "project created"}}
	rec.Graduated = &Graduated{At: at, Tag: "v0.3.0", Export: "/tmp/export"}
	return rec
}

func TestRecordSnapshotRoundTrip(t *testing.T) {
	rec := fullRecord()
	rec.Pending = 4 // kit state only, never in the snapshot
	data, err := Render(rec, SnapshotPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "pending") {
		t.Errorf("snapshot leaks the pending count:\n%s", data)
	}
	// Task ids are local to this machine and never committed.
	if strings.Contains(string(data), "t7") {
		t.Errorf("snapshot holds the local task id:\n%s", data)
	}
	got, err := ParseSnapshot(data)
	if err != nil {
		t.Fatal(err)
	}
	rec.Pending, rec.Changes[0].Task = 0, ""
	if !reflect.DeepEqual(got, rec) {
		t.Fatalf("round trip:\n got %+v\nwant %+v", got, rec)
	}
}

// liveRecord is fullRecord adopted as a live project.
func liveRecord() Record {
	rec := fullRecord()
	rec.Mode = ModeLive
	at := time.Date(2026, 12, 11, 4, 48, 0, 0, time.UTC)
	rec.Adoption = &Adoption{
		Commit: "c920f4b0d2a0b0f6f2f4c7e1a9d3b5c7e9f1a2b3", At: at, Imported: at.Add(-time.Hour),
		Gaps: []Gap{
			{
				ID: "A1", Area: "release.process", Documented: "release/M<n> branches", Actual: "PRs into master, deployed by deploy-live.sh",
				Evidence: "handbook/foundation/process.md:12; git tag -l is empty", Options: []string{GapKeep, GapMove}, Recommended: GapKeep,
				Proposed: "PR into master; each deploy is a release", Choice: GapKeep, Value: "PR into master; each deploy is a release",
				Human: true, At: at.Add(-time.Minute),
			},
			{
				ID: "A8", Area: "files.pr-template", Documented: "nothing", Actual: "no PR template",
				Evidence: "facts: docs", Options: []string{GapMove, GapSkip}, Recommended: GapSkip, Choice: GapSkip, At: at.Add(-time.Minute),
			},
		},
	}
	rec.Requests = []Request{{
		Key: "GCD-25", Title: "Filter chats by agent", Class: "small", Route: RouteFix, Initiative: "inbox",
		Status: RequestInProgress, Source: "Jira GCD-25", Opened: time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC),
		Branch: "GCD-25-filter-chats", Tasks: []string{"t12", "t14"},
	}}
	rec.Initiatives = []Initiative{{
		Slug: "ai-agent", Epic: "GCD-19", Title: "AI agent", Opened: time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC),
		Gate:       Gate{Status: GateApproved, Version: "v1", By: "Sun", At: time.Date(2026, 12, 11, 11, 0, 0, 0, time.UTC), Content: "9f1c2d3e"},
		Reapproval: Reapproval{Needed: true, Reason: "scope changed by GCD-31"},
		Tasks:      []string{"t20"},
	}}
	return rec
}

func TestRecordLiveSnapshotRoundTrip(t *testing.T) {
	rec := liveRecord()
	rec.Type = "unknown" // as an adoption leaves it
	data, err := Render(rec, SnapshotPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"manifestVersion: 10\n", "mode: live\n", "adoption:\n", "commit: c920f4b0d2a0", "  gaps:\n", "choice: keep\n",
		"## Adoption gaps\n\n- A1 release.process: keep, PR into master; each deploy is a release\n- A8 files.pr-template: skip\n",
		"requests:\n  - key: GCD-25\n", "route: fix\n", "branch: GCD-25-filter-chats\n",
		"initiatives:\n  - slug: ai-agent\n    epic: GCD-19\n", "content: 9f1c2d3e\n",
		"- Initiative ai-agent (GCD-19): approved v1 by Sun on 2026-12-11; re-approval needed: scope changed by GCD-31\n",
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("snapshot lacks %q:\n%s", want, data)
		}
	}
	got, err := ParseSnapshot(data)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "t12") || strings.Contains(string(data), "t20") {
		t.Errorf("the snapshot holds local task ids:\n%s", data)
	}
	{
		for _, unused := range []string{"tagFormat", "type: unknown", "Type: unknown"} {
			if strings.Contains(string(data), unused) {
				t.Errorf("a live snapshot holds %q:\n%s", unused, data)
			}
		}
	}
	rec.Changes[0].Task, rec.Requests[0].Tasks, rec.Initiatives[0].Tasks = "", nil, nil
	rec = neutralRecord(rec) // the audit's own text stays in the kit's record
	if !reflect.DeepEqual(got, rec) || !got.Live() {
		t.Fatalf("round trip:\n got %+v\nwant %+v", got, rec)
	}
}

func TestRecordReadsVersion4To9(t *testing.T) {
	v4 := "---\nmanifestVersion: 4\nname: demo-app\ntype: cli\ntrack: standard\nteam: small\nhandbook: 1\ntagFormat: v0.{N}.0\nparallelWarning: 3\n---\n"
	rec, err := ParseSnapshot([]byte(v4))
	if err != nil || rec.Live() || rec.Adoption != nil || rec.Handbook != 1 || rec.Team != TeamSmall {
		t.Fatalf("version 4 snapshot: %+v %v", rec, err)
	}
	v5 := strings.Replace(v4, "manifestVersion: 4\n", "manifestVersion: 5\n", 1)
	v5 = strings.Replace(v5, "handbook: 1\n", "handbook: 1\nmode: live\nadoption:\n  commit: abc123\n  at: 2026-12-11T04:48:00Z\n", 1)
	if rec, err = ParseSnapshot([]byte(v5)); err != nil || !rec.Live() || rec.Adoption.Commit != "abc123" {
		t.Fatalf("version 5 snapshot: %+v %v", rec, err)
	}
	v6 := strings.Replace(v5, "manifestVersion: 5\n", "manifestVersion: 6\n", 1)
	if rec, err = ParseSnapshot([]byte(v6)); err != nil || !rec.Live() || len(rec.Requests) != 0 {
		t.Fatalf("version 6 snapshot: %+v %v", rec, err)
	}
	v7 := strings.Replace(v6, "manifestVersion: 6\n", "manifestVersion: 7\n", 1)
	v7 = strings.Replace(v7, "parallelWarning: 3\n", "parallelWarning: 3\nrequests:\n  - key: GCD-25\n    status: intake\n", 1)
	if rec, err = ParseSnapshot([]byte(v7)); err != nil || len(rec.Requests) != 1 || rec.Requests[0].Key != "GCD-25" || rec.Requests[0].Status != RequestIntake {
		t.Fatalf("version 7 snapshot: %+v %v", rec, err)
	}
	v8 := strings.Replace(v7, "manifestVersion: 7\n", "manifestVersion: 8\n", 1)
	v8 = strings.Replace(v8, "    status: intake\n", "    status: intake\ninitiatives:\n  - slug: ai-agent\n    epic: GCD-25\n    gate: {}\n    reapproval:\n      needed: false\n", 1)
	if rec, err = ParseSnapshot([]byte(v8)); err != nil || len(rec.Initiatives) != 1 || rec.Initiatives[0].Epic != "GCD-25" {
		t.Fatalf("version 8 snapshot: %+v %v", rec, err)
	}
	// A version 8 binary refuses a closed initiative as an unknown field,
	// so the closing day came with version 9.
	v9 := strings.Replace(v8, "manifestVersion: 8\n", "manifestVersion: 9\n", 1)
	v9 = strings.Replace(v9, "    gate: {}\n    reapproval:\n      needed: false\n",
		"    gate:\n      status: approved\n      version: v1\n    reapproval:\n      needed: false\n    closed: 2026-12-20T10:00:00Z\n", 1)
	if rec, err = ParseSnapshot([]byte(v9)); err != nil || len(rec.Initiatives) != 1 || rec.Initiatives[0].Closed.IsZero() {
		t.Fatalf("version 9 snapshot: %+v %v", rec, err)
	}
	// A newer manifest is refused before its fields are read.
	if _, err = ParseSnapshot([]byte(strings.Replace(v9, "manifestVersion: 9\n", "manifestVersion: 11\n", 1))); err == nil || !strings.Contains(err.Error(), "upgrade herdr-runner-kit") {
		t.Fatalf("version 11 snapshot: %v", err)
	}

	s := openStore(t)
	if err := Save(s, NewRecord("demo-app")); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(s.ProjectDir("demo-app"), "record.json")
	older := `{"manifestVersion": 4, "name": "demo-app", "type": "cli", "track": "standard", "team": "small", "handbook": 1, "tagFormat": "v0.{N}.0", "parallelWarning": 3}`
	if err := os.WriteFile(file, []byte(older), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := load(t, s); got.Live() || got.Handbook != 1 || got.ManifestVersion != 4 {
		t.Fatalf("version 4 record: %+v", got)
	}
	if _, err := Update(s, "demo-app", func(*Record) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if got := load(t, s); got.ManifestVersion != ManifestVersion || got.Live() || got.Team != TeamSmall {
		t.Fatalf("version 4 record after an update: %+v", got)
	}
	live := `{"manifestVersion": 5, "name": "demo-app", "type": "cli", "track": "standard", "tagFormat": "v0.{N}.0", "parallelWarning": 3,` +
		` "mode": "live", "adoption": {"commit": "abc123", "at": "2026-12-11T04:48:00Z"}}`
	if err := os.WriteFile(file, []byte(live), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := load(t, s); !got.Live() || got.Adoption.Commit != "abc123" {
		t.Fatalf("version 5 live record: %+v", got)
	}
	v7rec := strings.Replace(live, `"manifestVersion": 5`, `"manifestVersion": 7`, 1)
	v7rec = strings.TrimSuffix(v7rec, "}") + `, "requests": [{"key": "GCD-25", "status": "intake", "tasks": ["t3"]}]}`
	if err := os.WriteFile(file, []byte(v7rec), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := load(t, s); len(got.Requests) != 1 || got.Requests[0].LastTask() != "t3" {
		t.Fatalf("version 7 record: %+v", got)
	}
	if _, err := Update(s, "demo-app", func(*Record) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if got := load(t, s); got.ManifestVersion != ManifestVersion || got.Requests[0].Key != "GCD-25" || len(got.Initiatives) != 0 {
		t.Fatalf("version 7 record after an update: %+v", got)
	}
}

func TestRecordValidatesLiveMode(t *testing.T) {
	for _, c := range []struct {
		name   string
		mutate func(*Record)
		want   string
	}{
		{"unknown mode", func(r *Record) { r.Mode = "prod" }, `project mode "prod"`},
		{"live without adoption", func(r *Record) { r.Adoption = nil }, "commit and time of its adoption"},
		{"live without commit", func(r *Record) { r.Adoption.Commit = "" }, "commit and time of its adoption"},
		{"live without time", func(r *Record) { r.Adoption.At = time.Time{} }, "commit and time of its adoption"},
		{"adoption without the live mode", func(r *Record) { r.Mode = "" }, "records no adoption"},
	} {
		rec := liveRecord()
		c.mutate(&rec)
		if err := rec.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
		}
	}
}

func TestRecordStrictParse(t *testing.T) {
	valid := "---\nmanifestVersion: 1\nname: demo-app\ntype: cli\ntrack: standard\ntagFormat: v0.{N}.0\nparallelWarning: 3\n---\nbody\n"
	if rec, err := ParseSnapshot([]byte(valid)); err != nil || rec.Type != "cli" {
		t.Fatalf("valid snapshot: %+v %v", rec, err)
	}
	for _, c := range []struct{ name, doc, want string }{
		{"unknown field", strings.Replace(valid, "track: standard\n", "track: standard\nextra: 1\n", 1), "field extra not found"},
		{"newer manifest", strings.Replace(valid, "manifestVersion: 1\n", "manifestVersion: 11\nfuture: x\n", 1), "upgrade herdr-runner-kit"},
		{"no manifest", strings.Replace(valid, "manifestVersion: 1\n", "", 1), "no manifestVersion"},
		{"bad type", strings.Replace(valid, "type: cli", "type: game", 1), "project type"},
		{"bad name", strings.Replace(valid, "name: demo-app", "name: Demo", 1), "invalid project name"},
		{"no front matter", "# demo\n", "no front matter"},
		{"unclosed", "---\nmanifestVersion: 1\n", "not closed"},
	} {
		if _, err := ParseSnapshot([]byte(c.doc)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
		}
	}
}

func TestRecordLoadSaveUpdate(t *testing.T) {
	s := openStore(t)
	if _, err := Load(s, "demo-app"); !errors.Is(err, ErrNoRecord) {
		t.Fatalf("missing record: %v", err)
	}
	if err := Save(s, NewRecord("demo-app")); err != nil {
		t.Fatal(err)
	}
	rec, err := Update(s, "demo-app", func(r *Record) error {
		r.Decisions = append(r.Decisions, Decision{At: time.Now().UTC(), Text: "use SQLite"})
		return nil
	})
	if err != nil || rec.Pending != 1 {
		t.Fatalf("update: %+v %v", rec, err)
	}
	if _, err := Update(s, "demo-app", func(r *Record) error { r.Type = "game"; return nil }); err == nil {
		t.Fatal("an invalid record was saved")
	}
	if _, err := Update(s, "demo-app", func(*Record) error { return errors.New("no") }); err == nil {
		t.Fatal("fn error ignored")
	}
	got, err := Load(s, "demo-app")
	if err != nil || got.Pending != 1 || got.Type != "unknown" || len(got.Decisions) != 1 {
		t.Fatalf("load: %+v %v", got, err)
	}
	info, err := os.Stat(filepath.Join(s.ProjectDir("demo-app"), "record.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("record file: %v %v", info, err)
	}
	// A record of an older version is read and written back as the
	// current one, so an older binary refuses it with "upgrade".
	older := `{"manifestVersion": 1, "name": "demo-app", "type": "cli", "track": "standard", "tagFormat": "v0.{N}.0", "parallelWarning": 3}`
	if err := os.WriteFile(filepath.Join(s.ProjectDir("demo-app"), "record.json"), []byte(older), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Update(s, "demo-app", func(*Record) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if got := load(t, s); got.ManifestVersion != ManifestVersion || got.Type != "cli" {
		t.Fatalf("older record after an update: %+v", got)
	}
	newer := `{"manifestVersion": 11, "name": "demo-app"}`
	if err := os.WriteFile(filepath.Join(s.ProjectDir("demo-app"), "record.json"), []byte(newer), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(s, "demo-app"); err == nil || !strings.Contains(err.Error(), "upgrade herdr-runner-kit") {
		t.Fatalf("newer record: %v", err)
	}
}

func TestLoadShortensOldLongDecisions(t *testing.T) {
	s := openStore(t)
	rec := fullRecord()
	at := rec.Decisions[0].At
	rec.Decisions = append(rec.Decisions, Decision{At: at, Text: strings.Repeat("feedback ", 230)})
	if err := Save(s, NewRecord("demo-app")); err != nil {
		t.Fatal(err)
	}
	if err := write(s, rec); err != nil { // written before notes were bounded
		t.Fatal(err)
	}
	got, err := Load(s, "demo-app")
	if err != nil {
		t.Fatal(err)
	}
	long := []rune(got.Decisions[1].Text)
	if len(long) != maxNote || long[len(long)-1] != '…' || got.Decisions[0].Text != "project created" || got.Pending != 1 {
		t.Fatalf("loaded %d runes, pending %d", len(long), got.Pending)
	}
	if text := Status(&got, state.Project{Name: "demo-app", Path: "/work/demo-app"}, nil, time.Now()).Text(); !strings.Contains(text, "note: 1 old decision entries will be shortened at the next commit\n") {
		t.Errorf("status lacks the note:\n%s", text)
	}
	// The next save writes the short entry, and later loads count nothing.
	if _, err := Update(s, "demo-app", func(*Record) error { return nil }); err != nil {
		t.Fatal(err)
	}
	again, err := Load(s, "demo-app")
	if err != nil {
		t.Fatal(err)
	}
	if again.Decisions[1].Text != got.Decisions[1].Text || again.Pending != 2 || again.clipped != 0 {
		t.Errorf("after save: %q pending %d clipped %d", again.Decisions[1].Text, again.Pending, again.clipped)
	}
}
