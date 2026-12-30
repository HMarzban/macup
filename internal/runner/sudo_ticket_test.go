package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeSudoLogging(t *testing.T) (bin string, calls func() []string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	bin = filepath.Join(dir, "sudo")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$*\" >> '"+log+"'\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, func() []string {
		data, _ := os.ReadFile(log)
		return strings.FieldsFunc(string(data), func(r rune) bool { return r == '\n' })
	}
}

func TestStopDropsTheTicketARunUsed(t *testing.T) {
	bin, calls := fakeSudoLogging(t)
	s := NewSudoManager(t.TempDir(), false, false, true)
	s.SetExecPathForTesting(bin)

	s.StartKeepalive(context.Background()) // ticket already warm
	if !s.Holding() {
		t.Fatal("want the manager to hold the ticket")
	}
	s.Stop()
	s.Stop()

	var revoked int
	for _, c := range calls() {
		if c == "-k" {
			revoked++
		}
	}
	if revoked != 1 {
		t.Errorf("sudo -k ran %d times, want once (calls: %v)", revoked, calls())
	}
}

func TestStopLeavesAnUnusedTicketAlone(t *testing.T) {
	bin, calls := fakeSudoLogging(t)
	s := NewSudoManager(t.TempDir(), false, false, true)
	s.SetExecPathForTesting(bin)
	s.Stop()
	if got := calls(); len(got) != 0 {
		t.Errorf("a run that needed no sudo must not touch it, ran: %v", got)
	}
}
