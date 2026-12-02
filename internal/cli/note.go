package cli

import (
	"context"
	"fmt"
	"io"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/joedursun/kanban/internal/kanban"
)

func (a *app) noteCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "note", Short: "List, add, edit, and remove project notes"}
	cmd.AddCommand(a.noteListCmd(), a.noteAddCmd(), a.noteEditCmd(), a.noteRmCmd())
	return cmd
}

// noteHead returns the id, a "*" for a pinned note, and the title.
func noteHead(n kanban.Note) string {
	pin := " "
	if n.Pinned {
		pin = "*"
	}
	return fmt.Sprintf("%d %s %s", n.ID, pin, n.Title)
}

// printNote prints the head of a note and its body lines.
func printNote(w io.Writer, n kanban.Note) {
	fmt.Fprintln(w, noteHead(n))
	printLines(w, n.Body, "    ")
}

func (a *app) noteListCmd() *cobra.Command {
	var f kanban.NoteFilter
	cmd := &cobra.Command{
		Use:   "list <project>",
		Short: "List the notes of a project, pinned first; a * marks a pinned note; with --id or -q, also the bodies",
		Args:  cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, svc *kanban.Service, args []string) error {
			notes, err := svc.ListNotes(ctx, args[0], f)
			if err != nil {
				return err
			}
			filtered := f.Query != "" || len(f.IDs) > 0
			return a.print(map[string][]kanban.Note{"notes": notes}, func(w io.Writer) {
				for _, n := range notes {
					if filtered {
						printNote(w, n)
					} else {
						fmt.Fprintln(w, noteHead(n))
					}
				}
			})
		}),
	}
	cmd.Flags().StringVarP(&f.Query, "query", "q", "", "words; a note matches when its title or body has one or more of them")
	cmd.Flags().Int64SliceVar(&f.IDs, "id", nil, "note id; repeat for more")
	return cmd
}

func (a *app) noteAddCmd() *cobra.Command {
	var body string
	var pinned bool
	cmd := &cobra.Command{
		Use:   "add <project> <title>",
		Short: "Add a note to a project",
		Args:  cobra.ExactArgs(2),
		RunE: a.run(func(ctx context.Context, svc *kanban.Service, args []string) error {
			n, err := svc.CreateNote(ctx, args[0], kanban.NoteInput{Title: &args[1], Body: &body, Pinned: &pinned})
			if err != nil {
				return err
			}
			return a.print(n, func(w io.Writer) { printNote(w, n) })
		}),
	}
	cmd.Flags().StringVarP(&body, "body", "b", "", "detail and source link")
	cmd.Flags().BoolVar(&pinned, "pinned", false, "pin the note, so get_task shows it in full")
	return cmd
}

func (a *app) noteEditCmd() *cobra.Command {
	var title, body string
	var pinned bool
	cmd := &cobra.Command{
		Use:   "edit <id>",
		Short: "Change a note; flags you omit keep their value",
		Args:  cobra.ExactArgs(1),
	}
	cmd.RunE = a.run(func(ctx context.Context, svc *kanban.Service, args []string) error {
		id, err := parseNoteID(args[0])
		if err != nil {
			return err
		}
		f := cmd.Flags()
		n, err := svc.UpdateNote(ctx, id, kanban.NoteInput{
			Title: changed(f.Changed("title"), &title), Body: changed(f.Changed("body"), &body), Pinned: changed(f.Changed("pinned"), &pinned),
		})
		if err != nil {
			return err
		}
		return a.print(n, func(w io.Writer) { printNote(w, n) })
	})
	cmd.Flags().StringVar(&title, "title", "", "new title")
	cmd.Flags().StringVarP(&body, "body", "b", "", "new body")
	cmd.Flags().BoolVar(&pinned, "pinned", false, "true to pin, false to unpin")
	return cmd
}

func (a *app) noteRmCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "rm <id>",
		Short: "Delete a note",
		Args:  cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, svc *kanban.Service, args []string) error {
			id, err := parseNoteID(args[0])
			if err != nil {
				return err
			}
			if err := svc.DeleteNote(ctx, id); err != nil {
				return err
			}
			name := fmt.Sprintf("note %d", id)
			return a.print(map[string]string{"deleted": name}, func(w io.Writer) { fmt.Fprintf(w, "deleted %s\n", name) })
		}),
	}
}

func parseNoteID(v string) (int64, error) {
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid note id %q", v)
	}
	return id, nil
}

// changed returns p when the flag is set, and nil otherwise.
func changed[T any](set bool, p *T) *T {
	if set {
		return p
	}
	return nil
}
