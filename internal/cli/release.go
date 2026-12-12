package cli

import (
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/khuebt/herdr-runner-kit/internal/project"
)

func newProjectRequestSyncCommand() *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "Commit the cards of requests without code, and the backlog, on the current branch",
		Long: "sync commits, on the current branch of a live project's main checkout, the card of every " +
			"request in backlog or rejected, which gets no code to carry its card, with the kit's rendered " +
			"records: the backlog, whose Requests table lists every request, the snapshot and the " +
			"decisions. Roadmap generation is skipped on live projects. Existing record files without " +
			"a generated header (\"Generated from the project record\" or the one releases before 0.22.0 wrote) are left unchanged, with a warning. " +
			"Cards are <KEY>.md in files.requests (default " + project.RequestsDir +
			"). A card already in the checkout, including an existing committed default card, is committed " +
			"as it is; else the draft the request's runner wrote in its out folder is copied there first. " +
			"Every card is refused when it names another key or looks like it holds a secret or contact " +
			"details, and sync refuses while such a request has neither a card nor a draft. The " +
			"backlog and changelog are files only the kit writes, so runners on parallel branches never " +
			"conflict over them. It refuses on the base branch, on a detached HEAD and while the checkout " +
			"is busy. It skips a request being started and one whose card the base branch holds already, " +
			"which merging the base brings. Merge the branch into the base before starting a synced " +
			"request, since its runner commits the card again from the base. It is a live project's " +
			"records commit point.",
		Example: `  git switch -c chore/GCD-30-backlog && hrk project request sync`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := project.RefuseInsideRunner(os.Getenv); err != nil {
				return err
			}
			store, p, err := openProject(name)
			if err != nil {
				return err
			}
			synced, err := project.SyncRequests(cmd.Context(), store, p.Name)
			out := cmd.OutOrStdout()
			for _, card := range synced.Copied {
				fmt.Fprintf(out, "%s: copied the draft card of its request runner to %s\n", strings.TrimSuffix(path.Base(card), ".md"), card)
			}
			for _, line := range synced.Reused {
				fmt.Fprintln(out, line)
			}
			for _, line := range synced.Skipped {
				fmt.Fprintf(out, "skipped %s\n", line)
			}
			if err != nil {
				return err
			}
			if len(synced.Copied) > 0 {
				defer fmt.Fprintln(out, "note: merge this branch into the base before you start one of these requests: its runner, cut from the base, commits the card too, and the two would meet in an add/add conflict")
			}
			cards := "no request card"
			if len(synced.Cards) > 0 {
				cards = fmt.Sprintf("%d request card(s)", len(synced.Cards))
			}
			if synced.Commit == "" {
				_, err = fmt.Fprintf(out, "%s: the records and %s were already committed\n", p.Name, cards)
				return err
			}
			_, err = fmt.Fprintf(out, "%s: committed the records and %s as %s\n", p.Name, cards, shortCommit(synced.Commit))
			return err
		},
	}
	cmd.Flags().StringVar(&name, "project", "", projectFlagHelp)
	return cmd
}

func newProjectReleaseCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "release",
		Short: "Release the merged requests of a live project",
		Args:  cobra.NoArgs,
	}
	cmd.AddCommand(newProjectReleaseNotesCommand())
	return cmd
}

func newProjectReleaseNotesCommand() *cobra.Command {
	var name, version, date string
	cmd := &cobra.Command{
		Use:   "notes --version VERSION [--date YYYY-MM-DD]",
		Short: "Write the changelog block of a release from the merged requests' cards",
		Long: "notes releases every merged request of a live project. It reads the Changelog line " +
			"section of each one's <KEY>.md card in files.requests (default " + project.RequestsDir +
			", also checked for existing cards), as committed on the current " +
			"branch, and refuses, naming them, while a card is missing or has no line. It drops the lines " +
			"that say \"internal\", takes the project's ticket keys and tracker links out of the rest, " +
			"refuses a line that still holds another ticket key, and writes them under " +
			"\"## <version> — <date>\" at the top of the changelog (files.changelog, else CHANGELOG.md), " +
			"below an Unreleased section and above its first release heading. A request becomes merged when " +
			"the cleanup check of hrk wait or hrk cleanup finds its work branch merged, or with hrk project " +
			"request set <KEY> merged when it was merged where cleanup does not look. It records the " +
			"requests released and commits the changelog " +
			"with the rendered records, the backlog among them, on the current branch; it refuses on the " +
			"base branch, on a detached HEAD, while the checkout is busy, while the changelog has local " +
			"changes and for a version already released. When the process value release.notes names the " +
			"repository's own release tool instead of kit, it prints the lines for that tool, records the " +
			"requests released and edits no file. Edit the wording in the pull request.",
		Example: `  hrk project release notes --version v1.3.0
  hrk project release notes --version v1.3.1 --date 2026-12-14`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := project.RefuseInsideRunner(os.Getenv); err != nil {
				return err
			}
			if strings.TrimSpace(version) == "" {
				return errors.New("name the release with --version, such as v1.3.0")
			}
			o := project.ReleaseOptions{Version: version, Now: time.Now()}
			if date != "" {
				d, err := time.ParseInLocation(time.DateOnly, strings.TrimSpace(date), time.Local)
				if err != nil {
					return fmt.Errorf("--date %q: want a day such as 2026-12-12", date)
				}
				o.Date = d
			}
			store, p, err := openProject(name)
			if err != nil {
				return err
			}
			n, err := project.ReleaseNotes(cmd.Context(), store, p.Name, o)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if n.Tool != "" {
				fmt.Fprintf(out, "%s keeps its own release tool (release.notes: %s), so the kit edits no file; give it these lines for %s, %s:\n",
					p.Name, n.Tool, n.Version, n.Date)
			} else {
				fmt.Fprintf(out, "%s: wrote %d line(s) under ## %s — %s at the top of %s and committed it with the records as %s\n",
					p.Name, len(n.Lines), n.Version, n.Date, n.Changelog, shortCommit(n.Commit))
			}
			for _, line := range n.Reused {
				fmt.Fprintln(out, line)
			}
			for _, l := range n.Lines {
				fmt.Fprintf(out, "- %s\n", l)
			}
			fmt.Fprintf(out, "released: %s\n", strings.Join(n.Released, ", "))
			if len(n.Internal) > 0 {
				fmt.Fprintf(out, "internal, left out of the changelog: %s\n", strings.Join(n.Internal, ", "))
			}
			if n.Tool != "" {
				fmt.Fprintf(out, "the backlog shows them released with the next hrk project request sync --project %s\n", p.Name)
			}
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&name, "project", "", projectFlagHelp)
	f.StringVar(&version, "version", "", "version of the release, such as v1.3.0")
	f.StringVar(&date, "date", "", "day of the release, YYYY-MM-DD (default: today)")
	return cmd
}
