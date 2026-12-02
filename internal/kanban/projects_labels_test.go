package kanban_test

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/joedursun/kanban/internal/kanban"
)

// entity is the shared shape of a project and a label.
type entity struct {
	ID    int64
	Name  string
	Color string
}

// entityAPI runs the same tests on projects and labels.
type entityAPI struct {
	kind string
	save func(ctx context.Context, s *kanban.Service, e entity) (entity, error)
	del  func(ctx context.Context, s *kanban.Service, id int64) error
	find func(ctx context.Context, s *kanban.Service, ref string) (entity, error)
	list func(ctx context.Context, s *kanban.Service) ([]entity, error)
}

var entityAPIs = []entityAPI{
	{
		kind: "project",
		save: func(ctx context.Context, s *kanban.Service, e entity) (entity, error) {
			p, err := s.SaveProject(ctx, kanban.ProjectInput{ID: e.ID, Name: e.Name, Color: e.Color})
			return entity{p.ID, p.Name, p.Color}, err
		},
		del: func(ctx context.Context, s *kanban.Service, id int64) error { return s.DeleteProject(ctx, id) },
		find: func(ctx context.Context, s *kanban.Service, ref string) (entity, error) {
			p, err := s.FindProject(ctx, ref)
			return entity{p.ID, p.Name, p.Color}, err
		},
		list: func(ctx context.Context, s *kanban.Service) ([]entity, error) {
			ps, err := s.ListProjects(ctx)
			if ps == nil {
				return nil, err
			}
			out := []entity{}
			for _, p := range ps {
				out = append(out, entity{p.ID, p.Name, p.Color})
			}
			return out, err
		},
	},
	{
		kind: "label",
		save: func(ctx context.Context, s *kanban.Service, e entity) (entity, error) {
			l, err := s.SaveLabel(ctx, kanban.LabelInput{ID: e.ID, Name: e.Name, Color: e.Color})
			return entity{l.ID, l.Name, l.Color}, err
		},
		del: func(ctx context.Context, s *kanban.Service, id int64) error { return s.DeleteLabel(ctx, id) },
		find: func(ctx context.Context, s *kanban.Service, ref string) (entity, error) {
			l, err := s.FindLabel(ctx, ref)
			return entity{l.ID, l.Name, l.Color}, err
		},
		list: func(ctx context.Context, s *kanban.Service) ([]entity, error) {
			ls, err := s.ListLabels(ctx)
			if ls == nil {
				return nil, err
			}
			out := []entity{}
			for _, l := range ls {
				out = append(out, entity{l.ID, l.Name, l.Color})
			}
			return out, err
		},
	},
}

func (api entityAPI) mustSave(t *testing.T, s *kanban.Service, e entity) entity {
	t.Helper()
	got, err := api.save(t.Context(), s, e)
	if err != nil {
		t.Fatalf("save %s %+v: %v", api.kind, e, err)
	}
	return got
}

func (api entityAPI) mustList(t *testing.T, s *kanban.Service) []entity {
	t.Helper()
	got, err := api.list(t.Context(), s)
	if err != nil {
		t.Fatalf("list %ss: %v", api.kind, err)
	}
	if got == nil {
		t.Fatalf("list %ss returned nil, want a non-nil slice", api.kind)
	}
	return got
}

var hexColor = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

func TestPalette(t *testing.T) {
	if len(kanban.Palette) != 8 {
		t.Fatalf("palette has %d colors, want 8", len(kanban.Palette))
	}
	for _, c := range kanban.Palette {
		if !hexColor.MatchString(c) {
			t.Fatalf("palette color %q is not #rrggbb", c)
		}
	}
}

func TestEntitySaveAndList(t *testing.T) {
	for _, api := range entityAPIs {
		t.Run(api.kind, func(t *testing.T) {
			s := newService(t)
			if got := api.mustList(t, s); len(got) != 0 {
				t.Fatalf("new database has %d %ss", len(got), api.kind)
			}

			// No color picks Palette[count % 8].
			zeta := api.mustSave(t, s, entity{Name: "zeta"})
			alpha := api.mustSave(t, s, entity{Name: "alpha"})
			if zeta.ID == 0 || zeta.Color != kanban.Palette[0] || alpha.Color != kanban.Palette[1] {
				t.Fatalf("created %+v and %+v, want colors %s and %s", zeta, alpha, kanban.Palette[0], kanban.Palette[1])
			}
			mid := api.mustSave(t, s, entity{Name: "mid", Color: "#ABCDEF"})
			if mid.Color != "#ABCDEF" {
				t.Fatalf("color = %q, want #ABCDEF", mid.Color)
			}

			got := api.mustList(t, s)
			if len(got) != 3 || got[0] != alpha || got[1] != mid || got[2] != zeta {
				t.Fatalf("list = %+v, want alpha, mid, zeta", got)
			}

			// Partial update: an empty name or color keeps the old value.
			renamed := api.mustSave(t, s, entity{ID: zeta.ID, Name: "omega"})
			if renamed != (entity{zeta.ID, "omega", zeta.Color}) {
				t.Fatalf("rename = %+v", renamed)
			}
			recolored := api.mustSave(t, s, entity{ID: zeta.ID, Color: "#000000"})
			if recolored != (entity{zeta.ID, "omega", "#000000"}) {
				t.Fatalf("recolor = %+v", recolored)
			}
			// A rename to the same name with a different case is not a conflict.
			api.mustSave(t, s, entity{ID: zeta.ID, Name: "Omega"})
		})
	}
}

