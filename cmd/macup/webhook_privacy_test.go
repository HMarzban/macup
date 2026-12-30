package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

// The home folder holds the account name. A webhook leaves the Mac, so it gets
// "~"; a local hook keeps the real path so scripts can open the log.
func TestWebhookHidesHomeFolder(t *testing.T) {
	home := evalTempDir(t)
	t.Setenv("HOME", home)
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body = string(b)
	}))
	defer srv.Close()

	seen := filepath.Join(home, "seen")
	cfg := config.Default()
	cfg.Hooks.WebhookURL = srv.URL
	cfg.Hooks.WebhookFormat = "json"
	cfg.Hooks.PostRun = `printf %s "$MACUP_LOG" > ` + runner.ShellQuote(seen)
	logPath := filepath.Join(home, "Library", "Logs", "macup", "run.log")
	rec := &state.RunRecord{
		Version: "6.5.0", Result: "failed", LogPath: logPath,
		Warnings: []string{"skipped " + home + "/tools/a"},
		Failures: []string{"cannot write " + home + "/.npmrc", "HOME is " + home},
	}

	runPostHooks(context.Background(), cfg, runner.NewExecRunner([]string{"PATH=/usr/bin:/bin"}), rec)

	if body == "" {
		t.Fatal("no webhook was sent")
	}
	if strings.Contains(body, home) {
		t.Errorf("webhook body still has the home folder: %s", body)
	}
	for _, want := range []string{`"log_path":"~/Library/Logs/macup/run.log"`, "cannot write ~/.npmrc", "skipped ~/tools/a", "HOME is ~"} {
		if !strings.Contains(body, want) {
			t.Errorf("webhook body is missing %q: %s", want, body)
		}
	}
	got, err := os.ReadFile(seen)
	if err != nil || string(got) != logPath {
		t.Errorf("post_run MACUP_LOG = %q (%v), want the full path", got, err)
	}
	if rec.Failures[0] != "cannot write "+home+"/.npmrc" {
		t.Errorf("the run record changed: %q", rec.Failures[0])
	}
}
