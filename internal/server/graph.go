package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"time"

	"k8s.io/client-go/rest"

	"github.com/jgermade/k8smatic/internal/auth"
)

// GraphHeartbeat is how often the graph stream re-checks the session and
// writes a keep-alive comment.
var GraphHeartbeat = 15 * time.Second

// graphEvents streams the resource graph as server-sent events:
//
//	event: graph   data: a graph.Graph, the whole snapshot each time
//	event: error   data: {"error": "..."}; the stream ends after it
//	event: end     the session ended or the user's role changed; the
//	               client reloads its state instead of reconnecting
//
// EventSource reconnects by itself after a dropped connection or an error.
func (s *Server) graphEvents(w http.ResponseWriter, r *http.Request, u auth.User) {
	if s.opts.Cluster == nil {
		writeError(w, http.StatusServiceUnavailable, "no cluster configured")
		return
	}
	as := Impersonation(u)
	updates, err := s.opts.Cluster.Graph(r.Context(), as)
	if err != nil {
		s.opts.Logger.Warn("graph subscription failed", "user", u.Email, "err", err)
		writeError(w, http.StatusBadGateway, "cluster request failed: "+err.Error())
		return
	}
	cookie, _ := r.Cookie(SessionCookie) // signedIn checked it

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	send := func(event string, data any) bool {
		b, err := json.Marshal(data)
		if err != nil {
			return false
		}
		if _, err := w.Write([]byte("event: " + event + "\ndata: " + string(b) + "\n\n")); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	// Reconnect after 3 s rather than the browser's default.
	if _, err := w.Write([]byte("retry: 3000\n\n")); err != nil || rc.Flush() != nil {
		return
	}

	tick := time.NewTicker(GraphHeartbeat)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case up, ok := <-updates:
			if !ok {
				return
			}
			if up.Err != nil {
				send("error", map[string]string{"error": "cluster watch failed: " + up.Err.Error()})
				return
			}
			if !send("graph", up.Graph) {
				return
			}
		case <-tick.C:
			now, ok := s.opts.Auth.Peek(cookie.Value)
			if !ok || !sameIdentity(Impersonation(now), as) {
				send("end", map[string]string{})
				return
			}
			if _, err := w.Write([]byte(": keep-alive\n\n")); err != nil || rc.Flush() != nil {
				return
			}
		}
	}
}

func sameIdentity(a, b rest.ImpersonationConfig) bool {
	return a.UserName == b.UserName && slices.Equal(a.Groups, b.Groups)
}
