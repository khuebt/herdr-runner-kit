package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/khuebt/herdr-runner-kit/internal/harness"
	"github.com/khuebt/herdr-runner-kit/internal/runner"
	"github.com/khuebt/herdr-runner-kit/internal/state"
	"github.com/khuebt/herdr-runner-kit/internal/task"
)

func newUsageCommand() *cobra.Command {
	var since, until, owner, by string
	var all, withMain, asJSON bool
	cmd := &cobra.Command{
		Use:   "usage [id...]",
		Short: "Total the token usage of tasks and main sessions, per task, owner or kind",
		Long: "usage reads the token usage of each task's agent sessions and their subagents from " +
			"their transcripts, so a running task counts too; a task whose transcript is gone shows " +
			"the usage stored at its finish. Only Claude runners have usage; the others show -. " +
			"Tasks of this main session (else of the current folder's main repository, without its labelled " +
			"mains) and of every project are listed, " +
			"and --since and --until keep those that finished in the window, or started in it while " +
			"running. --main adds recorded main sessions, counting supported calls in the window; " +
			"unsupported main usage stays visible and makes totals partial. --by kind sums per task " +
			"kind, with main sessions as the kind main. When tasks in the window are left out only " +
			"because another owner has them, a note on stderr counts them. " +
			"UNITS weigh tokens by list-price ratios to an input token: input 1, cache read 0.1, " +
			"5-minute cache write 1.25, 1-hour cache write 2, output 5. They compare runs; they are " +
			"not money. MAX-CTX is the largest context one call of the task's own sessions carried.",
		RunE: func(cmd *cobra.Command, args []string) error {
			now := time.Now()
			var o usageOptions
			var err error
			if o.from, err = parseWhen(since, now); err != nil {
				return fmt.Errorf("--since: %w", err)
			}
			if o.to, err = parseWhen(until, now); err != nil {
				return fmt.Errorf("--until: %w", err)
			}
			if by != "task" && by != "owner" && by != "kind" {
				return fmt.Errorf("--by takes task, owner or kind, not %q", by)
			}
			for _, a := range args {
				id, err := parseTaskID(a)
				if err != nil {
					return err
				}
				o.ids = append(o.ids, id)
			}
			r, err := openRunner()
			if err != nil {
				return err
			}
			tasks, err := r.Store.List()
			if err != nil {
				return err
			}
			o.all, o.owner, o.projects = all, owner, owner == ""
			if !all && owner == "" {
				o.owner = currentOwner(cmd)
			}
			rows, others := taskUsage(tasks, o)
			if others > 0 && owner == "" {
				fmt.Fprintf(cmd.ErrOrStderr(), "note: %d tasks of other owners not counted; use --all\n", others)
			}
			if withMain {
				sessions, err := r.Store.ReadMainSessions()
				if err != nil {
					return err
				}
				rows = append(rows, mainUsage(sessions, o)...)
			}
			switch by {
			case "owner":
				rows = sumUsage(rows, func(r usageRow) usageRow { return usageRow{Owner: r.Owner} })
			case "kind":
				rows = sumUsage(rows, func(r usageRow) usageRow { return usageRow{Kind: r.Kind} })
			}
			if asJSON {
				return printUsageJSON(cmd.OutOrStdout(), rows)
			}
			return printUsage(cmd.OutOrStdout(), rows, by)
		},
	}
	f := cmd.Flags()
	f.StringVar(&since, "since", "", "only tasks and main calls from this time on: an age such as 24h or 7d, or a time such as 2026-10-17 or 2026-10-17 09:30")
	f.StringVar(&until, "until", "", "only tasks and main calls up to this time, in --since's forms")
	f.StringVar(&owner, "owner", "", "only tasks of this main session, such as /repo or review@/repo for a labelled main (default: this main session, else the main repository of the current folder, plus the tasks of every project)")
	f.BoolVar(&all, "all", false, "tasks of every main session")
	f.StringVar(&by, "by", "task", "one row per task, owner or kind")
	f.BoolVar(&withMain, "main", false, "add the recorded main sessions")
	f.BoolVar(&asJSON, "json", false, "print the rows and the total as JSON")
	return cmd
}

type usageOptions struct {
	ids           []string
	owner         string
	all, projects bool
	from, to      time.Time
}

// usageRow is one line of usage: a task, a main session, or the sum of an
// owner or a kind. Usage is nil when none could be read.
type usageRow struct {
	Task        string      `json:"task,omitempty"`
	Kind        string      `json:"kind,omitempty"`
	Agent       string      `json:"agent,omitempty"`
	Status      string      `json:"status,omitempty"`
	Owner       string      `json:"owner"`
	Tasks       int         `json:"tasks,omitempty"` // in a summed row
	Usage       *task.Usage `json:"usage"`
	Unsupported int         `json:"unsupported,omitempty"` // main sessions without a usage parser
}

// mainOwner is the owner of main session rows: one main session serves
// every repository.
const mainOwner = "main"

// taskUsage reads the usage of the tasks o selects, and counts those in o's
// window that only their owner leaves out, without reading their transcripts.
func taskUsage(tasks []*task.Task, o usageOptions) (rows []usageRow, others int) {
	for _, t := range tasks {
		if len(o.ids) > 0 && !slices.Contains(o.ids, t.ID) {
			continue
		}
		at := t.FinishedAt
		if !t.Status.Terminal() || at.IsZero() {
			at = t.CreatedAt
		}
		if (!o.from.IsZero() && at.Before(o.from)) || (!o.to.IsZero() && at.After(o.to)) {
			continue
		}
		if len(o.ids) == 0 && !o.all && t.Owner != o.owner && (!o.projects || !task.IsProjectOwner(t.Owner)) {
			others++
			continue
		}
		u := runner.ReadUsage(t.Transcripts, time.Time{}, time.Time{})
		if u == nil {
			u = t.Usage
		}
		rows = append(rows, usageRow{Task: t.ID, Kind: t.Kind, Agent: t.Agent, Status: string(t.Status), Owner: t.Owner, Usage: u})
	}
	return rows, others
}

