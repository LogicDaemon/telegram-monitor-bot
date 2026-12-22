package main

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// StatusReports is the merged view of the last status and the last error
// from each source.
type StatusReports struct {
	// Statuses maps a source name to its last recorded status and time.
	Statuses map[string]StatusEntry
	// Errors maps a source name to its last recorded error and time.
	Errors map[string]ErrorEntry
}

// StatusEntry is the last status recorded by one source.
type StatusEntry struct {
	Msg  string
	Time time.Time
}

// ErrorEntry is the last error recorded by one source.
type ErrorEntry struct {
	Msg  error
	Time time.Time
}

// String renders the report as "source: message (time)" lines sorted by
// source, errors first and then statuses.
func (r *StatusReports) String() string {
	var b strings.Builder
	for source, entry := range r.Statuses {
		sep := " "
		if strings.Contains(entry.Msg, "\n") {
			sep = "\n"
		}
		fmt.Fprintf(&b, "\n%s:%s%s", source, sep, entry.Msg)
	}
	if len(r.Errors) > 0 {
		fmt.Fprintf(&b, "\n\nПоследние ошибки:\n")
		for source, entry := range r.Errors {
			fmt.Fprintf(&b, "%s: %v (%s)\n", source, entry.Msg, entry.Time.Format("02.01.2006 15:04 MST"))
		}
	}

	return b.String()
}


// StatusStore collects the last status and the last error from each producer
// source. Producers send reports through Record and RecordError; consumers
// read the merged state through Report without blocking. Each source keeps
// one status and one error.
type StatusStore struct {
	mu       sync.Mutex
	statuses map[string]StatusEntry
	errors   map[string]ErrorEntry
	ch       chan StatusReports
	done     chan struct{}
}

func NewStatusStore() *StatusStore {
	s := &StatusStore{
		statuses: make(map[string]StatusEntry),
		errors:   make(map[string]ErrorEntry),
		ch:       make(chan StatusReports),
		done:     make(chan struct{}),
	}
	go s.run()
	return s
}

// run is the single consumer that applies reports to the shared state.
func (s *StatusStore) run() {
	for {
		select {
		case report := <-s.ch:
			s.mu.Lock()
			for source, entry := range report.Statuses {
				s.statuses[source] = entry
			}
			for source, entry := range report.Errors {
				s.errors[source] = entry
			}
			s.mu.Unlock()
		case <-s.done:
			return
		}
	}
}

// RecordStatus sends a status report to the store.
func (s *StatusStore) RecordStatus(source string, msg string) {
	s.ch <- StatusReports{Statuses: map[string]StatusEntry{
		source: {Msg: msg, Time: time.Now()},
	}}
}

// RecordError sends an error report to the store.
func (s *StatusStore) RecordError(source string, err error) {
	s.ch <- StatusReports{Errors: map[string]ErrorEntry{
		source: {Msg: err, Time: time.Now()},
	}}
}

// Report returns a copy of the last status and the last error from each
// source, or nil if none were recorded.
func (s *StatusStore) Report() *StatusReports {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.statuses) == 0 && len(s.errors) == 0 {
		return nil
	}
	report := &StatusReports{}
	if len(s.statuses) > 0 {
		report.Statuses = make(map[string]StatusEntry, len(s.statuses))
		for source, entry := range s.statuses {
			report.Statuses[source] = entry
		}
	}
	if len(s.errors) > 0 {
		report.Errors = make(map[string]ErrorEntry, len(s.errors))
		for source, entry := range s.errors {
			report.Errors[source] = entry
		}
	}
	return report
}

// Stop terminates the store's consumer goroutine.
func (s *StatusStore) Stop() {
	close(s.done)
}
