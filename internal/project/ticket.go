package project

import (
	"context"
	"regexp"
	"strings"
)

// Process values that hold the ticket a kit commit carries. Discovery
// work, which is the gates, process set, graduate, handbook apply and the
// stage runners, uses TicketDiscoveryKey; a milestone's plan and close
// runners and its done use the epic recorded as jira.epic.<milestone>, such
// as jira.epic.M0. A feature runner keeps the story key of its own ticket.
const (
	TicketDiscoveryKey = "jira.ticket.discovery"
	ticketEpicPrefix   = "jira.epic."
)

var (
	// epicKey matches the process key of a milestone's epic.
	epicKey = regexp.MustCompile(`^jira\.epic\.M\d+$`)
	// ticketValue is a ticket key: the project key, a dash and a number.
	ticketValue = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,9}-[0-9]+$`)
	// ticketToken finds where commit.format places the ticket key: a
	// sample such as ABC-<n> or ABC-123, or a <ticket>, <key> or <jira>
	// placeholder.
	ticketToken = regexp.MustCompile(`[A-Z][A-Z0-9_]*-(?:<[^>]*>|[0-9]+)|<(?:ticket|key|jira)[^>]*>`)
	// ticketWrap is the closing character of a bracket the format puts
	// around the key.
	ticketWrap = map[byte]byte{'[': ']', '(': ')', '{': '}'}
	// conventionalHead splits a Conventional Commits subject into its type,
	// scope, breaking mark and the rest after the colon.
	conventionalHead = regexp.MustCompile(`(?s)^([A-Za-z]+)(?:\(([^)]*)\))?(!?): (.*)$`)
	// safeFormat is what a commit.format may hold to be put into a
	// runner's rules: one short line of plain characters.
	safeFormat = regexp.MustCompile(`^[A-Za-z0-9 <>()\[\]{}:,.;/#@!+'"_-]{1,200}$`)
	// safeBranchPattern is what a branch.pattern may hold to be printed:
	// one short word of the characters a branch name and its placeholders
	// use, so no sentence, quote or control character.
	safeBranchPattern = regexp.MustCompile(`^[A-Za-z0-9<>/._+-]{1,120}$`)
)

// TicketKey returns the ticket key recorded for milestone, or for the
// discovery work when milestone is "". It is "" when none is recorded or
// the recorded value is not a ticket key, so a hand-edited process
// standard never puts free text into a commit or a runner's rules. A
// milestone without an epic never borrows the discovery ticket.
func TicketKey(values map[string]string, milestone string) string {
	v := values[TicketDiscoveryKey]
	if milestone != "" {
		v = values[ticketEpicPrefix+milestone]
	}
	if v = strings.TrimSpace(v); ticketValue.MatchString(v) {
		return v
	}
	return ""
}

// IsTicketKey reports whether s is a ticket key, such as ABC-123.
func IsTicketKey(s string) bool { return ticketValue.MatchString(s) }

// SuggestBranch fills the branch.pattern of a process standard, such as
// feat/ABC-<n>-<slug>, with ticket where the pattern places its ticket key
// and with slug for <slug>. A part it has nothing for stays as the
// pattern has it, for the user to fill; needsTicket reports a ticket key
// left so, since a sample key such as ABC-123 reads like a real one.
func SuggestBranch(pattern, ticket, slug string) (branch string, needsTicket bool) {
	if loc := ticketToken.FindStringIndex(pattern); loc != nil {
		if ticket == "" {
			needsTicket = true
		} else {
			pattern = pattern[:loc[0]] + ticket + pattern[loc[1]:]
		}
	}
	if slug != "" {
		pattern = strings.ReplaceAll(pattern, "<slug>", slug)
	}
	return pattern, needsTicket
}

// BranchPattern returns the recorded branch.pattern when it is safe to
// print, else "".
func BranchPattern(values map[string]string) string {
	if p := strings.TrimSpace(values["branch.pattern"]); safeBranchPattern.MatchString(p) {
		return p
	}
	return ""
}

// CommitFormat returns the recorded commit.format when it is safe to put
// into a runner's rules, else "".
func CommitFormat(values map[string]string) string {
	if f := strings.TrimSpace(values["commit.format"]); safeFormat.MatchString(f) {
		return f
	}
	return ""
}

