package kanban

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

// cutText cuts at 1000 runes, not bytes, and sets the flag only when it cuts.
func TestCutText(t *testing.T) {
	long := strings.Repeat("é", maxEventText+1)
	tests := []struct {
		name, in, want string
		cut            bool
	}{
		{"empty", "", "", false},
		{"at limit in multibyte runes", long[:2*maxEventText], long[:2*maxEventText], false},
		{"one rune over", long, long[:2*maxEventText], true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := payload{}
			cutText(p, "body", tt.in)
			if p["body"] != tt.want {
				t.Fatalf("body has %d runes, want %d", len([]rune(p["body"].(string))), len([]rune(tt.want)))
			}
			if _, ok := p["body_truncated"]; ok != tt.cut {
				t.Fatalf("body_truncated set = %v, want %v", ok, tt.cut)
			}
			if tt.cut && p["body_truncated"] != true {
				t.Fatalf("body_truncated = %v, want true", p["body_truncated"])
			}
		})
	}
}

// cutList cuts at 200 entries, sets the flag only when it cuts, and gives [] for nil.
func TestCutList(t *testing.T) {
	ids := make([]int64, maxEventList+1)
	for i := range ids {
		ids[i] = int64(i)
	}
	p := payload{}
	cutList(p, "task_ids", ids)
	cutList(p, "at_limit", ids[:maxEventList])
	cutList(p, "none", []string(nil))
	if got := p["task_ids"].([]int64); !reflect.DeepEqual(got, ids[:maxEventList]) {
		t.Fatalf("task_ids has %d entries, want %d", len(got), maxEventList)
	}
	if p["task_ids_truncated"] != true {
		t.Fatalf("task_ids_truncated = %v, want true", p["task_ids_truncated"])
	}
	if _, ok := p["at_limit_truncated"]; ok {
		t.Fatal("at_limit_truncated set for a list at the limit")
	}
	b, err := json.Marshal(p["none"])
	if err != nil || string(b) != "[]" {
		t.Fatalf("nil list marshals to %s, %v, want []", b, err)
	}
}

// Event marshals with the field names of the design. Null fields stay in the output.
func TestEventJSON(t *testing.T) {
	e := Event{
		Seq: 1046, EventID: "7f3a9c1e.1046", Name: EventTaskMoved,
		Timestamp: time.Date(2026, 12, 7, 15, 4, 5, 0, time.UTC), Tx: 1046,
		Actor:     AgentActor("worker-k31"),
		Task:      &EventTask{ID: 31, Key: "K-31", Title: "Use the new search API"},
		ProjectID: new(int64(2)),
		Data:      json.RawMessage(`{}`),
	}
	b, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"seq":1046,"event_id":"7f3a9c1e.1046","name":"task.moved","timestamp":"2026-12-07T15:04:05Z","tx":1046,` +
		`"actor":{"kind":"agent","name":"worker-k31"},"task":{"id":31,"key":"K-31","title":"Use the new search API"},` +
		`"project_id":2,"prev_project_id":null,"data":{}}`
	if string(b) != want {
		t.Fatalf("Event JSON =\n%s\nwant\n%s", b, want)
	}
}
