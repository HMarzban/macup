package main

import (
	"bufio"
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func TestSetupPromptTreatsEndOfInputAsStopNotYes(t *testing.T) {
	p := &setupPrompt{ctx: context.Background(), rd: bufio.NewReader(strings.NewReader(""))}
	var yes bool
	captureStdout(t, func() int { yes = p.ask("Install completions?", true); return 0 })
	if yes || !p.stopped {
		t.Fatalf("Ctrl+D answered the question: yes=%v stopped=%v", yes, p.stopped)
	}
}

func TestSetupPromptStopsOnCtrlCWhileWaiting(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r, w := io.Pipe()
	defer w.Close()
	p := &setupPrompt{ctx: ctx, rd: bufio.NewReader(r)}
	done := make(chan bool, 1)
	time.AfterFunc(20*time.Millisecond, cancel)
	captureStdout(t, func() int {
		go func() { done <- p.ask("Enable Touch ID?", false) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("Ctrl+C did not stop the prompt")
		}
		return 0
	})
	if !p.stopped {
		t.Error("prompt not marked stopped")
	}
}

func TestSetupPromptAsksNothingAfterAStop(t *testing.T) {
	p := &setupPrompt{ctx: context.Background(), rd: bufio.NewReader(strings.NewReader("y\n")), stopped: true}
	var yes bool
	_, out := captureStdout(t, func() int { yes = p.ask("Again?", true); return 0 })
	if yes || out != "" {
		t.Errorf("asked after stop: yes=%v out=%q", yes, out)
	}
}

func TestSetupStoppedLineSaysWhatWasDone(t *testing.T) {
	got := setupStoppedLine(map[string]bool{"starter config": true})
	want := "Setup stopped. Done: starter config. Not done: icons, completions, Touch ID, schedule."
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if got := setupStoppedLine(nil); !strings.HasPrefix(got, "Setup stopped. Done: nothing.") {
		t.Errorf("got %q", got)
	}
}
