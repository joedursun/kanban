package httpapi_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joedursun/kanban/internal/httpapi"
	"github.com/joedursun/kanban/internal/kanban"
)

const eventDeadline = 5 * time.Second

// sseEvent is one event or one comment line from the stream.
type sseEvent struct {
	comment string
	event   string
	data    string
}

// subscribe connects to /api/events and returns a channel of events.
// The channel closes when the stream ends.
func (e *env) subscribe() <-chan sseEvent {
	t := e.t
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	req, err := http.NewRequestWithContext(ctx, "GET", e.url+"/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		cancel()
		t.Fatalf("GET /api/events: %v", err)
	}
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		resp.Body.Close()
		cancel()
		t.Fatalf("GET /api/events: status %d, content type %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	ch := make(chan sseEvent, 64)
	var wg sync.WaitGroup
	wg.Go(func() {
		defer close(ch)
		sc := bufio.NewScanner(resp.Body)
		var ev sseEvent
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, ":"):
				ch <- sseEvent{comment: strings.TrimSpace(line[1:])}
			case strings.HasPrefix(line, "event:"):
				ev.event = strings.TrimSpace(line[len("event:"):])
			case strings.HasPrefix(line, "data:"):
				ev.data = strings.TrimSpace(line[len("data:"):])
			case line == "" && (ev.event != "" || ev.data != ""):
				ch <- ev
				ev = sseEvent{}
			}
		}
	})
	t.Cleanup(func() {
		cancel()
		resp.Body.Close()
		for range ch {
		}
		wg.Wait()
	})
	return ch
}

// nextChange waits for the next change event and returns its rev.
func nextChange(t *testing.T, ch <-chan sseEvent) int64 {
	t.Helper()
	return *nextChangeData(t, ch).Rev
}

// changeData is the data of a change event.
type changeData struct {
	Rev   *int64 `json:"rev"`
	Epoch string `json:"epoch"`
	Head  *int64 `json:"head"`
}

// nextChangeData waits for the next change event and returns its data.
func nextChangeData(t *testing.T, ch <-chan sseEvent) changeData {
	t.Helper()
	deadline := time.After(eventDeadline)
	for {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatal("stream ended before a change event")
			}
			if ev.event != "change" {
				continue
			}
			var data changeData
			if err := json.Unmarshal([]byte(ev.data), &data); err != nil || data.Rev == nil {
				t.Fatalf("change data = %q, want {\"rev\": n}", ev.data)
			}
			return data
		case <-deadline:
			t.Fatal("no change event before the deadline")
		}
	}
}

func TestEventsAfterRESTWrite(t *testing.T) {
	e := newEnv(t)
	ch := e.subscribe()

	e.do("POST", "/api/tasks", map[string]any{"title": "one"}).want(t, 201)
	first := nextChange(t, ch)

	e.do("POST", "/api/tasks", map[string]any{"title": "two"}).want(t, 201)
	second := nextChange(t, ch)
	if second <= first {
		t.Fatalf("rev did not grow: %d then %d", first, second)
	}
}

func TestEventsAfterNoteWrite(t *testing.T) {
	e := newEnv(t)
	ch := e.subscribe()

	e.do("POST", "/api/projects", map[string]any{"name": "Kanban"}).want(t, 201)
	first := nextChange(t, ch)

	e.do("POST", "/api/projects/1/notes", map[string]any{"title": "fact"}).want(t, 201)
	second := nextChange(t, ch)
	if second <= first {
		t.Fatalf("rev did not grow: %d then %d", first, second)
	}
}

func TestEventsAfterWriteByOtherService(t *testing.T) {
	e := newEnv(t)
	ch := e.subscribe()

	// A second Service on the same file stands in for the CLI.
	other := openService(t, e.path)
	if _, err := other.CreateTask(t.Context(), kanban.CreateTaskInput{Title: "from cli"}); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	nextChange(t, ch)
}

func TestEventsKeepalive(t *testing.T) {
	e := newEnvWith(t, httpapi.Options{Keepalive: 20 * time.Millisecond})
	ch := e.subscribe()

	// The first comment is sent on connect. The second one is a keepalive.
	comments := 0
	deadline := time.After(eventDeadline)
	for comments < 2 {
		select {
		case ev, ok := <-ch:
			if !ok {
				t.Fatal("stream ended")
			}
			if ev.event == "" {
				comments++
			}
		case <-deadline:
			t.Fatalf("got %d comment lines, want 2", comments)
		}
	}
}

func TestCloseEndsStreams(t *testing.T) {
	e := newEnv(t)
	ch := e.subscribe()
	e.api.Close()

	deadline := time.After(eventDeadline)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("stream did not end after Close")
		}
	}
}
