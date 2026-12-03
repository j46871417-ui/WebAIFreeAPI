package portable

import (
	"fmt"
	"sync"
	"time"

	"webaifree.local/v2/internal/security"
)

const maxEventEntries = 500

// EventEntry represents a redacted diagnostic log line.
type EventEntry struct {
	Time    string `json:"time"`
	Level   string `json:"level"`
	Scope   string `json:"scope"`
	Message string `json:"message"`
}

// EventLog is a bounded, thread-safe ring buffer of redacted log events.
type EventLog struct {
	mu      sync.Mutex
	entries []EventEntry
}

// NewEventLog creates a new bounded event log.
func NewEventLog() *EventLog {
	return &EventLog{entries: make([]EventEntry, 0, 64)}
}

// Add records a redacted log event.
func (l *EventLog) Add(level, scope, message string) {
	if l == nil {
		return
	}
	entry := EventEntry{
		Time:    time.Now().Format("15:04:05"),
		Level:   level,
		Scope:   scope,
		Message: security.Redact(message),
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.entries) >= maxEventEntries {
		copy(l.entries, l.entries[1:])
		l.entries[len(l.entries)-1] = entry
		return
	}
	l.entries = append(l.entries, entry)
}

// Infof logs a formatted info event.
func (l *EventLog) Infof(scope, format string, args ...any) {
	l.Add("INFO", scope, fmt.Sprintf(format, args...))
}

// Warnf logs a formatted warning event.
func (l *EventLog) Warnf(scope, format string, args ...any) {
	l.Add("WARN", scope, fmt.Sprintf(format, args...))
}

// Errorf logs a formatted error event.
func (l *EventLog) Errorf(scope, format string, args ...any) {
	l.Add("ERROR", scope, fmt.Sprintf(format, args...))
}

// List returns a snapshot copy of all recorded events.
func (l *EventLog) List() []EventEntry {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]EventEntry, len(l.entries))
	copy(out, l.entries)
	return out
}
