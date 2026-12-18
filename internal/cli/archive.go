package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/joedursun/kanban/internal/kanban"
)

func (a *app) archiveCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "archive", Short: "Archive tasks, and find, show, restore, and delete archived tasks"}
	cmd.AddCommand(
		a.bulkCmd("add <task>...", "Move tasks from the board to the archive", "archived %s",
			func(ctx context.Context, svc *kanban.Service, ids []int64) (kanban.BulkResult, error) {
				return svc.ArchiveTasks(ctx, ids)
			}),
		a.bulkCmd("restore <task>...", "Move archived tasks back to the board", "restored %s",
			func(ctx context.Context, svc *kanban.Service, ids []int64) (kanban.BulkResult, error) {
				return svc.RestoreTasks(ctx, ids)
			}),
		a.archiveRmCmd(), a.archiveListCmd(), a.archiveShowCmd(), a.archiveStatusCmd(), a.archiveVerifyCmd(), a.archiveRecoverCmd(),
	)
	return cmd
}

// taskRefs parses task references.
func taskRefs(args []string) ([]int64, error) {
	ids := make([]int64, len(args))
	for i, ref := range args {
		id, err := kanban.ParseTaskRef(ref)
		if err != nil {
			return nil, err
		}
		ids[i] = id
	}
	return ids, nil
}

// bulkCmd returns a command that calls fn with the tasks of its arguments and prints done with each key.
func (a *app) bulkCmd(use, short, done string, fn func(context.Context, *kanban.Service, []int64) (kanban.BulkResult, error)) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.MinimumNArgs(1),
		RunE: a.run(func(ctx context.Context, svc *kanban.Service, args []string) error {
			ids, err := taskRefs(args)
			if err != nil {
				return err
			}
			res, err := fn(ctx, svc, ids)
			if err != nil {
				return err
			}
			return a.print(res, func(w io.Writer) {
				for _, k := range res.Keys {
					fmt.Fprintf(w, done+"\n", k)
				}
				for _, s := range res.Skipped {
					fmt.Fprintf(w, "skipped %s: %s\n", s.Key, s.Message)
				}
			})
		}),
	}
}

func (a *app) archiveRmCmd() *cobra.Command {
	var yes bool
	cmd := a.bulkCmd("rm <task>... --yes", "Delete archived tasks with their comments and attachments for good", "deleted %s from the archive",
		func(ctx context.Context, svc *kanban.Service, ids []int64) (kanban.BulkResult, error) {
			if !yes {
				return kanban.BulkResult{}, errors.New("add --yes to delete for good")
			}
			return svc.DeleteArchived(ctx, ids)
		})
	cmd.Flags().BoolVar(&yes, "yes", false, "confirm the delete; it cannot be undone")
	return cmd
}

// dayFlag is a YYYY-MM-DD flag in the local time zone. With end, the value is the start of the next day,
// so the day is in an exclusive range.
type dayFlag struct {
	t   **time.Time
	end bool
}

func (d dayFlag) String() string {
	if *d.t == nil {
		return ""
	}
	t := **d.t
	if d.end {
		t = t.AddDate(0, 0, -1)
	}
	return t.Format(time.DateOnly)
}

func (d dayFlag) Set(v string) error {
	t, err := time.ParseInLocation(time.DateOnly, v, time.Local)
	if err != nil {
		return fmt.Errorf("invalid date %q, want YYYY-MM-DD", v)
	}
	if d.end {
		t = t.AddDate(0, 0, 1)
	}
	*d.t = &t
	return nil
}

func (d dayFlag) Type() string { return "date" }

