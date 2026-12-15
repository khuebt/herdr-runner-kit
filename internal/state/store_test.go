package state

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/khuebt/herdr-runner-kit/internal/task"
)

func openStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func newTask(t *testing.T, s *Store) *task.Task {
	t.Helper()
	tk := &task.Task{Kind: "code", Agent: "codex", Prompt: "fix it", Cwd: "/repo", Owner: "/repo", Gate: task.GateAuto, Status: task.Starting}
	if err := s.Create(tk); err != nil {
		t.Fatal(err)
	}
	return tk
}

func TestCreateAssignsSequentialIDs(t *testing.T) {
	s := openStore(t)
	for i := 1; i <= 3; i++ {
		if got := newTask(t, s).ID; got != task.FormatID(i) {
			t.Fatalf("id %d = %s", i, got)
		}
	}
	list, err := s.List()
	if err != nil || len(list) != 3 || list[2].ID != "t3" {
		t.Fatalf("List() = %v, %v", list, err)
	}
}

func TestConcurrentCreateNeverReusesAnID(t *testing.T) {
	s := openStore(t)
	var wg sync.WaitGroup
	ids := make(chan string, 40)
	for range 40 {
		wg.Go(func() {
			tk := &task.Task{Kind: "code", Agent: "codex", Status: task.Starting}
			if err := s.Create(tk); err != nil {
				t.Error(err)
				return
			}
			ids <- tk.ID
		})
	}
	wg.Wait()
	close(ids)
	seen := map[string]bool{}
	for id := range ids {
		if seen[id] {
			t.Fatalf("id %s issued twice", id)
		}
		seen[id] = true
	}
	if len(seen) != 40 {
		t.Fatalf("got %d ids", len(seen))
	}
}

func TestTerminalStatusIsSticky(t *testing.T) {
	s := openStore(t)
	tk := newTask(t, s)
	// The runner reports done before the slow launcher marks it running.
	done, changed, err := s.SetStatus(tk.ID, task.Done)
	if err != nil || !changed || done.FinishedAt.IsZero() {
		t.Fatalf("set done: changed=%v finished=%v err=%v", changed, done.FinishedAt, err)
	}
	got, changed, err := s.SetStatus(tk.ID, task.Running, task.Starting)
	if err != nil || changed || got.Status != task.Done {
		t.Fatalf("running after done: status=%s changed=%v err=%v", got.Status, changed, err)
	}
	got, changed, err = s.SetStatus(tk.ID, task.Failed)
	if err != nil || changed || got.Status != task.Done {
		t.Fatalf("failed after done: status=%s changed=%v err=%v", got.Status, changed, err)
	}
}

func TestSetStatusCompareAndSet(t *testing.T) {
	s := openStore(t)
	tk := newTask(t, s)
	if _, changed, _ := s.SetStatus(tk.ID, task.Running, task.Queued); changed {
		t.Fatal("changed from starting although only queued was allowed")
	}
	got, changed, err := s.SetStatus(tk.ID, task.Running, task.Queued, task.Starting)
	if err != nil || !changed || got.Status != task.Running {
		t.Fatalf("status=%s changed=%v err=%v", got.Status, changed, err)
	}
	if _, _, err := s.SetStatus(tk.ID, "finished"); err == nil {
		t.Fatal("accepted an unknown status")
	}
}

func TestConcurrentStatusRaceEndsTerminal(t *testing.T) {
	s := openStore(t)
	tk := newTask(t, s)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			to := task.Running
			if i == 7 {
				to = task.Done
			}
			if _, _, err := s.SetStatus(tk.ID, to); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	got, err := s.Get(tk.ID)
	if err != nil || got.Status != task.Done {
		t.Fatalf("status = %v, %v; want done", got.Status, err)
	}
}

