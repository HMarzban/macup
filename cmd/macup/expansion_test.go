package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/state"
	"github.com/HMarzban/macup/internal/ui"
)

func TestQuickSetupOnlyPublishesMissingConfig(t *testing.T) {
	dir := isolatedCLIHome(t)
	path := filepath.Join(dir, "cfg", "macup.toml")
	t.Setenv("MACUP_CONFIG", path)
	t.Setenv("TERM_PROGRAM", "iTerm.app")
	run := func(args ...string) string {
		t.Helper()
		code, out := captureStdout(t, func() int { return runMain(args) })
		if code != 0 {
			t.Fatalf("%v: code %d", args, code)
		}
		assertPure7BitASCII(t, "quick setup", out)
		return out
	}
	if !strings.Contains(run("init", "--dry-run", "--quick"), "would create") {
		t.Fatal("missing preview")
	}
	if entries, _ := os.ReadDir(dir); len(entries) > 0 {
		t.Fatal("dry run wrote files")
	}
	if !strings.Contains(run("init", "--quick"), "macup plan") {
		t.Fatal("missing next step")
	}
	data, err := os.ReadFile(path)
	info, statErr := os.Stat(path)
	if err != nil || statErr != nil || info.Mode().Perm() != 0o600 || string(data) != config.DefaultTOML() {
		t.Fatal("expected a private starter config")
	}
	if err := os.WriteFile(path, []byte("theme = \"mono\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := state.CreateSafeAtomic(path, []byte("overwrite")); err == nil {
		t.Fatal("concurrent edit replaced")
	}
	if !strings.Contains(run("init", "--quick", "--json"), "kept") {
		t.Fatal("missing kept result")
	}
	data, _ = os.ReadFile(path)
	if string(data) != "theme = \"mono\"\n" {
		t.Fatal("changed config")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatal("unexpected setup side effects")
	}

}

func TestPlanMenuAndFleetSharePending(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	cfg := config.Default()
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 10, 10)
	now := time.Now().UTC()
	empty, err := menuStatus(cfg, store, now)
	if err != nil || empty.Badge != "?" {
		t.Fatalf("first use: %+v %v", empty, err)
	}
	if _, err := os.Stat(cfg.StateDir); !os.IsNotExist(err) {
		t.Fatal("status created state")
	}
	p := &state.PendingStatus{CheckedAt: now, Mode: "check", Entries: []state.PendingEntry{
		{Name: "secret-tool", Kind: "formula", Version: "4.5", HighCVE: true, Installable: true},
		{Name: "Editor\x1b[33m\u202e", Kind: "cask", Running: true, Installable: true},
	}}
	rules := state.NewRuleSet()
	rules.SetSnooze(state.SnoozeRule{Key: "formula:secret-tool", Until: now.Add(time.Hour)})
	if err := store.SavePending(p); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveRules(rules); err != nil {
		t.Fatal(err)
	}
	view, err := menuStatus(cfg, store, now)
	if err != nil || view.Security != 0 || view.Snoozed != 1 || view.Badge != "↑1" {
		t.Fatalf("menu %+v %v", view, err)
	}
	code, out := captureStdout(t, func() int { return cmdPlan(cfg, store, cliFlags{plain: true}) })
	assertPure7BitASCII(t, "plan", out)
	if code != 0 || strings.Contains(out, "secret-tool") || !strings.Contains(out, "quit") {
		t.Fatalf("unexpected plan %q", out)
	}
	code, out = captureStdout(t, func() int {
		return cmdFleet(cfg, store, cliFlags{subArgs: []string{"report", "lab-07"}, jsonOut: true, exitCode: true}, nil)
	})
	var r fleetReport
	if err := json.Unmarshal([]byte(out), &r); err != nil || code != 10 || r.SecurityFindings != 1 || r.Snoozed != 1 || r.Pending != 1 || strings.Contains(out, "secret-tool") || strings.Contains(out, "Editor") || strings.Contains(out, dir) {
		t.Fatalf("fleet: %d %q %v", code, out, err)
	}
	if err := os.WriteFile(store.PendingPath(), []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := menuStatus(cfg, store, now); err == nil {
		t.Fatal("corrupt state looked clean")
	}
}

func TestFleetCollectorReevaluatesReports(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.Default()
	cfg.Team.PrefetchOnly = true
	cfg.Team.MaxCheckAgeHours = 12
	a := fleetReport{Schema: 1, Device: "alpha", CheckedAt: time.Now().UTC(), Mode: "prefetch", ChecksEnabled: true, Review: []string{"untrusted"}}
	b := a
	b.Device = "beta"
	b.Mode = "smart-apply"
	b.CheckedAt = b.CheckedAt.Add(-13 * time.Hour)
	b.Review = []string{}
	aa, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	code, out := captureStdout(t, func() int {
		return cmdFleet(cfg, nil, cliFlags{subArgs: []string{"summary"}, exitCode: true}, strings.NewReader(string(bb)+"\n"+string(aa)))
	})
	if code != 10 || !strings.HasPrefix(out, "alpha") || strings.Contains(out, "untrusted") || !strings.Contains(out, "stale check") || !strings.Contains(out, "smart-apply restricted") || !strings.Contains(out, "Needs review: 1") {
		t.Fatalf("collector: %d %s", code, out)
	}
	for _, bad := range []string{"", "{}", "null",
		strings.Replace(string(aa), "\"pending\":0", "\"pending\":1,\"pending\":0", 1),
		string(aa) + string(aa),
		string(aa) + " junk",
		strings.Replace(string(aa), "alpha", "bad label", 1),
		strings.Replace(string(aa), "\"pending\":0", "\"pending\":-1", 1),
		strings.Replace(string(aa), "\"pending\":0,", "", 1),
		strings.Replace(string(aa), "\"pending\":0", "\"pending\":null", 1),
	} {
		if _, err := readFleetReports(strings.NewReader(bad)); err == nil {
			t.Fatalf("accepted invalid report %q", bad)
		}
	}
}

func TestIncompleteAndStaleFindingsNeedReview(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := config.Default()
	cfg.Team.MaxCheckAgeHours = 8
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 5, 5)
	now := time.Now().UTC()
	for _, tc := range []struct {
		when    time.Time
		partial bool
		want    string
	}{
		{now.Add(-9 * time.Hour), false, "stale check"},
		{now, true, "partial check"},
		{now.Add(time.Hour), false, "future check time"},
	} {
		p := &state.PendingStatus{CheckedAt: tc.when, Incomplete: tc.partial}
		if err := store.SavePending(p); err != nil {
			t.Fatal(err)
		}
		view, err := menuStatus(cfg, store, now)
		if err != nil || view.Badge != "?" || !strings.Contains(view.Checked, "refresh needed") {
			t.Errorf("menu: %+v %v", view, err)
		}
		code, out := captureStdout(t, func() int {
			return cmdFleet(cfg, store, cliFlags{subArgs: []string{"report", "test"}, exitCode: true}, nil)
		})
		if code != 10 || !strings.Contains(out, tc.want) {
			t.Errorf("review: %d %s", code, out)
		}
		_, plan := captureStdout(t, func() int { return cmdPlan(cfg, store, cliFlags{}) })
		if !strings.Contains(plan, "macup check") {
			t.Errorf("missing refresh hint: %q", plan)
		}
	}
}

