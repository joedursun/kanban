package kanban_test

import (
	"testing"

	"github.com/joedursun/kanban/internal/kanban"
)

func TestTaskKey(t *testing.T) {
	if kanban.KeyPrefix != "K" {
		t.Fatalf("KeyPrefix = %q, want K", kanban.KeyPrefix)
	}
	if got := kanban.TaskKey(12); got != "K-12" {
		t.Fatalf("TaskKey(12) = %q, want K-12", got)
	}
}

func TestParseTaskRef(t *testing.T) {
	valid := []struct {
		ref  string
		want int64
	}{
		{"K-12", 12},
		{"k-12", 12},
		{"12", 12},
		{"K-1", 1},
		{"1", 1},
	}
	for _, tt := range valid {
		t.Run(tt.ref, func(t *testing.T) {
			got, err := kanban.ParseTaskRef(tt.ref)
			if err != nil || got != tt.want {
				t.Fatalf("ParseTaskRef(%q) = %d, %v, want %d", tt.ref, got, err, tt.want)
			}
		})
	}

	for _, ref := range []string{"", "K-", "X-12", "0", "-3", "K-0", "K--3", "K-abc", "12a", "K12", "1.5"} {
		t.Run("invalid "+ref, func(t *testing.T) {
			_, err := kanban.ParseTaskRef(ref)
			wantCode(t, err, kanban.CodeInvalid)
		})
	}
}