func TestUpdateUnknownTask(t *testing.T) {
	s := openStore(t)
	if _, err := s.Update("t9", func(*task.Task) error { return nil }); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	if _, err := s.Get("t9"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestUpdateErrorWritesNothing(t *testing.T) {
	s := openStore(t)
	tk := newTask(t, s)
	_, err := s.Update(tk.ID, func(t *task.Task) error {
		t.Prompt = "changed"
		return errors.New("abort")
	})
	if err == nil {
		t.Fatal("want error")
	}
	got, _ := s.Get(tk.ID)
	if got.Prompt != "fix it" {
		t.Fatalf("prompt = %q, update was written", got.Prompt)
	}
}

func TestPermissions(t *testing.T) {
	s := openStore(t)
	tk := newTask(t, s)
	if err := s.Append(Event{Task: tk.ID, Type: "spawned"}); err != nil {
		t.Fatal(err)
	}
	check := func(path string, want os.FileMode) {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s mode = %o, want %o", path, got, want)
		}
	}
	check(s.Dir(), 0o700)
	check(s.TaskDir(tk.ID), 0o700)
	check(filepath.Join(s.TaskDir(tk.ID), "task.json"), 0o600)
	check(filepath.Join(s.Dir(), "seq"), 0o600)
	check(s.EventsPath(), 0o600)
}

func TestNewerTaskSchemaIsRefused(t *testing.T) {
	s := openStore(t)
	tk := newTask(t, s)
	path := filepath.Join(s.TaskDir(tk.ID), "task.json")
	data, _ := os.ReadFile(path)
	var raw map[string]any
	_ = json.Unmarshal(data, &raw)
	raw["schemaVersion"] = currentSchema + 1
	data, _ = json.Marshal(raw)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := s.Get(tk.ID)
	if err == nil || !strings.Contains(err.Error(), "upgrade herdr-runner-kit") {
		t.Fatalf("err = %v", err)
	}
}

func TestNewerStateSchemaIsRefused(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if _, err := Open(dir); err != nil {
		t.Fatal(err)
	}
	meta := fmt.Sprintf(`{"schemaVersion": %d}`, currentSchema+1)
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(meta), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Open(dir)
	if err == nil || !strings.Contains(err.Error(), "upgrade herdr-runner-kit") {
		t.Fatalf("Open err = %v", err)
	}
}

func TestMigrationsRunInOrder(t *testing.T) {
	dir := t.TempDir()
	if err := writeMeta(filepath.Join(dir, "state.json"), 1); err != nil {
		t.Fatal(err)
	}
	var ran []int
	list := []migration{
		{from: 1, run: func(string) error { ran = append(ran, 1); return nil }},
		{from: 2, run: func(string) error { ran = append(ran, 2); return nil }},
	}
	if err := runMigrations(dir, list, 3); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(ran) != "[1 2]" {
		t.Fatalf("ran %v", ran)
	}
	// Already current: nothing runs again.
	ran = nil
	if err := runMigrations(dir, list, 3); err != nil || ran != nil {
		t.Fatalf("second run: ran=%v err=%v", ran, err)
	}
}

func TestMigrationFailureKeepsVersion(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := writeMeta(path, 1); err != nil {
		t.Fatal(err)
	}
	list := []migration{{from: 1, run: func(string) error { return errors.New("disk full") }}}
	if err := runMigrations(dir, list, 2); err == nil {
		t.Fatal("want error")
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), `"schemaVersion":1`) {
		t.Fatalf("state.json = %s", data)
	}
}

func TestMissingMigrationIsAnError(t *testing.T) {
	dir := t.TempDir()
	if err := writeMeta(filepath.Join(dir, "state.json"), 1); err != nil {
		t.Fatal(err)
	}
	if err := runMigrations(dir, nil, 2); err == nil {
		t.Fatal("want error for a missing migration step")
	}
}

func TestTransitionMutatesOnlyOnChange(t *testing.T) {
	s := openStore(t)
	tk := newTask(t, s)
	setErr := func(t *task.Task) { t.Error = "boom" }
	got, changed, err := s.Transition(tk.ID, task.Failed, nil, setErr)
	if err != nil || !changed || got.Error != "boom" {
		t.Fatalf("got %+v changed=%v err=%v", got, changed, err)
	}
	got, changed, _ = s.Transition(tk.ID, task.Stopped, nil, func(t *task.Task) { t.Error = "other" })
	if changed || got.Error != "boom" {
		t.Fatalf("terminal task was mutated: %+v", got)
	}
}