// mainUsage reads the calls in o's window of each recorded main session.
// Unsupported sessions stay visible because their calls cannot be windowed.
func mainUsage(sessions []state.MainSession, o usageOptions) []usageRow {
	var rows []usageRow
	for _, m := range sessions {
		if m.Transcript == "" && m.Harness == "" {
			continue // recorded before transcripts were kept
		}
		row := usageRow{Task: "main " + m.ID[:min(8, len(m.ID))], Kind: "main", Owner: mainOwner}
		var supported bool
		row.Usage, supported, _ = harness.MainUsage(m.Harness, m.Transcript, o.from, o.to)
		if m.Harness != "" {
			row.Agent = string(m.Harness)
		}
		if !supported {
			row.Status, row.Unsupported = "not supported", 1
		}
		if row.Usage != nil && row.Usage.Calls == 0 {
			continue // no call in the window
		}
		rows = append(rows, row)
	}
	return rows
}

// sumUsage sums the rows that share a group, in the order groups first
// appear. group returns the row that names r's group.
func sumUsage(rows []usageRow, group func(r usageRow) usageRow) []usageRow {
	var out []usageRow
	index := map[usageRow]int{}
	for _, r := range rows {
		g := group(r)
		i, ok := index[g]
		if !ok {
			i = len(out)
			index[g] = i
			out = append(out, g)
		}
		out[i].Tasks++
		out[i].Unsupported += r.Unsupported
		if r.Usage != nil {
			if out[i].Usage == nil {
				out[i].Usage = &task.Usage{}
			}
			out[i].Usage.Add(r.Usage)
		}
	}
	for i := range out {
		out[i].Status = usageStatus(out[i].Usage, out[i].Unsupported)
	}
	return out
}

func usageStatus(u *task.Usage, unsupported int) string {
	if unsupported == 0 {
		return ""
	}
	if u == nil {
		return "not supported"
	}
	return "partial"
}

func usageTotal(rows []usageRow) (*task.Usage, int) {
	var total task.Usage
	unsupported, measured := 0, false
	for _, r := range rows {
		unsupported += r.Unsupported
		if r.Usage != nil {
			measured = true
			total.Add(r.Usage)
		}
	}
	if unsupported > 0 && !measured {
		return nil, unsupported
	}
	return &total, unsupported
}

func printUsage(out io.Writer, rows []usageRow, by string) error {
	summed := by != "task"
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	total, unsupported := usageTotal(rows)
	numbers := func(u *task.Usage) string {
		if u == nil {
			return "-\t-\t-\t-"
		}
		return fmt.Sprintf("%d\t%s\t%d\t%s", u.Calls, task.Count(float64(u.MaxContext)), u.Subagents, task.Count(u.Units))
	}
	if summed {
		if unsupported > 0 {
			fmt.Fprintf(w, "%s\tTASKS\tSTATUS\tCALLS\tMAX-CTX\tSUBAGENTS\tUNITS\n", strings.ToUpper(by))
		} else {
			fmt.Fprintf(w, "%s\tTASKS\tCALLS\tMAX-CTX\tSUBAGENTS\tUNITS\n", strings.ToUpper(by))
		}
		for _, r := range rows {
			name := r.Owner
			if by == "kind" {
				name = orDash(r.Kind)
			}
			fmt.Fprintf(w, "%s\t%d\t", name, r.Tasks)
			if unsupported > 0 {
				fmt.Fprintf(w, "%s\t", orDash(r.Status))
			}
			fmt.Fprintln(w, numbers(r.Usage))
		}
	} else {
		fmt.Fprintln(w, "TASK\tKIND\tAGENT\tSTATUS\tCALLS\tMAX-CTX\tSUBAGENTS\tUNITS")
		for _, r := range rows {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", r.Task, r.Kind, orDash(r.Agent), orDash(r.Status), numbers(r.Usage))
		}
	}
	status := usageStatus(total, unsupported)
	if summed {
		fmt.Fprint(w, "total\t\t")
		if unsupported > 0 {
			fmt.Fprintf(w, "%s\t", status)
		}
		fmt.Fprintln(w, numbers(total))
	} else {
		fmt.Fprintf(w, "total\t\t\t%s\t%s\n", status, numbers(total))
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if unsupported > 0 {
		_, err := fmt.Fprintf(out, "%d main session(s): usage not supported; totals include only measured usage.\n", unsupported)
		return err
	}
	return nil
}

func printUsageJSON(out io.Writer, rows []usageRow) error {
	if rows == nil {
		rows = []usageRow{}
	}
	total, unsupported := usageTotal(rows)
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(struct {
		Rows        []usageRow  `json:"rows"`
		Total       *task.Usage `json:"total"`
		Unsupported int         `json:"unsupported,omitempty"`
		Status      string      `json:"status,omitempty"`
	}{rows, total, unsupported, usageStatus(total, unsupported)})
}

// parseWhen reads a --since or --until value: empty for none, an age such
// as 90m, 24h or 7d before now, or a local date or time.
func parseWhen(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, nil
	}
	if days, ok := strings.CutSuffix(s, "d"); ok {
		if n, err := strconv.ParseFloat(days, 64); err == nil {
			return now.Add(-time.Duration(n * float64(24*time.Hour))), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil {
		return now.Add(-d), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	for _, layout := range []string{"2006-01-02 15:04", "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("%q is neither an age such as 24h or 7d nor a time such as 2026-10-17 09:30", s)
}