func (a *app) archiveListCmd() *cobra.Command {
	var f kanban.ArchiveFilter
	cmd := &cobra.Command{
		Use:   "list",
		Short: "Find archived tasks, newest archived first",
		Args:  cobra.NoArgs,
		RunE: a.run(func(ctx context.Context, svc *kanban.Service, _ []string) error {
			p, err := svc.SearchArchive(ctx, f)
			if err != nil {
				return err
			}
			return a.print(p, func(w io.Writer) {
				tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "KEY\tSTATUS\tPROJECT\tARCHIVED\tTITLE")
				for _, t := range p.Tasks {
					project := ""
					if t.Project != nil {
						project = t.Project.Name
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", t.Key, t.Status, project, t.ArchivedAt.Local().Format(time.DateOnly), t.Title)
				}
				tw.Flush()
				fmt.Fprintf(w, "%d of %d", len(p.Tasks), p.Total)
				if p.NextCursor != "" {
					fmt.Fprintf(w, "; next: --cursor %s", p.NextCursor)
				}
				fmt.Fprintln(w)
			})
		}),
	}
	fl := cmd.Flags()
	fl.StringVarP(&f.Query, "query", "q", "", "words; each must match the start of a word in the task; a key such as K-12 also matches that task")
	fl.StringVarP(&f.Project, "project", "p", "", "project name or id; 0 or none for tasks with no project")
	fl.StringArrayVarP(&f.Labels, "label", "l", nil, "label name or id; repeat to require more")
	fl.Var(dayFlag{t: &f.CreatedFrom}, "created-from", "created on or after this day, YYYY-MM-DD")
	fl.Var(dayFlag{t: &f.CreatedTo, end: true}, "created-to", "created on or before this day, YYYY-MM-DD")
	fl.Var(dayFlag{t: &f.ArchivedFrom}, "archived-from", "archived on or after this day, YYYY-MM-DD")
	fl.Var(dayFlag{t: &f.ArchivedTo, end: true}, "archived-to", "archived on or before this day, YYYY-MM-DD")
	fl.IntVar(&f.Limit, "limit", 0, fmt.Sprintf("rows per page (default %d, at most %d)", kanban.DefaultArchivePage, kanban.MaxArchivePage))
	fl.StringVar(&f.Cursor, "cursor", "", "next cursor of the earlier page")
	return cmd
}

func (a *app) archiveShowCmd() *cobra.Command {
	return a.taskRefCmd("show <task>", "Show an archived task with its links, checklists, comments, and attachments", 1,
		func(ctx context.Context, svc *kanban.Service, id int64, _ []string) error {
			at, err := svc.GetArchivedTask(ctx, id)
			if err != nil {
				return err
			}
			return a.print(at, func(w io.Writer) {
				t := at.Task
				t.Labels = make([]kanban.Label, len(at.Labels))
				for i, l := range at.Labels {
					t.Labels[i] = kanban.Label{Name: l.Name, Color: l.Color}
				}
				printTaskBody(w, t)
				fmt.Fprintf(w, "\narchived: %s\n", at.ArchivedAt.Local().Format("2006-01-02 15:04"))
				if at.OnBoard {
					fmt.Fprintln(w, "also on the board")
				}
				if len(at.Attachments) > 0 {
					fmt.Fprintln(w, "attachments:")
				}
				for _, att := range at.Attachments {
					fmt.Fprintf(w, "  %s  %d bytes  %s\n", att.Name, att.Size, att.URL)
				}
			})
		})
}

// printKeys prints "name: K-1, K-2" when keys is not empty.
func printKeys(w io.Writer, name string, keys []string) {
	if len(keys) > 0 {
		fmt.Fprintf(w, "%s: %s\n", name, strings.Join(keys, ", "))
	}
}

// printStatus prints the state of the archive.
func printStatus(w io.Writer, st kanban.ArchiveStatus) {
	fmt.Fprintf(w, "state: %s\n", st.State)
	if st.Message != "" {
		fmt.Fprintf(w, "message: %s\n", st.Message)
	}
	fmt.Fprintf(w, "path: %s\ntasks: %d\nbytes: %d\n", st.Path, st.Tasks, st.Bytes)
	if st.CopyAt != nil {
		fmt.Fprintf(w, "copy: %s, %s\n", st.CopyPath, st.CopyAt.Local().Format("2006-01-02 15:04"))
	}
	printKeys(w, "conflicts", st.Conflicts)
}

