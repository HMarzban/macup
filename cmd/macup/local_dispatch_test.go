package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

func runLocalCLI(t *testing.T, want int, args ...string) string {
	t.Helper()
	prefs := ui.ActiveUIPrefs()
	defer ui.SetUIPrefs(prefs)
	code, out := captureStdout(t, func() int { return runMain(args) })
	if code != want {
		t.Fatalf("macup %v returned %d, want %d: %q", args, code, want, out)
	}
	if slices.Contains(args, "--plain") {
		assertPure7BitASCII(t, strings.Join(args, " "), out)
	}
	if code == 0 && slices.Contains(args, "--json") && !json.Valid([]byte(out)) {
		t.Fatalf("macup %v returned invalid JSON: %q", args, out)
	}
	return out
}

func TestConfigRecoveryUsesSelectedFileAndValidatesPolicy(t *testing.T) {
	home := isolatedCLIHome(t)
	path := filepath.Join(home, "test profile.toml")
	t.Setenv("MACUP_CONFIG", "~/test profile.toml")
	if err := os.WriteFile(path, []byte("bad = ["), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := runLocalCLI(t, 0, "config", "path"); out != path+"\n" {
		t.Errorf("wrong recovery path: %q", out)
	}
	editor := filepath.Join(home, "test-editor")
	if err := os.WriteFile(editor, []byte(`#!/bin/sh
[ "$#" = 1 ] && [ "$1" = "$HOME/test profile.toml" ] || exit 3
printf '%s\n' "$CONTENTS" > "$1"
`), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", home)
	t.Setenv("VISUAL", "test-editor")
	// Invalid input must return a failure without pausing for terminal input.
	in, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = in
	defer func() { os.Stdin = old; in.Close() }()
	t.Setenv("CONTENTS", "[team]\nmax_check_age_hours = 0")
	if out := runLocalCLI(t, 1, "config", "edit", "--plain"); strings.Contains(out, "validated") {
		t.Fatalf("claimed invalid policy was valid: %s", out)
	}
	t.Setenv("CONTENTS", "[team]\nmax_check_age_hours = 48")
	runLocalCLI(t, 0, "config", "edit", "--plain")
	var cfg config.Config
	out := runLocalCLI(t, 0, "config", "show", "--json")
	if err := json.Unmarshal([]byte(out), &cfg); err != nil || cfg.ConfigPath != path || cfg.Team.MaxCheckAgeHours != 48 {
		t.Fatalf("edited file was not loaded: %v, %q, %+v", err, cfg.ConfigPath, cfg.Team)
	}
	if _, err := os.Stat(config.Default().ConfigPath); !os.IsNotExist(err) {
		t.Fatalf("edited default config instead: %v", err)
	}
}

func TestConfigPlainPreservesLayout(t *testing.T) {
	home := isolatedCLIHome(t)
	path := filepath.Join(home, "config.toml")
	t.Setenv("MACUP_CONFIG", path)
	input := "# Café → 2\u202e\n[team]\n  max_check_age_hours = 48\n"
	if err := os.WriteFile(path, []byte(input), 0o600); err != nil {
		t.Fatal(err)
	}
	out := runLocalCLI(t, 0, "config", "show", "--plain")
	if !strings.Contains(out, "-> 2\n[team]\n  max_check_age_hours = 48\n") || readFileText(path) != input {
		t.Fatalf("config display changed file or formatting: %q", out)
	}
}

func TestLegacyReportPlainFiltersUnsafeText(t *testing.T) {
	isolatedCLIHome(t)
	brew, _ := writeFakeBrew(t, `echo "$HOME"`)
	t.Setenv("MACUP_BREW", brew)
	s := state.NewStore(config.Default().StateDir, "", 0, 0)
	if err := state.WriteAtomic(s.LastSummaryPath(), []byte("old → 1\n\x1b[31mred\x1b[0m\u202e\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := runLocalCLI(t, 0, "last", "--plain"); out != "old -> 1\nred\n" {
		t.Errorf("unexpected legacy report: %q", out)
	}
}

func TestLocalHistoryReportAndDiff(t *testing.T) {
	isolatedCLIHome(t)
	brew, _ := writeFakeBrew(t, `echo "$HOME"`)
	t.Setenv("MACUP_BREW", brew)
	s := state.NewStore(config.Default().StateDir, "", 0, 0)
	if out := runLocalCLI(t, 0, "history", "--json"); strings.TrimSpace(out) != "[]" {
		t.Fatalf("fresh history: %q", out)
	}
	for i, bump := range [][2]string{{"1", "2"}, {"2", "3"}} {
		rec := &state.RunRecord{
			Version: "6.2.0", Start: time.Date(2026, 12, 1+i, 10, 0, 0, 0, time.UTC),
			Result: "warnings", TotalChanges: 1, Steps: []state.StepRecord{{
				ID: "brew-upgrade", ShortName: "Homebrew", Status: state.StatusWarn,
				Changes:       []state.Change{{Group: "Formulae", Name: "jq", Old: bump[0], New: bump[1]}},
				DeferredCasks: []state.DeferredCask{{Kind: "cask", Cask: "editor", Old: "1", New: "2"}},
			}},
		}
		if err := s.SaveRun(rec, "", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	var rows []struct {
		N     int
		Start time.Time
	}
	out := runLocalCLI(t, 0, "history", "--json")
	if err := json.Unmarshal([]byte(out), &rows); err != nil || len(rows) != 2 || rows[0].N != 1 || rows[1].N != 2 || !rows[0].Start.After(rows[1].Start) {
		t.Fatalf("invalid history: %v %s", err, out)
	}
	for _, flag := range []string{"--plain", "--md"} {
		out = runLocalCLI(t, 0, "history", flag)
		if !strings.Contains(out, "#1") || !strings.Contains(out, "#2") {
			t.Fatalf("missing history rows: %s", out)
		}
	}
	var rec state.RunRecord
	out = runLocalCLI(t, 0, "report", "2", "--json")
	if err := json.Unmarshal([]byte(out), &rec); err != nil || !rec.Start.Equal(rows[1].Start) {
		t.Fatalf("report #2 disagrees with history: %v %s", err, out)
	}
	var diff state.RunDiff
	out = runLocalCLI(t, 0, "diff", "2", "1", "--json")
	if err := json.Unmarshal([]byte(out), &diff); err != nil || diff.RunCount != 2 || diff.TotalUpdates != 2 ||
		diff.UniqueItems != 1 || len(diff.ByGroup["Formulae"]) != 1 || diff.ByGroup["Formulae"][0].Display != "jq 1 -> 3" {
		t.Fatalf("unexpected diff: %v %s", err, out)
	}
	if out := runLocalCLI(t, 0, "diff", "--plain"); !strings.Contains(out, "jq 1 -> 3") {
		t.Errorf("plain diff disagrees with JSON: %s", out)
	}
	runLocalCLI(t, 2, "diff", "0")
	runLocalCLI(t, 2, "diff", "--since", "-1d")
	runLocalCLI(t, 1, "report", "--tab", "unknown")
	if out := runLocalCLI(t, 0, "report", "--md"); !strings.Contains(out, "**1 action**") {
		t.Fatalf("missing deferred item before snooze: %q", out)
	}
	rules := state.NewRuleSet()
	rules.SetSnooze(state.SnoozeRule{Key: "cask:editor", IgnoreVersion: "2"})
	if err := s.SaveRules(rules); err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"--plain", "--md"} {
		if out := runLocalCLI(t, 0, "report", flag); strings.Contains(strings.ToLower(out), "1 action") || !strings.Contains(strings.ToLower(out), "1 warning") {
			t.Errorf("report verdict ignored snooze: %s", out)
		}
	}
}

func TestHistoryMarkdownEscapesSavedResult(t *testing.T) {
	isolatedCLIHome(t)
	s := state.NewStore(config.Default().StateDir, "", 0, 0)
	rec := &state.RunRecord{Version: "6.2.0", Start: time.Now(), Result: "warn|[link]\x1b[31m\u202e"}
	if err := s.SaveRun(rec, "", "", ""); err != nil {
		t.Fatal(err)
	}
	md := runLocalCLI(t, 0, "history", "--md")
	if !strings.Contains(md, `warn\|\[link\]`) || strings.ContainsAny(md, "\x1b\u202e") {
		t.Errorf("invalid table cell: %q", md)
	}
	runLocalCLI(t, 0, "history", "--plain")
}

func TestSnapshotArchiveDispatch(t *testing.T) {
	isolatedCLIHome(t)
	// Never invoke a capture even if the flag parser regresses.
	for _, args := range [][]string{
		{"snapshot", "lsit"}, {"snapshot", "list", "extra"},
		{"snapshot", "diff", "1", "2", "3"}, {"snapshot", "--last"}, {"snapshot", "--list"},
	} {
		if _, err := parseFlags(args); err == nil {
			t.Errorf("accepted invalid snapshot arguments %q", args)
		}
	}
	brew, _ := writeFakeBrew(t, `echo "$HOME"`)
	t.Setenv("MACUP_BREW", brew)
	runLocalCLI(t, 2, "snapshot", "diff", "0")
	runLocalCLI(t, 2, "snapshot", "diff", "1", "bad")
	s := state.NewStore(config.Default().StateDir, "", 0, 0)
	for _, version := range []string{"1", "2"} {
		path := filepath.Join(s.SnapshotsDir(), "snapshot-"+version+".json")
		if err := state.WriteAtomic(path, []byte(`{"brew_formulae":["jq `+version+`"]}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var files []string
	out := runLocalCLI(t, 0, "snapshot", "list", "--json")
	if err := json.Unmarshal([]byte(out), &files); err != nil || len(files) != 2 || filepath.Base(files[0]) != "snapshot-2.json" {
		t.Fatalf("unexpected archive: %v %s", err, out)
	}
	var diff state.SnapshotDiff
	out = runLocalCLI(t, 0, "snapshot", "diff", "2", "1", "--json")
	if err := json.Unmarshal([]byte(out), &diff); err != nil || diff.TotalChanged != 1 || len(diff.Sections) != 1 ||
		!slices.Equal(diff.Sections[0].Changed, []string{"jq 1 -> 2"}) {
		t.Fatalf("unexpected drift: %v %s", err, out)
	}
	if out := runLocalCLI(t, 0, "snapshot", "diff", "--plain"); !strings.Contains(out, "jq 1 -> 2") {
		t.Errorf("plain snapshot diff disagrees: %s", out)
	}
	if _, err := os.Stat(s.SnapshotPath()); !os.IsNotExist(err) {
		t.Fatalf("reading archives created a snapshot: %v", err)
	}
}
