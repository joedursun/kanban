package cli

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/joedursun/kanban/internal/kanban"
)

func (a *app) taskCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "task", Short: "Add, list, show, move, assign, and remove tasks, and set their role"}
	cmd.AddCommand(a.taskAddCmd(), a.taskListCmd(), a.taskShowCmd(), a.taskMoveCmd(), a.taskAssignCmd(), a.taskRoleCmd(), a.taskRmCmd())
	return cmd
}

// printTask prints one task with its links, checklists, and comments.
func (a *app) printTask(t kanban.Task) error {
	return a.print(t, func(w io.Writer) { printTaskBody(w, t) })
}

// printTaskBody prints the text of one task.
func printTaskBody(w io.Writer, t kanban.Task) {
	fmt.Fprintf(w, "%s  %s\nstatus: %s\nassignee: %s\n", t.Key, t.Title, t.Status, assigneeText(t))
	if t.Role != nil {
		fmt.Fprintf(w, "role: %s\n", t.Role.Name)
	}
	if t.Project != nil {
		fmt.Fprintf(w, "project: %s\n", t.Project.Name)
	}
	if len(t.Labels) > 0 {
		names := make([]string, len(t.Labels))
		for i, l := range t.Labels {
			names[i] = l.Name
		}
		fmt.Fprintf(w, "labels: %s\n", strings.Join(names, ", "))
	}
	for _, l := range t.Links {
		fmt.Fprintln(w, strings.TrimSpace("link: "+l.Label+" "+l.URL))
	}
	if t.Description != "" {
		fmt.Fprintf(w, "\n%s\n", t.Description)
	}
	for _, cl := range t.Checklists {
		ordered := ""
		if cl.Ordered {
			ordered = " (ordered)"
		}
		fmt.Fprintf(w, "\n%s%s\n", cmp.Or(cl.Title, "Checklist"), ordered)
		for i, it := range cl.Items {
			mark, note := " ", ""
			if it.Done {
				mark = "x"
			}
			if it.Blocked {
				note = "  (blocked)"
			}
			fmt.Fprintf(w, "  [%s] %d. %s%s\n", mark, i+1, it.Text, note)
		}
	}
	if len(t.Comments) > 0 {
		fmt.Fprintf(w, "\nComments (%d)\n", t.CommentCount)
	}
	for _, th := range t.Comments {
		printComment(w, th.Comment, "  ")
		for _, r := range th.Replies {
			printComment(w, r, "      ")
		}
	}
	if pc := t.ProjectContext; pc != nil {
		printProjectContext(w, t.Project.Name, pc)
	}
	if r := t.Role; r != nil && r.Instructions != "" {
		fmt.Fprintf(w, "\nRole %s\n", r.Name)
		printLines(w, r.Instructions, "  ")
	}
}

// printProjectContext prints the project description, the pinned notes in full, and the titles of the other notes.
func printProjectContext(w io.Writer, project string, pc *kanban.ProjectContext) {
	if pc.Description != "" {
		fmt.Fprintf(w, "\nProject %s\n", project)
		printLines(w, pc.Description, "  ")
	}
	if len(pc.PinnedNotes) > 0 {
		fmt.Fprintln(w, "\nPinned notes")
	}
	for _, n := range pc.PinnedNotes {
		fmt.Fprintf(w, "  %d  %s\n", n.ID, n.Title)
		printLines(w, n.Body, "      ")
	}
	if len(pc.OtherNotes) > 0 {
		fmt.Fprintln(w, "\nOther notes")
	}
	for _, n := range pc.OtherNotes {
		fmt.Fprintf(w, "  %d  %s\n", n.ID, n.Title)
	}
}

// printComment prints a comment head and its body lines, each with indent.
func printComment(w io.Writer, c kanban.Comment, indent string) {
	edited := ""
	if c.EditedAt != nil {
		edited = " (edited)"
	}
	fmt.Fprintf(w, "%s%s, %s%s:\n", indent, c.Author, c.CreatedAt.Local().Format("2006-01-02 15:04"), edited)
	printLines(w, c.Body, indent+"  ")
}

// printLines prints each line of text with indent.
func printLines(w io.Writer, text, indent string) {
	for line := range strings.Lines(text) {
		fmt.Fprintf(w, "%s%s\n", indent, strings.TrimSuffix(line, "\n"))
	}
}

func (a *app) taskAddCmd() *cobra.Command {
	var in kanban.CreateTaskInput
	var status string
	cmd := &cobra.Command{
		Use:   "add <title>",
		Short: "Add a task at the bottom of a column",
		Args:  cobra.ExactArgs(1),
		RunE: a.run(func(ctx context.Context, svc *kanban.Service, args []string) error {
			in.Title, in.Status = args[0], kanban.Status(status)
			t, err := svc.CreateTask(ctx, in)
			if err != nil {
				return err
			}
			return a.printTask(t)
		}),
	}
	f := cmd.Flags()
	f.StringVarP(&status, "status", "s", "", "status (default todo)")
	f.StringVarP(&in.Project, "project", "p", "", "project name or id")
	f.StringVarP((*string)(&in.Assignee), "assignee", "a", "", "user (default) or agent")
	f.StringVar(&in.AssigneeName, "assignee-name", "", "worker agent name; needs -a agent")
	f.StringVar(&in.Role, "role", "", "existing role name or id")
	f.StringArrayVarP(&in.Labels, "label", "l", nil, "label name; repeat for more")
	f.StringArrayVar(&in.Links, "link", nil, "pull request URL, ticket URL, ticket ID, or URL; repeat for more")
	f.StringVarP(&in.Description, "description", "d", "", "description")
	return cmd
}