func TestTeamPolicyRejectsWritesBeforeChangingSettings(t *testing.T) {
	dir := isolatedCLIHome(t)
	path := filepath.Join(dir, "team.toml")
	t.Setenv("MACUP_CONFIG", path)
	orig := "[team]\nprefetch_only=true\n[schedule]\nmode=\"smart-apply\"\n"
	if err := os.WriteFile(path, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load()
	if err != nil || cfg.Schedule.Mode != "prefetch" {
		t.Fatalf("effective policy: %+v %v", cfg, err)
	}
	if err := applyScheduleMode(context.Background(), cfg, nil, "safe-apply"); err == nil {
		t.Fatal("legacy alias bypassed team cap")
	}
	if err := saveAppSettings(cfg, ui.AppSettings{ScheduleMode: "smart-apply", Theme: "mono"}); err == nil {
		t.Fatal("settings bypassed team cap")
	}
	data, _ := os.ReadFile(path)
	if string(data) != orig {
		t.Fatal("wrote partial settings")
	}
	if err := os.WriteFile(path, []byte("[team]\nmax_check_age_hours=0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(); err == nil {
		t.Fatal("accepted invalid policy")
	}
	if err := os.WriteFile(path, []byte("[team]\nprefetch_olny=true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(); err == nil {
		t.Fatal("ignored misspelled policy")
	}
}

func TestLocalCommandsRejectUnrelatedOptions(t *testing.T) {
	for _, args := range [][]string{
		{"menubar", "--md"}, {"menubar", "--", "extra"}, {"plan", "--prompt"},
		{"init", "--quick", "--", "extra"}, {"init", "--quick", "--touchid"},
		{"init", "--quick", "--force"}, {"--quick", "run"}, {"fleet", "report", "lab", "--dry-run"},
	} {
		if _, err := parseFlags(args); err == nil {
			t.Errorf("unexpectedly accepted %q", args)
		}
	}
	if printJSON(make(chan bool)) != 1 {
		t.Fatal("JSON encoder failure reported success")
	}
}

func TestLocalViewsAreReadOnlyAndAgree(t *testing.T) {
	dir := isolatedCLIHome(t)
	t.Setenv("MACUP_CONFIG", filepath.Join(dir, "config.toml"))
	t.Setenv("MACUP_STATE_DIR", filepath.Join(dir, "state"))
	t.Setenv("TERM_PROGRAM", "iTerm.app")
	store := state.NewStore(filepath.Join(dir, "state"), "", 0, 0)
	run := func(want int, args ...string) string {
		t.Helper()
		code, out := captureStdout(t, func() int { return runMain(args) })
		if code != want {
			t.Fatalf("macup %v exit %d, want %d. %q", args, code, want, out)
		}
		return out
	}
	for _, args := range [][]string{{"plan", "--json"}, {"status", "--json"}, {"menubar", "--json"}, {"fleet", "report", "lab", "--json"}} {
		if out := run(0, args...); !json.Valid([]byte(out)) {
			t.Errorf("%v: %q", args, out)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("read-only use wrote files: %v, %v", entries, err)
	}
	p := &state.PendingStatus{Mode: "check", CheckedAt: time.Now().Add(-time.Minute), SecurityChecksEnabled: true,
		Entries: []state.PendingEntry{{Kind: "formula", Name: "demo", OldVer: "1.0", Version: "2.0", HighCVE: true, Installable: true}}}
	if err := store.SavePending(p); err != nil {
		t.Fatal(err)
	}
	type snapshot struct {
		Recommendations []map[string]string `json:"recommendations"`
	}
	var plan, status snapshot
	if err := json.Unmarshal([]byte(run(0, "plan", "--json")), &plan); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(run(0, "status", "--json")), &status); err != nil {
		t.Fatal(err)
	}
	if len(plan.Recommendations) != 1 || plan.Recommendations[0]["priority"] != "security" || plan.Recommendations[0]["risk"] != "high" || !reflect.DeepEqual(plan, status) {
		t.Fatalf("plan %+v differs from status %+v", plan, status)
	}
	p.Incomplete = true
	p.Entries = nil
	if err := store.SavePending(p); err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"--json", "--plain", "--md"} {
		out := run(0, "status", flag)
		if strings.Contains(out, "Up to date") || !strings.Contains(out, "macup check") {
			t.Errorf("partial %s status: %q", flag, out)
		}
		if flag == "--plain" {
			assertPure7BitASCII(t, "status", out)
		}
	}
	if err := os.WriteFile(store.PendingPath(), []byte("null"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"plan", "--json"}, {"status", "--json"}, {"menubar", "--json"}, {"fleet", "report", "lab", "--json"}} {
		if out := run(1, args...); out != "" {
			t.Errorf("invalid data returned as usable results: %q", out)
		}
	}
}

func TestQuickSetupRejectsSymlinkAndFIFO(t *testing.T) {
	dir := isolatedCLIHome(t)
	path := filepath.Join(dir, "config.toml")
	t.Setenv("MACUP_CONFIG", path)
	orig := filepath.Join(dir, "original.toml")
	if err := os.WriteFile(orig, []byte("theme=\"mono\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(orig, path); err != nil {
		t.Fatal(err)
	}
	if code, out := captureStdout(t, func() int { return runMain([]string{"init", "--quick"}) }); code != 0 || !strings.Contains(out, "kept") {
		t.Fatalf("expected valid dotfile symlink to be kept, got code=%d out=%q", code, out)
	}
	if info, err := os.Lstat(path); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("valid symlink was replaced: info=%v err=%v", info, err)
	}
	if data, err := os.ReadFile(orig); err != nil || string(data) != "theme=\"mono\"\n" {
		t.Fatalf("wrote through link: %q, %v", data, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "missing.toml"), path); err != nil {
		t.Fatal(err)
	}
	if code := runMain([]string{"init", "--quick"}); code == 0 {
		t.Fatal("accepted dangling symlink")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if code := runMain([]string{"init", "--quick"}); code == 0 {
		t.Fatal("accepted FIFO")
	}
}
