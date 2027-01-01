package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/providers"
	"github.com/HMarzban/macup/internal/state"
)

func TestSnapshotSaysWhatTheBrewfileLeavesOut(t *testing.T) {
	tmp, cfg, store := rollbackFixture(t)
	t.Setenv("PATH", filepath.Join(tmp, "bin")+":/usr/bin:/bin")
	brew := &providers.BrewEnv{Bin: untrustedTapBrew(t, tmp), Prefix: tmp}
	rec := &state.RunRecord{Result: "ok"}

	captureRunSnapshot(store, rec, cfg, brew, tmp, "host", "15.0", nil)

	if rec.Result != "warnings" || len(rec.Warnings) != 1 || !strings.Contains(rec.Warnings[0], "owner/tap/tool") {
		t.Fatalf("result %q, warnings %q", rec.Result, rec.Warnings)
	}
	var snap state.MachineSnapshot
	data, err := os.ReadFile(store.SnapshotPath())
	if err == nil {
		err = json.Unmarshal(data, &snap)
	}
	if err != nil || len(snap.BrewfileLeftOut) != 1 || snap.BrewfileLeftOut[0] != "owner/tap/tool" {
		t.Fatalf("snapshot = %+v, %v", snap, err)
	}
}

func TestSnapshotSaysARestoreInstallsTheLatestVersions(t *testing.T) {
	tmp, cfg, store := rollbackFixture(t)
	t.Setenv("PATH", filepath.Join(tmp, "bin")+":/usr/bin:/bin")
	brew := &providers.BrewEnv{Bin: untrustedTapBrew(t, tmp), Prefix: tmp}

	_, out := captureStdout(t, func() int {
		return cmdSnapshot(context.Background(), cfg, store, brew, &launchctlFake{}, cliFlags{subcmd: "snapshot", plain: true})
	})

	if !strings.Contains(out, "installs the latest versions, not the ones recorded here") {
		t.Fatalf("output:\n%s", out)
	}
}
