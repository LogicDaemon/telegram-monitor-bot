package main

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestRedactSecrets(t *testing.T) {
	msg := `Post "https://api.telegram.org/bot822222227:AAEI-Damw-zzzzzzzzzzzzzzzzzz/editMessageText": read tcp 192.168.38.92:44892->149.154.166.110:443: read: connection reset by peer`
	want := `Post "https://api.telegram.org": read tcp 192.168.38.92:44892->149.154.166.110:443: read: connection reset by peer`
	if got := redactTelegramSecrets(errors.New(msg)).Error(); got != want {
		t.Errorf("redactSecrets() = %q, want %q", got, want)
	}
}

func TestReportRedactsTelegramToken(t *testing.T) {
	store := NewStatusStore()
	defer store.Stop()

	store.RecordError("telegram", redactTelegramSecrets(errors.New(`Post "https://api.telegram.org/bot123:SECRET-token/sendMessage": dial tcp: i/o timeout`)))

	var report *StatusReports
	for i := 0; i < 100; i++ {
		report = store.Report()
		if report != nil && len(report.Errors) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if report == nil {
		t.Fatal("no report recorded")
	}
	out := report.String()
	if strings.Contains(out, "SECRET-token") {
		t.Errorf("report leaks token: %q", out)
	}
	if !strings.Contains(out, "https://api.telegram.org") {
		t.Errorf("report lost host: %q", out)
	}
	if !strings.Contains(out, "dial tcp: i/o timeout") {
		t.Errorf("report lost error text: %q", out)
	}
}
