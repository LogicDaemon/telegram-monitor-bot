package main

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// ErrorReport is the merged view of the last error from each source.
type ErrorReport struct {
	// Entries maps a source name to its last recorded error and time.
	Entries map[string]ErrorEntry
}

// ErrorEntry is the last error recorded by one source.
type ErrorEntry struct {
	Err  error
	Time time.Time
}

// String renders the report as "source: error (time)" lines sorted by source.
func (r *ErrorReport) String() string {
	sources := make([]string, 0, len(r.Entries))
	for source := range r.Entries {
		sources = append(sources, source)
	}
	sort.Strings(sources)

	var b strings.Builder
	for i, source := range sources {
		entry := r.Entries[source]
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "%s: %v (%s)", source, entry.Err, entry.Time.Format("02.01.2006 15:04 MST"))
	}
	return b.String()
}

// ErrorStore collects the last error from each producer source. Producers
// send reports through Record; consumers read the merged state through
// Report without blocking.
type ErrorStore struct {
	mu      sync.Mutex
	entries map[string]ErrorEntry
	ch      chan ErrorReport
	done    chan struct{}
}

func NewErrorStore() *ErrorStore {
	s := &ErrorStore{
		entries: make(map[string]ErrorEntry),
		ch:      make(chan ErrorReport),
		done:    make(chan struct{}),
	}
	go s.run()
	return s
}

// run is the single consumer that applies reports to the shared state.
func (s *ErrorStore) run() {
	for {
		select {
		case report := <-s.ch:
			s.mu.Lock()
			for source, entry := range report.Entries {
				s.entries[source] = entry
			}
			s.mu.Unlock()
		case <-s.done:
			return
		}
	}
}

// Record sends an error report to the store.
func (s *ErrorStore) Record(source string, err error) {
	s.ch <- ErrorReport{Entries: map[string]ErrorEntry{
		source: {Err: err, Time: time.Now()},
	}}
}

// Report returns a copy of the last error from each source, or nil if none
// were recorded.
func (s *ErrorStore) Report() *ErrorReport {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.entries) == 0 {
		return nil
	}
	entries := make(map[string]ErrorEntry, len(s.entries))
	for source, entry := range s.entries {
		entries[source] = entry
	}
	return &ErrorReport{Entries: entries}
}

// Stop terminates the store's consumer goroutine.
func (s *ErrorStore) Stop() {
	close(s.done)
}