func (a *app) archiveStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show the state of the archive file and its copy",
		Args:  cobra.NoArgs,
		RunE: a.run(func(ctx context.Context, svc *kanban.Service, _ []string) error {
			st, err := svc.ArchiveStatus(ctx)
			if err != nil {
				return err
			}
			return a.print(st, func(w io.Writer) { printStatus(w, st) })
		}),
	}
}

func (a *app) archiveVerifyCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "verify",
		Short: "Check the archive in full, repair its search index, clean up tasks in both files, and refresh the copy; exit 1 when not clean",
		Args:  cobra.NoArgs,
		RunE: a.run(func(ctx context.Context, svc *kanban.Service, _ []string) error {
			rep, err := svc.VerifyArchive(ctx)
			if err != nil {
				return err
			}
			if err := a.print(rep, func(w io.Writer) {
				fmt.Fprintf(w, "integrity: %s\nindex ok: %t\n", strings.Join(rep.Integrity, "; "), rep.IndexOK)
				if rep.IndexRebuilt {
					fmt.Fprintln(w, "index rebuilt")
				}
				printKeys(w, "bad rows", rep.BadRows)
				printKeys(w, "removed from the archive", rep.Settle.Removed)
				printStatus(w, rep.Status)
			}); err != nil {
				return err
			}
			if len(rep.Integrity) != 1 || rep.Integrity[0] != "ok" || !rep.IndexOK || len(rep.BadRows) > 0 ||
				rep.Status.State != kanban.ArchiveOK && rep.Status.State != kanban.ArchiveNone {
				return errors.New("the archive is not clean; run `kanban archive recover`")
			}
			return nil
		}),
	}
}

func (a *app) archiveRecoverCmd() *cobra.Command {
	var empty bool
	cmd := &cobra.Command{
		Use:   "recover",
		Short: "Replace a damaged or missing archive with its copy, and take the readable rows of the damaged file",
		Args:  cobra.NoArgs,
		RunE: a.run(func(ctx context.Context, svc *kanban.Service, _ []string) error {
			rep, err := svc.RecoverArchive(ctx, empty)
			if err != nil {
				return err
			}
			return a.print(rep, func(w io.Writer) {
				if rep.MovedTo != "" {
					fmt.Fprintf(w, "moved the damaged file to: %s\n", rep.MovedTo)
				}
				fmt.Fprintf(w, "from copy: %d\n", rep.FromCopy)
				if rep.CopyAt != nil {
					fmt.Fprintf(w, "copy made: %s\n", rep.CopyAt.Local().Format("2006-01-02 15:04"))
				}
				printKeys(w, "salvaged", rep.Salvaged)
				printKeys(w, "lost", rep.Lost)
				for _, note := range rep.Notes {
					fmt.Fprintf(w, "note: %s\n", note)
				}
			})
		}),
	}
	cmd.Flags().BoolVar(&empty, "empty", false, "start an empty archive when the copy is missing or damaged")
	return cmd
}

func (a *app) settingsCmd() *cobra.Command {
	var days int
	cmd := &cobra.Command{
		Use:   "settings",
		Short: "Show or change the board settings",
		Args:  cobra.NoArgs,
	}
	cmd.RunE = a.run(func(ctx context.Context, svc *kanban.Service, _ []string) error {
		get := svc.GetSettings
		if cmd.Flags().Changed("auto-archive-days") {
			get = func(ctx context.Context) (kanban.Settings, error) {
				return svc.SaveSettings(ctx, kanban.SettingsInput{AutoArchiveDays: &days})
			}
		}
		s, err := get(ctx)
		if err != nil {
			return err
		}
		return a.print(s, func(w io.Writer) { fmt.Fprintf(w, "auto_archive_days: %d\n", s.AutoArchiveDays) })
	})
	cmd.Flags().IntVar(&days, "auto-archive-days", 0, fmt.Sprintf("archive Done tasks this many days after completion, 0 to %d; 0 turns it off", kanban.AutoArchiveDaysMax))
	return cmd
}
