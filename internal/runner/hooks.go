package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// HookPayload carries structured run metrics to post_run / on_failure hooks and webhooks.
type HookPayload struct {
	Event       string   `json:"event"`
	Version     string   `json:"version"`
	Host        string   `json:"host"`
	Result      string   `json:"result"`
	DurationSec int      `json:"duration_secs"`
	Changes     int      `json:"total_changes"`
	Warnings    []string `json:"warnings,omitempty"`
	Failures    []string `json:"failures,omitempty"`
	LogPath     string   `json:"log_path,omitempty"`
}

// RunShellHook executes a user-configured lifecycle shell hook with structured MACUP_* env vars.
func RunShellHook(ctx context.Context, r Runner, cmdStr string, payload HookPayload) error {
	cmdStr = strings.TrimSpace(cmdStr)
	if cmdStr == "" {
		return nil
	}
	env := []string{
		"MACUP_EVENT=" + payload.Event,
		"MACUP_VERSION=" + payload.Version,
		"MACUP_HOST=" + payload.Host,
		"MACUP_RESULT=" + payload.Result,
		fmt.Sprintf("MACUP_DURATION=%d", payload.DurationSec),
		fmt.Sprintf("MACUP_CHANGES=%d", payload.Changes),
		fmt.Sprintf("MACUP_WARNINGS=%d", len(payload.Warnings)),
		fmt.Sprintf("MACUP_FAILURES=%d", len(payload.Failures)),
		"MACUP_LOG=" + payload.LogPath,
	}
	res := r.Run(ctx, CmdSpec{
		Name:    "/bin/bash",
		Args:    []string{"-c", cmdStr},
		Env:     env,
		Timeout: 30 * time.Second,
	})
	if res.ExitCode != 0 {
		return fmt.Errorf("hook exited %d: %s", res.ExitCode, RedactSecrets(CleanActivityLine(res.Output)))
	}
	return nil
}

// SendWebhook posts a JSON HookPayload to an optional user-configured webhook URL (ntfy, Slack, custom).
// Enforces HTTPS (allowing HTTP only for local loopback dev receivers) and disables redirects to prevent SSRF.
func SendWebhook(ctx context.Context, rawURL string, payload HookPayload) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" {
		return fmt.Errorf("invalid webhook URL")
	}
	scheme := strings.ToLower(parsed.Scheme)
	host := strings.ToLower(parsed.Hostname())
	isLoopback := host == "localhost" || host == "127.0.0.1" || host == "::1"
	if scheme != "https" && !(scheme == "http" && isLoopback) {
		return fmt.Errorf("webhook URL must use https:// (got %q)", parsed.Scheme)
	}

	safe := payload
	if len(payload.Warnings) > 0 {
		safe.Warnings = make([]string, len(payload.Warnings))
		for i, w := range payload.Warnings {
			safe.Warnings[i] = RedactSecrets(w)
		}
	}
	if len(payload.Failures) > 0 {
		safe.Failures = make([]string, len(payload.Failures))
		for i, f := range payload.Failures {
			safe.Failures[i] = RedactSecrets(f)
		}
	}

	body, err := json.Marshal(safe)
	if err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, parsed.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "macup/"+payload.Version)
	client := &http.Client{
		Timeout: 6 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
	}
	return nil
}
