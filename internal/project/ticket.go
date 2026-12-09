package project

import (
	"context"
	"regexp"
	"strings"
)

// Process values that hold the ticket a kit commit carries. Discovery
// work, which is the gates, process set and the stage runners, uses
// TicketDiscoveryKey; a milestone's plan and close runners and its done
// use the epic recorded as jira.epic.<milestone>, such as jira.epic.M0.
// A feature runner keeps the story key of its own ticket.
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
)

// TicketKey returns the ticket key recorded for milestone, or for the
// discovery work when milestone is "". It is "" when none is recorded,
// and a milestone without an epic never borrows the discovery ticket.
func TicketKey(values map[string]string, milestone string) string {
	if milestone == "" {
		return strings.TrimSpace(values[TicketDiscoveryKey])
	}
	return strings.TrimSpace(values[ticketEpicPrefix+milestone])
}

// WithTicket puts key into the commit message msg where format, the
// project's commit.format, places it: before the type, after the colon
// that ends the type and scope, or after the subject, in the brackets the
// format uses and with the colon it adds. With no key, msg is returned
// as it is. A format that records no place for a key leaves msg as it is
// too, since the team's commit rule does not want one; no format at all
// puts the key first.
func WithTicket(format, key, msg string) string {
	format = strings.TrimSpace(format)
	switch {
	case key == "" || strings.Contains(msg, key):
		return msg
	case format == "":
		return key + " " + msg
	}
	loc := ticketToken.FindStringIndex(format)
	if loc == nil {
		return msg
	}
	start, end := loc[0], loc[1]
	tag, rest := key, format[end:]
	if start > 0 && end < len(format) {
		if closer, ok := ticketWrap[format[start-1]]; ok && format[end] == closer {
			tag, rest = string(format[start-1])+key+string(closer), format[end+1:]
		}
	}
	if subject := strings.Index(format, "subject"); subject >= 0 && start > subject {
		return msg + " " + tag
	}
	sep := ""
	if strings.HasPrefix(rest, ":") {
		sep = ":"
	}
	if typ := strings.Index(format, "type"); typ >= 0 && start > typ {
		if head, tail, ok := strings.Cut(msg, ": "); ok {
			return head + ": " + tag + sep + " " + tail
		}
	}
	return tag + sep + " " + msg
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
	return WithTicket(values["commit.format"], TicketKey(values, milestone), msg)
}
