package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/state"
)

// A preview must not promise a restore that the real command refuses.
func TestRollbackDryRunRefusesWhatTheRealRunWould(t *testing.T) {
	for _, tc := range []struct {
		name, current string
		kegs          []string
		code          int
		say           string
	}{
		{"still at the upgraded version", "2", []string{"1", "2"}, 0, "Would roll back"},
		{"upgraded again since", "3", []string{"1", "2", "3"}, 1, "jq is now at 3"},
		{"prior version cleaned up", "2", []string{"2"}, 1, "no longer in the Homebrew Cellar"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			isolatedCLIHome(t)
			cfg := config.Default()
			store := state.NewStore(cfg.StateDir, cfg.LogDir, 5, 5)
			brew := &providers.BrewEnv{Prefix: t.TempDir()}
			for _, v := range tc.kegs {
				if err := os.MkdirAll(filepath.Join(brew.Prefix, "Cellar", "jq", v), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.MkdirAll(filepath.Join(brew.Prefix, "opt"), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join("..", "Cellar", "jq", tc.current), filepath.Join(brew.Prefix, "opt", "jq")); err != nil {
				t.Fatal(err)
			}
			rec := &state.RollbackRecord{ID: "one", Kind: "formula", Name: "jq", OldVer: "1", NewVer: "2", Status: "active", KegOnly: true}
			if err := store.SaveRollback(rec); err != nil {
				t.Fatal(err)
			}
			var code int
			var stdout string
			_, stderr := captureStderr(t, func() int {
				code, stdout = captureStdout(t, func() int {
					return cmdRollback(t.Context(), cfg, store, nil, brew, cliFlags{subArgs: []string{"jq"}, dryRun: true, plain: true})
				})
				return code
			})
			if code != tc.code || !strings.Contains(stdout+stderr, tc.say) {
				t.Errorf("code=%d out=%q err=%q", code, stdout, stderr)
			}
		})
	}
}