func TestEntitySaveErrors(t *testing.T) {
	for _, api := range entityAPIs {
		t.Run(api.kind, func(t *testing.T) {
			s := newService(t)
			first := api.mustSave(t, s, entity{Name: "Backend"})
			second := api.mustSave(t, s, entity{Name: "Frontend"})

			tests := []struct {
				name string
				in   entity
				code string
			}{
				{"duplicate name", entity{Name: "Backend"}, kanban.CodeConflict},
				{"duplicate name other case", entity{Name: "BACKEND"}, kanban.CodeConflict},
				{"rename to duplicate", entity{ID: second.ID, Name: "backend"}, kanban.CodeConflict},
				{"empty name", entity{Name: ""}, kanban.CodeInvalid},
				{"blank name", entity{Name: "  "}, kanban.CodeInvalid},
				{"bad color", entity{Name: "x", Color: "red"}, kanban.CodeInvalid},
				{"short color", entity{Name: "x", Color: "#fff"}, kanban.CodeInvalid},
				{"bad color on update", entity{ID: first.ID, Color: "#gggggg"}, kanban.CodeInvalid},
				{"unknown id", entity{ID: 999, Name: "x"}, kanban.CodeNotFound},
			}
			for _, tt := range tests {
				t.Run(tt.name, func(t *testing.T) {
					_, err := api.save(t.Context(), s, tt.in)
					wantCode(t, err, tt.code)
				})
			}
			if got := api.mustList(t, s); len(got) != 2 || got[0] != first || got[1] != second {
				t.Fatalf("failed saves changed the list: %+v", got)
			}
			wantCode(t, api.del(t.Context(), s, 999), kanban.CodeNotFound)
		})
	}
}

func TestEntityFind(t *testing.T) {
	for _, api := range entityAPIs {
		t.Run(api.kind, func(t *testing.T) {
			s := newService(t)
			alpha := api.mustSave(t, s, entity{Name: "Alpha"})

			tests := []struct {
				ref  string
				want entity
			}{
				{"alpha", alpha},
				{"ALPHA", alpha},
				{strconv.FormatInt(alpha.ID, 10), alpha},
			}
			for _, tt := range tests {
				got, err := api.find(t.Context(), s, tt.ref)
				if err != nil || got != tt.want {
					t.Fatalf("find(%q) = %+v, %v, want %+v", tt.ref, got, err, tt.want)
				}
			}
			for _, ref := range []string{"nope", "", "12345"} {
				_, err := api.find(t.Context(), s, ref)
				wantCode(t, err, kanban.CodeNotFound)
			}
		})
	}
}

// A name that reads as a ref ("none" or all digits) is invalid on create and on rename.
func TestEntityReservedNames(t *testing.T) {
	for _, api := range entityAPIs {
		t.Run(api.kind, func(t *testing.T) {
			s := newService(t)
			alpha := api.mustSave(t, s, entity{Name: "Alpha"})
			for _, name := range []string{"none", "NONE", "0", "99", " 12 "} {
				_, err := api.save(t.Context(), s, entity{Name: name})
				wantInvalidField(t, err, "name")
				_, err = api.save(t.Context(), s, entity{ID: alpha.ID, Name: name})
				wantInvalidField(t, err, "name")
			}
			api.mustSave(t, s, entity{Name: "v2"})
			api.mustSave(t, s, entity{Name: "none yet"})
		})
	}
}

func TestProjectOpenTasks(t *testing.T) {
	s := newService(t)
	mustProject(t, s, "Kanban")
	mustProject(t, s, "Empty")
	mustCreate(t, s, kanban.CreateTaskInput{Title: "a", Project: "Kanban"})
	mustCreate(t, s, kanban.CreateTaskInput{Title: "b", Project: "Kanban", Status: kanban.Backlog})
	mustCreate(t, s, kanban.CreateTaskInput{Title: "c", Project: "Kanban", Status: kanban.Done})
	mustCreate(t, s, kanban.CreateTaskInput{Title: "d"})

	projects, err := s.ListProjects(t.Context())
	if err != nil {
		t.Fatalf("ListProjects: %v", err)
	}
	counts := map[string]int{}
	for _, p := range projects {
		counts[p.Name] = p.OpenTasks
	}
	if counts["Kanban"] != 2 || counts["Empty"] != 0 || len(counts) != 2 {
		t.Fatalf("open tasks = %v, want Kanban 2, Empty 0", counts)
	}
	if p, err := s.FindProject(t.Context(), "Kanban"); err != nil || p.OpenTasks != 2 {
		t.Fatalf("FindProject open tasks = %d, %v, want 2", p.OpenTasks, err)
	}
}

