package project

import (
	"context"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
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

// BranchTicket returns the ticket key that branch carries where pattern,
// a branch.pattern such as GCD-<n>-<slug> or feat/ABC-<n>-<slug>, places
// one: "" when the pattern places no key or branch does not match it. A
// pattern key with a placeholder number, such as GCD-<n>, takes only its
// own project key; a sample such as ABC-123, or a <ticket> placeholder,
// takes any.
func BranchTicket(pattern, branch string) string {
	loc := ticketToken.FindStringIndex(pattern)
	if loc == nil {
		return ""
	}
	key := `[A-Z][A-Z0-9_]{1,9}-[0-9]+`
	if tok := pattern[loc[0]:loc[1]]; tok[0] != '<' && strings.Contains(tok, "<") {
		prefix, _, _ := strings.Cut(tok, "-")
		key = regexp.QuoteMeta(prefix) + `-[0-9]+`
	}
	re, err := regexp.Compile("^" + patternRegexp(pattern[:loc[0]]) + "(" + key + ")" + patternRegexp(pattern[loc[1]:]) + "$")
	if err != nil {
		return ""
	}
	if m := re.FindStringSubmatch(branch); m != nil && IsTicketKey(m[1]) {
		return m[1]
	}
	return ""
}

// patternRegexp is part of a branch pattern as a regular expression: each
// placeholder, such as <slug>, stands for one or more characters.
func patternRegexp(part string) string {
	var b strings.Builder
	for part != "" {
		i := strings.IndexByte(part, '<')
		j := strings.IndexByte(part, '>')
		if i < 0 || j < i {
			b.WriteString(regexp.QuoteMeta(part))
			break
		}
		b.WriteString(regexp.QuoteMeta(part[:i]) + ".+")
		part = part[j+1:]
	}
	return b.String()
}

// liveTicket is the ticket a kit commit on a live project, or one being
// adopted, carries: the one the main checkout's branch at root carries as
// the recorded branch.pattern places it, "" when its name does not match
// the pattern, no usable pattern is recorded, or HEAD is detached. Such a
// project's discovery ticket names no branch's work, so it is never used.
func liveTicket(ctx context.Context, root string, values map[string]string) string {
	branch, err := git(ctx, root, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return ""
	}
	return BranchTicket(BranchPattern(values), branch)
}

// noKeyWarned keeps keyedLiveTicket's warning to one per command, and
// noKeyOut is where it goes.
var (
	noKeyWarned atomic.Bool
	noKeyOut    io.Writer = os.Stderr
)

// keyedLiveTicket is liveTicket, and when it finds none while
// commit.format places a key that it does not call optional, it warns
// once on stderr that the commit carries no key and how to get one.
func keyedLiveTicket(ctx context.Context, root string, values map[string]string) string {
	key := liveTicket(ctx, root, values)
	format := strings.TrimSpace(values["commit.format"])
	if key != "" || !ticketToken.MatchString(format) || strings.Contains(strings.ToLower(format), "optional") || !noKeyWarned.CompareAndSwap(false, true) {
		return key
	}
	branch := "<a branch named as branch.pattern in " + ProcessPath + " says>"
	if pattern := BranchPattern(values); pattern != "" {
		branch = "<a branch named as " + pattern + ", with the ticket of this work>"
	}
	fmt.Fprintf(noKeyOut, "warning: commit.format places a ticket key, but the current branch carries none as branch.pattern names branches, so this commit carries no key; for one, commit from a branch that does: git -C %s switch -c %s\n",
		shellCommand([]string{root}), branch)
	return key
}

// liveMessage is msg with the ticket keyedLiveTicket finds, placed as the
// committed commit.format says.
func liveMessage(ctx context.Context, root, msg string) string {
	values, err := CommittedProcess(ctx, root)
	if err != nil {
		return msg
	}
	return WithTicket(values["commit.format"], keyedLiveTicket(ctx, root, values), msg)
}

// kitMessage is msg with the ticket a kit commit on rec carries, from
// values: keyedLiveTicket's on a live project or one being adopted, else the
// discovery ticket.
func kitMessage(ctx context.Context, root string, rec Record, values map[string]string, msg string) string {
	if rec.Live() || rec.Adoption != nil {
		return WithTicket(values["commit.format"], keyedLiveTicket(ctx, root, values), msg)
	}
	return messageWith(values, "", msg)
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
// print, else "". A value annotated after the pattern, such as
// GCD-<n>-<slug> (WORKFLOW.md 7.3); one branch per ticket, gives its
// first token when that holds a placeholder.
func BranchPattern(values map[string]string) string {
	v := strings.TrimSpace(values["branch.pattern"])
	if safeBranchPattern.MatchString(v) {
		return v
	}
	// Only the first token counts, so a sentence that holds a placeholder
	// further on is never read as a pattern.
	if f := strings.Fields(v); len(f) > 0 {
		p := strings.TrimRight(strings.Trim(f[0], "`'\",;:"), ".")
		if strings.Contains(p, "<") && safeBranchPattern.MatchString(p) {
			return p
		}
	}
	return ""
}

// branchPatternWarning says why a branch.pattern value is more than the
// pattern, "" when it is the pattern alone.
func branchPatternWarning(v string) string {
	v = strings.TrimSpace(v)
	if v == "" || safeBranchPattern.MatchString(v) {
		return ""
	}
	if p := BranchPattern(map[string]string{"branch.pattern": v}); p != "" {
		return fmt.Sprintf("branch.pattern holds more than a pattern; branches are named and ticket keys read with %s alone, so record the pattern alone and keep the explanation in the workflow docs", p)
	}
	return "branch.pattern holds no pattern a branch name can follow, such as feat/ABC-<n>-<slug>; branches are not named nor ticket keys read from it until it does"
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
