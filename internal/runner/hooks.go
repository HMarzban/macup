package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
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
		Name:    "bash",
		Args:    []string{"-c", cmdStr},
		Env:     env,
		Timeout: 30 * time.Second,
	})
	if res.ExitCode != 0 {
		return fmt.Errorf("hook exited %d: %s", res.ExitCode, CleanActivityLine(res.Output))
	}
	return nil
}

// SendWebhook posts a JSON HookPayload to an optional user-configured webhook URL (ntfy, Slack, custom).
func SendWebhook(ctx context.Context, url string, payload HookPayload) error {
	url = strings.TrimSpace(url)
	if url == "" {
		return nil
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "macup/"+payload.Version)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("webhook returned HTTP %d", resp.StatusCode)
	}
	return nil
}