func TestMigrationBacksUpAndWaitsForLiveRunners(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "state")
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	tk := &task.Task{Kind: "fix", Agent: "claude", Prompt: "x", Title: "x", Owner: "/repo", Gate: task.GateAuto, Status: task.Running}
	if err := s.Create(tk); err != nil {
		t.Fatal(err)
	}
	ran := 0
	list := []migration{{from: 1, run: func(string) error { ran++; return nil }}}
	if err := runMigrations(dir, list, 2); err == nil || !strings.Contains(err.Error(), tk.ID) || ran != 0 {
		t.Fatalf("live runner: ran %d, %v", ran, err)
	}
	if _, err := os.Stat(dir + ".bak-1"); !os.IsNotExist(err) {
		t.Fatalf("backup made before refusing: %v", err)
	}

	if _, _, err := s.SetStatus(tk.ID, task.Done); err != nil {
		t.Fatal(err)
	}
	if err := runMigrations(dir, list, 2); err != nil || ran != 1 {
		t.Fatalf("finished runner: ran %d, %v", ran, err)
	}
	saved, err := os.ReadFile(filepath.Join(dir+".bak-1", "tasks", tk.ID, "task.json"))
	if err != nil || !strings.Contains(string(saved), `"status": "done"`) {
		t.Fatalf("backup task: %s %v", saved, err)
	}
	if meta, _ := os.ReadFile(filepath.Join(dir+".bak-1", "state.json")); !strings.Contains(string(meta), `"schemaVersion":1`) {
		t.Fatalf("backup state.json = %s", meta)
	}
	if locks, _ := filepath.Glob(filepath.Join(dir+".bak-1", "*.lock")); len(locks) != 0 {
		t.Errorf("locks copied: %v", locks)
	}
}

func TestMigrationBackupWithTrailingSlashAndAnOlderBackup(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	s, err := Open(dir + "/")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir+".bak-1", 0o700); err != nil { // an older backup
		t.Fatal(err)
	}
	list := []migration{{from: 1, run: func(string) error { return nil }}}
	if err := runMigrations(s.Dir(), list, 2); err != nil {
		t.Fatal(err)
	}
	fresh, _ := filepath.Glob(dir + ".bak-1-*")
	if len(fresh) != 1 {
		t.Fatalf("backups beside the older one: %v", fresh)
	}
	if _, err := os.Stat(filepath.Join(fresh[0], "state.json")); err != nil {
		t.Fatal(err)
	}
	if partial, _ := filepath.Glob(dir + "*.partial"); len(partial) != 0 {
		t.Fatalf("partial left: %v", partial)
	}
	if inside, _ := filepath.Glob(filepath.Join(dir, "*.bak-*")); len(inside) != 0 {
		t.Fatalf("backup inside the state folder: %v", inside)
	}
}

func TestLockCursorNamesHolder(t *testing.T) {
	s := openStore(t)
	unlock, err := s.LockCursor("c", "hook")
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.LockCursor("c", "wait")
	var held *HeldError
	if !errors.Is(err, ErrAlreadyWaiting) || !errors.As(err, &held) || held.Holder != "hook" || held.PID != os.Getpid() {
		t.Fatalf("second lock: %v", err)
	}
	if want := fmt.Sprintf("already waiting: held by hook (pid %d)", os.Getpid()); err.Error() != want {
		t.Fatalf("text %q, want %q", err, want)
	}
	unlock()
	unlock, err = s.LockCursor("c", "wait")
	if err != nil {
		t.Fatal(err)
	}
	unlock()
}

