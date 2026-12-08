package httpapi

import (
	"encoding/json"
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
			msg = s.changeMessage(r)
		case <-keepalive.C:
			msg = ": keepalive\n\n"
		}
		if !send(msg) {
			return
		}
	}
}

// changeData is the data of a change event. Epoch and Head come from the
// event log, read after the change. They are absent if that read fails.
type changeData struct {
	Rev   int64  `json:"rev"`
	Epoch string `json:"epoch,omitempty"`
	Head  *int64 `json:"head,omitempty"`
}

// changeMessage returns the SSE change event for the current state.
func (s *Server) changeMessage(r *http.Request) string {
	data := changeData{Rev: s.waiter.Rev()}
	epoch, head, err := s.svc.EventHead(r.Context())
	if err != nil {
		s.log.Warn("read event head", "err", err)
	} else {
		data.Epoch, data.Head = epoch, &head
	}
	b, _ := json.Marshal(data) // A struct of plain fields always encodes.
	return fmt.Sprintf("event: change\ndata: %s\n\n", b)
}
