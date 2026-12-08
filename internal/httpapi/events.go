package httpapi

import (
	"fmt"
	"io"
	"net/http"
	"time"
)

// events streams change events until the client leaves or the server closes.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	sub, err := s.waiter.Register()
	if err != nil {
		s.fail(w, r, err)
		return
	}
	defer sub.Unregister()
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
		case <-sub.Done():
			return
		case <-sub.C():
			msg = fmt.Sprintf("event: change\ndata: {\"rev\": %d}\n\n", s.waiter.Rev())
		case <-keepalive.C:
			msg = ": keepalive\n\n"
		}
		if !send(msg) {
			return
		}
	}
}
