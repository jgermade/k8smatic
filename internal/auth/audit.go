package auth

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Event is one entry of the audit log.
type Event struct {
	Time   time.Time `json:"time"`
	Actor  string    `json:"actor,omitempty"`
	Action string    `json:"action"`
	Target string    `json:"target,omitempty"`
	Detail string    `json:"detail,omitempty"`
}

// Auditor records events. Recording must not fail the operation.
type Auditor interface {
	Record(Event)
}

// NopAuditor discards events.
type NopAuditor struct{}

func (NopAuditor) Record(Event) {}

// FileAuditor appends events as JSON lines to a 0600 file.
type FileAuditor struct {
	Path string
	// OnError is told about write failures (e.g. to log them).
	OnError func(error)
	mu      sync.Mutex
}

func (a *FileAuditor) Record(e Event) {
	a.mu.Lock()
	defer a.mu.Unlock()
	line, _ := json.Marshal(e)
	err := os.MkdirAll(filepath.Dir(a.Path), 0o700)
	if err == nil {
		var f *os.File
		f, err = os.OpenFile(a.Path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err == nil {
			_, err = f.Write(append(line, '\n'))
			if cerr := f.Close(); err == nil {
				err = cerr
			}
		}
	}
	if err != nil && a.OnError != nil {
		a.OnError(err)
	}
}

// Record adds an event to the service's audit log, for actions taken outside
// the service (cluster actions from the web UI).
func (s *Service) Record(e Event) {
	if e.Time.IsZero() {
		e.Time = s.now()
	}
	s.audit.Record(e)
}
