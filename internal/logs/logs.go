// Package logs defines the log entry model and the sources deploy-watch reads from.
package logs

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// Entry is one error-level log line, already parsed.
type Entry struct {
	Time    time.Time `json:"time"`
	Service string    `json:"service"`
	Level   string    `json:"level"`
	Message string    `json:"message"`
	// Stack is the raw stack trace, if the line carried one.
	Stack string `json:"stack,omitempty"`
	// UserID identifies the affected end user, when the app logs one.
	UserID string `json:"user_id,omitempty"`
	// Version is the build that emitted the line, when the app logs one.
	Version string `json:"version,omitempty"`
}

// Source returns error entries for a service in the half-open window [from, to).
type Source interface {
	Query(ctx context.Context, service string, from, to time.Time) ([]Entry, error)
}

// ParseLine turns one raw log line into an Entry. JSON lines are read field by
// field; anything else is kept whole as the message.
func ParseLine(line string, ts time.Time, service string) Entry {
	e := Entry{Time: ts, Service: service, Level: "error", Message: strings.TrimSpace(line)}
	var m map[string]any
	if err := json.Unmarshal([]byte(line), &m); err != nil {
		return e
	}
	str := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := m[k].(string); ok && v != "" {
				return v
			}
		}
		return ""
	}
	if v := str("msg", "message", "error", "err"); v != "" {
		e.Message = v
	}
	if v := str("level", "lvl", "severity"); v != "" {
		e.Level = strings.ToLower(v)
	}
	e.Stack = str("stack", "stacktrace", "stack_trace", "trace")
	e.UserID = str("user_id", "userId", "uid", "customer_id")
	e.Version = str("version", "app_version", "build")
	if v := str("service", "app"); v != "" {
		e.Service = v
	}
	if v := str("time", "ts", "timestamp"); v != "" {
		if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
			e.Time = t
		}
	}
	return e
}

// IsError reports whether a level counts as an error worth tracking.
func IsError(level string) bool {
	switch strings.ToLower(level) {
	case "error", "err", "fatal", "panic", "critical", "crit", "emergency", "alert":
		return true
	}
	return false
}
