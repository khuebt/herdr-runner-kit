package state

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// mainParkedFile records which main a background job was parked from, one
// line per job: the job's session id, a tab, the original's session id. It is
// a file of its own so the main-sessions format stays as older versions read
// it.
const mainParkedFile = "main-parked"

func (s *Store) mainParkedPath() string { return filepath.Join(s.dir, mainParkedFile) }

type parkedLink struct{ job, original string }

func readMainParked(path string) []parkedLink {
	data, _ := os.ReadFile(path)
	var out []parkedLink
	for line := range strings.SplitSeq(string(data), "\n") {
		job, original, _ := strings.Cut(line, "\t")
		if job, original = strings.TrimSpace(job), strings.TrimSpace(original); job != "" && original != "" {
			out = append(out, parkedLink{job, original})
		}
	}
	return out
}

// RecordParkedMain records id, a background job that a main was parked as or
// the new session a /clear in a main started, like RecordMainTranscript, and
// links it to the session id of that main, so the job stays a main when the
// original's own session file is gone, and the cleared session passes the
// launch checks that compare against the original's id. An empty
// transcript or owner keeps the one recorded before. Links of sessions that
// main-sessions no longer lists are dropped with each write.
func (s *Store) RecordParkedMain(id, transcript, owner, parkedFrom string) error {
	if id == "" || parkedFrom == "" {
		return nil
	}
	if err := s.RecordMainTranscript(id, transcript, owner); err != nil {
		return err
	}
	unlock, err := s.Lock(mainParkedFile)
	if err != nil {
		return err
	}
	defer unlock()
	old := readMainParked(s.mainParkedPath())
	var links []parkedLink
	for _, l := range old {
		if l.job != id && MainSessionListed(s.dir, l.job) {
			links = append(links, l)
		}
	}
	links = append(links, parkedLink{id, parkedFrom})
	if slices.Equal(old, links) {
		return nil
	}
	var b strings.Builder
	for _, l := range links {
		b.WriteString(l.job + "\t" + l.original + "\n")
	}
	return writeFileAtomic(s.mainParkedPath(), []byte(b.String()))
}

// MainSessionParkedFrom returns the session id of the main that the listed job
// id was parked from, or that a /clear in that main started id from, as
// RecordParkedMain recorded it, or "".
func (s *Store) MainSessionParkedFrom(id string) string {
	if !MainSessionListed(s.dir, id) {
		return ""
	}
	for _, l := range readMainParked(s.mainParkedPath()) {
		if l.job == id {
			return l.original
		}
	}
	return ""
}

// linkedMainSessions returns the newest session linked to each original in
// main-parked, among the newest mainSessionsMax links, so pruning keeps
// them listed while the file stays bounded.
func (s *Store) linkedMainSessions() map[string]bool {
	links := readMainParked(s.mainParkedPath())
	links = links[max(0, len(links)-mainSessionsMax):]
	pinned, seen := map[string]bool{}, map[string]bool{}
	for i := len(links) - 1; i >= 0; i-- {
		if l := links[i]; !seen[l.original] {
			seen[l.original], pinned[l.job] = true, true
		}
	}
	return pinned
}
