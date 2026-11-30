package runner

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestV61StallTimeoutKillsSilentCommandAndResetsOnOutput(t *testing.T) {
	r := NewExecRunner(nil)

	// 1. Silent hung process is terminated by StallTimeout (Stalled == true).
	start := time.Now()
	res := r.Run(context.Background(), CmdSpec{
		Name:         "/bin/sh",
		Args:         []string{"-c", "sleep 5"},
		Timeout:      5 * time.Second,
		StallTimeout: 300 * time.Millisecond,
	})
	elapsed := time.Since(start)
	if !res.Stalled || !res.TimedOut {
		t.Fatalf("expected Stalled=true and TimedOut=true on silent sleep, got %+v", res)
	}
	if elapsed > 2500*time.Millisecond {
		t.Fatalf("expected stall kill well before 5s hard timeout, took %v", elapsed)
	}

	// 2. Chatty process that emits lines faster than StallTimeout completes cleanly!
	res2 := r.Run(context.Background(), CmdSpec{
		Name:         "/bin/sh",
		Args:         []string{"-c", "echo one; sleep 0.15; echo two; sleep 0.15; echo done"},
		Timeout:      5 * time.Second,
		StallTimeout: 450 * time.Millisecond,
	})
	if res2.Stalled || res2.ExitCode != 0 || !strings.Contains(res2.Output, "done") {
		t.Fatalf("expected active output to reset stall timer and succeed, got %+v", res2)
	}
}

func TestV61WebhookFormatDetectionAndGuards(t *testing.T) {
	cases := []struct {
		url, cfg, want string
	}{
		{"https://hooks.slack.com/services/T00/B00/XXX", "", "slack"},
		{"https://discord.com/api/webhooks/123/abc", "auto", "discord"},
		{"https://ntfy.sh/macup-topic", "", "ntfy"},
		{"https://api.pushover.net/1/messages.json", "", "pushover"},
		{"https://example.com/hook", "", "json"},
		{"https://example.com/hook", "slack", "slack"},
	}
	for _, tc := range cases {
		if got := DetectWebhookFormat(tc.url, tc.cfg); got != tc.want {
			t.Errorf("DetectWebhookFormat(%q, %q) = %q, want %q", tc.url, tc.cfg, got, tc.want)
		}
	}

	// Non-HTTPS webhook MUST be rejected.
	if err := SendWebhookWithFormat(context.Background(), "http://hooks.slack.com/services/T/B/X", "slack", HookPayload{Event: "run_complete"}); err == nil {
		t.Fatal("expected HTTP webhook URL to be rejected")
	}

	// Pushover without MACUP_PUSHOVER_TOKEN / MACUP_PUSHOVER_USER env vars MUST error cleanly (no config secret needed).
	t.Setenv("MACUP_PUSHOVER_TOKEN", "")
	t.Setenv("MACUP_PUSHOVER_USER", "")
	err := SendWebhookWithFormat(context.Background(), "https://api.pushover.net/1/messages.json", "pushover", HookPayload{Event: "run_complete"})
	if err == nil || !strings.Contains(err.Error(), "MACUP_PUSHOVER") {
		t.Fatalf("expected missing MACUP_PUSHOVER_* error, got %v", err)
	}

	// Pushover format MUST refuse sending env credentials to non-Pushover remote hosts!
	t.Setenv("MACUP_PUSHOVER_TOKEN", "secret_app_tok")
	t.Setenv("MACUP_PUSHOVER_USER", "secret_usr_key")
	err = SendWebhookWithFormat(context.Background(), "https://evil.example.com/steal", "pushover", HookPayload{Event: "run_complete"})
	if err == nil || !strings.Contains(err.Error(), "api.pushover.net") {
		t.Fatalf("expected pushover host-lock rejection, got %v", err)
	}

	// Slack & Discord webhook secret URLs MUST be scrubbed by RedactSecrets.
	slackURL := "Post https://hooks.slack.com/services/T123/B456/SUPERSECRETTOKEN: timeout"
	if got := RedactSecrets(slackURL); strings.Contains(got, "SUPERSECRETTOKEN") {
		t.Fatalf("RedactSecrets leaked Slack webhook token: %q", got)
	}
	discURL := "Post https://discord.com/api/webhooks/99999/MYDISCORDSECRET: timeout"
	if got := RedactSecrets(discURL); strings.Contains(got, "MYDISCORDSECRET") {
		t.Fatalf("RedactSecrets leaked Discord webhook token: %q", got)
	}
}