func (a *app) taskListCmd() *cobra.Command {
	var f kanban.TaskFilter
	var statuses []string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List tasks",
		Args:  cobra.NoArgs,
		RunE: a.run(func(ctx context.Context, svc *kanban.Service, _ []string) error {
			for _, st := range statuses {
				f.Status = append(f.Status, kanban.Status(st))
			}
			tasks, err := svc.ListTasks(ctx, f)
			if err != nil {
				return err
			}
			return a.print(map[string][]kanban.Task{"tasks": tasks}, func(w io.Writer) {
				tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
				for _, t := range tasks {
					project := ""
					if t.Project != nil {
						project = t.Project.Name
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", t.Key, t.Status, assigneeText(t), project, t.Title)
				}
				tw.Flush()
			})
		}),
	}
	fl := cmd.Flags()
	fl.StringVar(&f.View, "view", "", "active (default), backlog, or all")
	fl.StringArrayVarP(&statuses, "status", "s", nil, "status; repeat for more")
	fl.StringVarP(&f.Project, "project", "p", "", "project name or id; 0 or none for tasks with no project")
	fl.StringArrayVarP(&f.Labels, "label", "l", nil, "label name or id; repeat to require more")
	fl.StringVarP(&f.Assignee, "assignee", "a", "", "user or agent")
	fl.StringVar(&f.AssigneeName, "assignee-name", "", "worker agent name; none for agent tasks with no name")
	fl.StringVarP(&f.Query, "query", "q", "", "text in the title, description, key, or link labels")
	return cmd
}

// taskRefCmd returns a command whose first argument is a task reference.
func (a *app) taskRefCmd(use, short string, nargs int, fn func(ctx context.Context, svc *kanban.Service, id int64, args []string) error) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.ExactArgs(nargs),
		RunE: a.run(func(ctx context.Context, svc *kanban.Service, args []string) error {
			id, err := kanban.ParseTaskRef(args[0])
			if err != nil {
				return err
			}
			return fn(ctx, svc, id, args)
		}),
	}
}

func (a *app) taskShowCmd() *cobra.Command {
	return a.taskRefCmd("show <task>", "Show a task with its links and checklists", 1,
		func(ctx context.Context, svc *kanban.Service, id int64, _ []string) error {
			t, err := svc.GetTask(ctx, id)
			if err != nil {
				return err
			}
			return a.printTask(t)
		})
}

func (a *app) taskMoveCmd() *cobra.Command {
	return a.taskRefCmd("move <task> <status>", "Move a task to the bottom of a column", 2,
		func(ctx context.Context, svc *kanban.Service, id int64, args []string) error {
			t, err := svc.MoveTask(ctx, id, kanban.MoveInput{Status: kanban.Status(args[1])})
			if err != nil {
				return err
			}
			return a.printTask(t)
		})
}

func (a *app) taskAssignCmd() *cobra.Command {
	var name string
	var cmd *cobra.Command
	cmd = a.taskRefCmd("assign <task> <user|agent>", "Assign a task to the user or the agent", 2,
		func(ctx context.Context, svc *kanban.Service, id int64, args []string) error {
			assignee := kanban.Author(args[1])
			in := kanban.UpdateTaskInput{Assignee: &assignee}
			// An omitted flag keeps the name. An empty value clears it.
			if cmd.Flags().Changed("assignee-name") {
				in.AssigneeName = &name
			}
			t, err := svc.UpdateTask(ctx, id, in)
			if err != nil {
				return err
			}
			return a.printTask(t)
		})
	cmd.Flags().StringVar(&name, "assignee-name", "", `worker agent name, needs agent; "" clears the name`)
	return cmd
}

func (a *app) taskRoleCmd() *cobra.Command {
	return a.taskRefCmd("role <task> <role>", `Set the role of a task; none or "" removes it`, 2,
		func(ctx context.Context, svc *kanban.Service, id int64, args []string) error {
			t, err := svc.UpdateTask(ctx, id, kanban.UpdateTaskInput{Role: &args[1]})
			if err != nil {
				return err
			}
			return a.printTask(t)
		})
}

func (a *app) taskRmCmd() *cobra.Command {
	return a.taskRefCmd("rm <task>", "Delete a task", 1,
		func(ctx context.Context, svc *kanban.Service, id int64, _ []string) error {
			if err := svc.DeleteTask(ctx, id); err != nil {
				return err
			}
			key := kanban.TaskKey(id)
			return a.print(map[string]string{"deleted": key}, func(w io.Writer) { fmt.Fprintf(w, "deleted %s\n", key) })
		})
}

// assigneeText is the assignee of a task, followed by the worker name when the task has one.
func assigneeText(t kanban.Task) string {
	if t.AssigneeName == "" {
		return string(t.Assignee)
	}
	return string(t.Assignee) + " " + t.AssigneeName
}