func TestMainSessionsKeepTheNewest(t *testing.T) {
	s := openStore(t)
	if err := s.RecordMainSession(""); err != nil || s.IsMainSession("") {
		t.Fatalf("empty id: %v", err)
	}
	for i := range 9 {
		if err := s.RecordMainSession(fmt.Sprintf("id%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if s.IsMainSession("id0") || !s.IsMainSession("id1") || !s.IsMainSession("id8") {
		t.Fatal("must keep the last 8 ids")
	}
	// Recording a kept id again moves it to the end instead of adding it.
	if err := s.RecordMainSession("id1"); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordMainSession("id9"); err != nil {
		t.Fatal(err)
	}
	if !s.IsMainSession("id1") || s.IsMainSession("id2") {
		t.Fatal("a re-recorded id must count as newest")
	}
	if !MainSessionListed(s.Dir(), "id1") || MainSessionListed(t.TempDir(), "id1") {
		t.Fatal("MainSessionListed must read the state folder's list")
	}
}

func TestMainSessionsKeepEachFolderNewest(t *testing.T) {
	s := openStore(t)
	rec := func(folder, id string) {
		t.Helper()
		if err := s.RecordMainTranscript(id, "/h/.claude/projects/"+folder+"/"+id+".jsonl", ""); err != nil {
			t.Fatal(err)
		}
	}
	rec("first", "first-main")
	for i := range 12 {
		rec(fmt.Sprintf("folder%d", i), fmt.Sprintf("main%d", i))
	}
	if !s.IsMainSession("first-main") {
		t.Fatal("a folder's main session must outlive the main sessions of other folders")
	}
	for i := range 12 {
		if !s.IsMainSession(fmt.Sprintf("main%d", i)) {
			t.Fatalf("main%d was pushed out", i)
		}
	}
	// A folder with many mains keeps its newest few.
	for i := range 6 {
		rec("many", fmt.Sprintf("many%d", i))
	}
	if s.IsMainSession("many0") || s.IsMainSession("many1") || !s.IsMainSession("many2") || !s.IsMainSession("many5") {
		t.Fatalf("a folder must keep its newest %d: %+v", mainSessionsPerFolder, s.MainSessions())
	}
	if !s.IsMainSession("first-main") || !s.IsMainSession("main0") {
		t.Fatal("pruning one folder must not touch the others")
	}
}

func TestMainSessionsKeepEachLabelledMainOfAFolder(t *testing.T) {
	s := openStore(t)
	// The launch record of a labelled main, before its hook adds the
	// transcript, then other mains of the same folder and their /clear.
	if err := s.RecordMainTranscript("review", "", "review@/repo"); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordMainTranscript("review", "/h/.claude/projects/repo/review.jsonl", ""); err != nil {
		t.Fatal(err)
	}
	for i := range 10 {
		id := fmt.Sprintf("plain%d", i)
		if err := s.RecordMainTranscript(id, "/h/.claude/projects/repo/"+id+".jsonl", "/repo"); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 10 {
		if err := s.RecordMainTranscript(fmt.Sprintf("launch%d", i), "", "/repo"); err != nil {
			t.Fatal(err)
		}
	}
	if s.MainSessionOwner("review") != "review@/repo" {
		t.Fatalf("the labelled main was pushed out by its folder's other mains: %+v", s.MainSessions())
	}
	if s.IsMainSession("plain5") || !s.IsMainSession("plain6") || s.IsMainSession("launch1") || !s.IsMainSession("launch2") {
		t.Fatalf("each owner keeps its newest few: %+v", s.MainSessions())
	}
}

func TestMainSessionsReadLegacyLinesAndIgnoreUnlisted(t *testing.T) {
	s := openStore(t)
	if err := os.WriteFile(filepath.Join(s.Dir(), "main-sessions"), []byte("old\nmid\t/p/a/mid.jsonl\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordMainTranscript("new", "/p/a/new.jsonl", "/a"); err != nil {
		t.Fatal(err)
	}
	if !s.IsMainSession("old") || !s.IsMainSession("mid") || !s.IsMainSession("new") || s.IsMainSession("other") {
		t.Fatalf("sessions = %+v", s.MainSessions())
	}
}

func TestMainSessionKeepsItsOwner(t *testing.T) {
	s := openStore(t)
	if err := s.RecordMainTranscript("m", "", "/repo"); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordMainSession("other"); err != nil {
		t.Fatal(err)
	}
	// A record without an owner keeps the one recorded before.
	if err := s.RecordMainTranscript("m", "/t.jsonl", ""); err != nil {
		t.Fatal(err)
	}
	if got := s.MainSessionOwner("m"); got != "/repo" {
		t.Fatalf("owner = %q, want /repo", got)
	}
	if got := s.MainSessions(); got[len(got)-1] != (MainSession{ID: "m", Transcript: "/t.jsonl", Owner: "/repo"}) {
		t.Fatalf("sessions = %+v", got)
	}
	if s.MainSessionOwner("other") != "" || s.MainSessionOwner("") != "" {
		t.Fatal("a session without an owner, or no id, has none")
	}
}

func TestMainSessionsLegacyGlobalRetention(t *testing.T) {
	s := openStore(t)
	for i := range 70 {
		id := fmt.Sprintf("id%d", i)
		if err := s.RecordMainTranscript(id, fmt.Sprintf("/folder%d/session.jsonl", i), "/owner"); err != nil {
			t.Fatal(err)
		}
	}
	rows := s.MainSessions()
	if len(rows) != 64 || rows[0].ID != "id6" || rows[63].ID != "id69" {
		t.Fatalf("legacy retention: %+v", rows)
	}
	if err := s.RecordMainSession("id6"); err != nil {
		t.Fatal(err)
	}
	rows = s.MainSessions()
	if rows[63].Transcript != "/folder6/session.jsonl" || rows[63].Owner != "/owner" {
		t.Fatalf("empty update lost legacy fields: %+v", rows[63])
	}
}

func TestParkedMainLinkLivesBesideMainSessions(t *testing.T) {
	s := openStore(t)
	// A tab in an owner reads back whole, as before.
	odd := "/home/u/odd\tdir"
	if err := s.RecordParkedMain("job", "/p/a/job.jsonl", odd, "orig"); err != nil {
		t.Fatal(err)
	}
	// The per-turn record of the session keeps the link.
	if err := s.RecordMainTranscript("job", "/p/a/job.jsonl", odd); err != nil {
		t.Fatal(err)
	}
	if s.MainSessionParkedFrom("job") != "orig" || s.MainSessionOwner("job") != odd || s.MainSessionParkedFrom("other") != "" {
		t.Errorf("sessions = %+v, link %q", s.MainSessions(), s.MainSessionParkedFrom("job"))
	}
	// main-sessions holds the plain three fields, as 0.26.0 wrote and reads them.
	data, err := os.ReadFile(filepath.Join(s.Dir(), "main-sessions"))
	if err != nil || string(data) != "job\t/p/a/job.jsonl\t"+odd+"\n" {
		t.Errorf("main-sessions = %q, %v", data, err)
	}
	if err := s.RecordParkedMain("bare", "", "/repo", "orig2"); err != nil {
		t.Fatal(err)
	}
	if s.MainSessionParkedFrom("bare") != "orig2" || s.MainSessionParkedFrom("job") != "orig" {
		t.Errorf("links lost: %q %q", s.MainSessionParkedFrom("bare"), s.MainSessionParkedFrom("job"))
	}
}

func TestParkedMainLinksGoWithTheirSession(t *testing.T) {
	s := openStore(t)
	if err := s.RecordParkedMain("gone", "", "/repo", "orig"); err != nil {
		t.Fatal(err)
	}
	// main-sessions pruned the job: the link is inert, and dropped by the next write.
	if err := os.WriteFile(filepath.Join(s.Dir(), "main-sessions"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if s.MainSessionParkedFrom("gone") != "" {
		t.Error("a link outlived its session")
	}
	if err := s.RecordParkedMain("new", "", "/repo", "orig"); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(s.Dir(), "main-parked"))
	if string(data) != "new\torig\n" {
		t.Errorf("main-parked = %q", data)
	}
}

func TestLateInitCursorKeepsADeliveredCursor(t *testing.T) {
	s := openStore(t)
	if err := s.Append(Event{Type: "done", Task: "t1"}); err != nil {
		t.Fatal(err)
	}
	// A delivery moves the cursor while the initialiser is between its look
	// and its write.
	initCursorRace = func() {
		if err := s.SaveCursor("c", 220); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { initCursorRace = func() {} })
	if err := s.InitCursor("c"); err != nil {
		t.Fatal(err)
	}
	if off, ok, err := s.Cursor("c"); err != nil || !ok || off != 220 {
		t.Fatalf("cursor = %d, %v, %v; want the delivered 220", off, ok, err)
	}
}

func TestAnUnreadableRegistryIsNeverOverwritten(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads any file")
	}
	s := openStore(t)
	if err := s.RecordMainTranscript("first", "", "/repo"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.Dir(), mainSessionsFile)
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordMainTranscript("second", "", "review@/repo"); err == nil {
		t.Fatal("recorded over a registry it could not read")
	}
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if s.MainSessionOwner("first") != "/repo" {
		t.Fatalf("the earlier row was lost: %+v", s.MainSessions())
	}
}
