package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func TestPinItemStrictAllowlistAndTokenValidation(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.toml")
	if err := os.WriteFile(cfgPath, []byte("theme = \"cyberwarm\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.ConfigPath = cfgPath
	cfg.StateDir = filepath.Join(tmp, "state")
	cfg.LogDir = filepath.Join(tmp, "logs")
	store := state.NewStore(cfg.StateDir, cfg.LogDir, 5, 5)

	var pinnedFormula string
	fakeR := &fakeScriptRunner{fn: func(spec runner.CmdSpec) runner.Result {
		if len(spec.Args) == 3 && spec.Args[0] == "pin" && spec.Args[1] == "--" {
			pinnedFormula = spec.Args[2]
			return runner.Result{ExitCode: 0}
		}
		return runner.Result{ExitCode: 1, Output: "unexpected command"}
	}}
	brew := &providers.BrewEnv{Bin: "/fake/brew", Prefix: filepath.Join(tmp, "brew")}

	// 1. Disallowed kinds (macOS KEV / CLT / empty / unknown) MUST fail without touching config.toml!
	for _, badKind := range []string{"", "macos", "clt", "pkg", "mas", "advisory", "system"} {
		if _, err := pinItemAction(cfg, fakeR, brew, badKind, "macOS 15.4"); err == nil {
			t.Errorf("pinItemAction(%q, ...) must reject unsupported kind", badKind)
		}
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "ignore_casks") || strings.Contains(string(raw), "macOS") {
		t.Fatalf("rejected pin kinds corrupted config.toml:\n%s", string(raw))
	}

	// 2. Invalid tokens on allowed kinds MUST be rejected.
	for _, badTok := range []string{"", "; rm -rf /", "--force", "../evil", "bad space"} {
		if _, err := pinItemAction(cfg, fakeR, brew, "formula", badTok); err == nil {
			t.Errorf("formula pinItemAction must reject invalid token %q", badTok)
		}
		if _, err := pinItemAction(cfg, fakeR, brew, "cask", badTok); err == nil {
			t.Errorf("cask pinItemAction must reject invalid token %q", badTok)
		}
	}
	for _, badApp := range []string{"", ".", "..", "../Evil.app", "Bad/App.app", "Bad\nApp.app"} {
		if _, err := pinItemAction(cfg, fakeR, brew, "app", badApp); err == nil {
			t.Errorf("app pinItemAction must reject invalid app name %q", badApp)
		}
	}

	// 3. Valid formula / cask / app succeed cleanly.
	if msg, err := pinItemAction(cfg, fakeR, brew, "formula", "jq"); err != nil || pinnedFormula != "jq" || !strings.Contains(msg, "jq") {
		t.Fatalf("expected valid formula pin to run brew pin -- jq, err=%v pinned=%q msg=%q", err, pinnedFormula, msg)
	}
	if _, err := pinItemAction(cfg, fakeR, brew, "cask", "iterm2"); err != nil {
		t.Fatalf("expected valid cask pin to succeed, err=%v", err)
	}
	if _, err := pinItemAction(cfg, fakeR, brew, "app", "MyApp.app"); err != nil {
		t.Fatalf("expected valid app pin to succeed, err=%v", err)
	}
	afterRaw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(afterRaw), "iterm2") || !strings.Contains(string(afterRaw), "MyApp.app") {
		t.Fatalf("expected iterm2 and MyApp.app persisted in config.toml:\n%s", string(afterRaw))
	}

	// 4. Wiring check through buildReportActions.
	actions := buildReportActions(cfg, store, nil, brew, nil, nil, nil)
	if _, err := actions.PinItem("macos", "15.4"); err == nil {
		t.Fatal("buildReportActions.PinItem must reject macos kind")
	}
}
