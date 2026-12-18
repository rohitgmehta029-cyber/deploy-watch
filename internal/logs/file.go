package logs

import (
	"bufio"
	"context"
	"os"
	"time"
)

// File reads JSON-lines logs from a file. Useful for replaying an incident or
// for teams that ship logs somewhere other than Loki.
type File struct {
	Path string
}

func (f *File) Query(_ context.Context, service string, from, to time.Time) ([]Entry, error) {
	fh, err := os.Open(f.Path)
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	var out []Entry
	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		e := ParseLine(sc.Text(), time.Time{}, service)
		if e.Time.IsZero() || e.Service != service || !IsError(e.Level) {
			continue
		}
		if !e.Time.Before(from) && e.Time.Before(to) {
			out = append(out, e)
		}
	}
	return out, sc.Err()
}

// Static serves a fixed slice of entries. Tests and the demo use it.
type Static struct {
	Entries []Entry
}

func (s *Static) Query(_ context.Context, service string, from, to time.Time) ([]Entry, error) {
	var out []Entry
	for _, e := range s.Entries {
		if e.Service == service && !e.Time.Before(from) && e.Time.Before(to) {
			out = append(out, e)
		}
	}
	return out, nil
}