func TestDeleteProjectKeepsTasks(t *testing.T) {
	s := newService(t)
	proj := mustProject(t, s, "Kanban")
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "a", Project: "Kanban"})
	if err := s.DeleteProject(t.Context(), proj.ID); err != nil {
		t.Fatalf("DeleteProject: %v", err)
	}
	got := mustGet(t, s, task.ID)
	if got.Project != nil {
		t.Fatalf("project = %+v, want nil", got.Project)
	}
	_, err := s.FindProject(t.Context(), "Kanban")
	wantCode(t, err, kanban.CodeNotFound)
}

func TestDeleteLabelRemovesFromTasks(t *testing.T) {
	s := newService(t)
	task := mustCreate(t, s, kanban.CreateTaskInput{Title: "a", Labels: []string{"keep", "drop"}})
	drop, err := s.FindLabel(t.Context(), "drop")
	if err != nil {
		t.Fatalf("FindLabel: %v", err)
	}
	if err := s.DeleteLabel(t.Context(), drop.ID); err != nil {
		t.Fatalf("DeleteLabel: %v", err)
	}
	if got := labelNames(mustGet(t, s, task.ID)); len(got) != 1 || got[0] != "keep" {
		t.Fatalf("labels = %v, want [keep]", got)
	}
}

func TestProjectDescription(t *testing.T) {
	s := newService(t)
	ctx := t.Context()
	if p := mustProject(t, s, "Plain"); p.Description != "" {
		t.Fatalf("new project description = %q, want empty", p.Description)
	}

	// The description is stored without leading and trailing space.
	desc := "Why the board exists.\nScope: tasks only."
	p, err := s.SaveProject(ctx, kanban.ProjectInput{Name: "Kanban", Description: ptr("  " + desc + "\n ")})
	if err != nil || p.Description != desc {
		t.Fatalf("SaveProject with description = %+v, %v, want %q", p, err, desc)
	}

	// A nil description keeps the stored one.
	for _, in := range []kanban.ProjectInput{{ID: p.ID, Name: "Board"}, {ID: p.ID, Color: "#000000"}} {
		got, err := s.SaveProject(ctx, in)
		if err != nil || got.Description != desc {
			t.Fatalf("SaveProject(%+v) = %+v, %v, want description kept", in, got, err)
		}
	}
	if got, err := s.FindProject(ctx, "board"); err != nil || got.Description != desc || got.Color != "#000000" {
		t.Fatalf("FindProject = %+v, %v", got, err)
	}
	projects, err := s.ListProjects(ctx)
	if err != nil || len(projects) != 2 || projects[0].Name != "Board" || projects[0].Description != desc || projects[1].Description != "" {
		t.Fatalf("ListProjects = %+v, %v", projects, err)
	}

	// An empty or blank description clears it and keeps the name.
	for _, blank := range []string{"", " \n\t "} {
		if _, err := s.SaveProject(ctx, kanban.ProjectInput{ID: p.ID, Description: ptr("x")}); err != nil {
			t.Fatalf("SaveProject: %v", err)
		}
		got, err := s.SaveProject(ctx, kanban.ProjectInput{ID: p.ID, Description: ptr(blank)})
		if err != nil || got.Description != "" || got.Name != "Board" {
			t.Fatalf("clear description with %q = %+v, %v", blank, got, err)
		}
	}
}

func TestProjectDescriptionLimit(t *testing.T) {
	s := newService(t)
	ctx := t.Context()
	p := mustProject(t, s, "Kanban")

	// The limit counts characters, not bytes.
	for _, desc := range []string{strings.Repeat("x", kanban.ProjectDescriptionMax), strings.Repeat("é", kanban.ProjectDescriptionMax)} {
		got, err := s.SaveProject(ctx, kanban.ProjectInput{ID: p.ID, Description: &desc})
		if err != nil || got.Description != desc {
			t.Fatalf("description of %d characters: %v", kanban.ProjectDescriptionMax, err)
		}
	}
	// The limit counts after trim.
	kept := strings.Repeat("é", kanban.ProjectDescriptionMax)
	if got, err := s.SaveProject(ctx, kanban.ProjectInput{ID: p.ID, Description: ptr("  " + kept + "  ")}); err != nil || got.Description != kept {
		t.Fatalf("description at the limit with spaces = %+v, %v", got, err)
	}

	long := ptr(strings.Repeat("x", kanban.ProjectDescriptionMax+1))
	for _, in := range []kanban.ProjectInput{
		{Name: "New", Description: long},
		{ID: p.ID, Name: "Renamed", Description: long},
	} {
		_, err := s.SaveProject(ctx, in)
		wantInvalidField(t, err, "description")
		wantMessage(t, err, strconv.Itoa(kanban.ProjectDescriptionMax+1), strconv.Itoa(kanban.ProjectDescriptionMax))
	}

	// The failed saves changed nothing.
	projects, err := s.ListProjects(ctx)
	if err != nil || len(projects) != 1 || projects[0].Name != "Kanban" || projects[0].Description != kept {
		t.Fatalf("projects after failed saves = %+v, %v", projects, err)
	}
}