// hasKey reports whether msg holds key as a token, not as the start of a
// longer ticket such as ABC-123 for ABC-1.
func hasKey(msg, key string) bool {
	for from := 0; from < len(msg); {
		j := strings.Index(msg[from:], key)
		if j < 0 {
			return false
		}
		at := from + j
		next := at + len(key)
		before := at == 0 || !isWordByte(msg[at-1])
		after := next == len(msg) || msg[next] < '0' || msg[next] > '9'
		if before && after {
			return true
		}
		from = at + 1
	}
	return false
}

func isWordByte(b byte) bool {
	return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// WithTicket puts key into the commit message msg where format, the
// project's commit.format, places it: before the type, after the colon
// that ends the type and scope, after the subject, or inside the type's
// parentheses, where it joins the scope (docs(ABC-12): or
// docs(project,ABC-12):). A key goes in the brackets and with the colon the
// format puts around it. With no key, msg is returned as it is. A format
// that records no place for a key, or one the key cannot be put into, such
// as a bracket between the scope and the colon, leaves msg as it is too,
// since the team's commit rule does not want one or the kit cannot follow
// it; no format at all puts the key first.
func WithTicket(format, key, msg string) string {
	format = strings.TrimSpace(format)
	switch {
	case key == "" || hasKey(msg, key):
		return msg
	case format == "":
		return key + " " + msg
	}
	loc := ticketToken.FindStringIndex(format)
	if loc == nil {
		return msg
	}
	start, end := loc[0], loc[1]
	tag, sep := keyTag(format, key, start, end)
	colon, typ := strings.Index(format, ":"), strings.Index(format, "type")
	switch subject := strings.Index(format, "subject"); {
	case subject >= 0 && start > subject:
		return msg + " " + tag
	case colon >= 0 && start > colon:
		if head, tail, ok := strings.Cut(msg, ": "); ok {
			return head + ": " + tag + sep + " " + tail
		}
		return msg
	case typ >= 0 && start > typ:
		return keyInScope(format, key, msg, start, end)
	}
	return tag + sep + " " + msg
}

// keyTag returns the key as the format writes it, inside its brackets, and
// the colon that follows when the format puts one there.
func keyTag(format, key string, start, end int) (tag, sep string) {
	tag, rest := key, format[end:]
	if start > 0 && end < len(format) {
		if closer, ok := ticketWrap[format[start-1]]; ok && format[end] == closer {
			tag, rest = string(format[start-1])+key+string(closer), format[end+1:]
		}
	}
	if strings.HasPrefix(rest, ":") {
		sep = ":"
	}
	return tag, sep
}

// keyInScope merges key into the scope of msg when the format holds it in
// the parentheses of the type, such as type(ABC-<n>) or type(scope,ABC-<n>):
// the part with the key becomes the key and the part named scope the
// message's scope. Any other place before the colon leaves msg as it is.
func keyInScope(format, key, msg string, start, end int) string {
	open := strings.LastIndex(format[:start], "(")
	if open < 0 || !strings.HasSuffix(format[:open], "type") || strings.Contains(format[open:start], ")") {
		return msg
	}
	closeAt := strings.Index(format[end:], ")")
	if closeAt < 0 {
		return msg
	}
	m := conventionalHead.FindStringSubmatch(msg)
	if m == nil {
		return msg
	}
	var scope []string
	for part := range strings.SplitSeq(format[open+1:end+closeAt], ",") {
		switch part = strings.TrimSpace(part); {
		case ticketToken.MatchString(part):
			scope = append(scope, key)
		case part == "scope" && m[2] != "":
			scope = append(scope, m[2])
		}
	}
	return m[1] + "(" + strings.Join(scope, ",") + ")" + m[3] + ": " + m[4]
}

// messageWith is msg with the ticket key values record for milestone,
// placed as their commit.format says.
func messageWith(values map[string]string, milestone, msg string) string {
	return WithTicket(values["commit.format"], TicketKey(values, milestone), msg)
}

// ticketMessage is msg with the ticket key the process standard committed
// in root records for milestone ("" for discovery work), placed as its
// commit.format says. A standard that cannot be read leaves msg as it is,
// so a broken file never stops a commit.
func ticketMessage(ctx context.Context, root, milestone, msg string) string {
	values, err := CommittedProcess(ctx, root)
	if err != nil {
		return msg
	}
	return messageWith(values, milestone, msg)
}
