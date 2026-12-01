package httpapi

import (
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

// hub sends a change to every subscriber each time the database changes.
type hub struct {
	mu   sync.Mutex
	rev  int64
	subs map[chan int64]struct{}
	done chan struct{} // closed by stop
	once sync.Once
	stop func()
}

func newHub(changes <-chan struct{}, cancel func()) *hub {
	h := &hub{subs: map[chan int64]struct{}{}, done: make(chan struct{})}
	h.stop = func() { h.once.Do(func() { cancel(); close(h.done) }) }
	go func() {
		for range changes {
			h.mu.Lock()
			h.rev++
			for sub := range h.subs {
				// Keep only the newest rev. The hub is the only sender, so the send cannot block.
				select {
				case <-sub:
				default:
				}
				sub <- h.rev
			}
			h.mu.Unlock()
		}
	}()
	return h
}

func (h *hub) subscribe() chan int64 {
	sub := make(chan int64, 1)
	h.mu.Lock()
	h.subs[sub] = struct{}{}
	h.mu.Unlock()
	return sub
}

func (h *hub) unsubscribe(sub chan int64) {
	h.mu.Lock()
	delete(h.subs, sub)
	h.mu.Unlock()
}

// events streams change events until the client leaves or the server closes.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	sub := s.hub.subscribe()
	defer s.hub.unsubscribe(sub)
	rc := http.NewResponseController(w)
	send := func(msg string) bool {
		if _, err := io.WriteString(w, msg); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	if !send(": ok\n\n") {
		return
	}
	keepalive := time.NewTicker(s.keepalive)
	defer keepalive.Stop()
	for {
		var msg string
		select {
		case <-r.Context().Done():
			return
		case <-s.hub.done:
			return
		case rev := <-sub:
			msg = fmt.Sprintf("event: change\ndata: {\"rev\": %d}\n\n", rev)
		case <-keepalive.C:
			msg = ": keepalive\n\n"
		}
		if !send(msg) {
			return
		}
	}
}
