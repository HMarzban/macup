package providers

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/runner"
	"github.com/HMarzban/macup/internal/state"
)

func sofaTrains(t *testing.T) string {
	t.Helper()
	release := func(version, date string, cves ...string) sofaSecurityRelease {
		set := map[string]any{}
		for _, id := range cves {
			set[id] = false
		}
		return sofaSecurityRelease{ProductVersion: version, ReleaseDate: date, CVEs: set}
	}
	train := func(rel ...sofaSecurityRelease) sofaOSVersion {
		return sofaOSVersion{Latest: sofaRelease{ProductVersion: rel[0].ProductVersion, ReleaseDate: rel[0].ReleaseDate}, SecurityReleases: rel}
	}
	body, err := json.Marshal(sofaV2Feed{SchemaVersion: "2", OSVersions: []sofaOSVersion{
		train(release("27.3", "2026-12-21T00:00:00Z")),
		train(release("26.8", "2026-12-21T00:00:00Z", "CVE-2026-1111", "CVE-2026-2222")),
		train(release("13.7.8", "2025-08-20T00:00:00Z")),
		train(release("12.7.6", "2024-07-29T00:00:00Z")),
	}})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func macOSRecord(t *testing.T, version string) state.StepRecord {
	t.Helper()
	old := macOSVersion
	macOSVersion = func() string { return version }
	t.Cleanup(func() { macOSVersion = old })
	isolateEcosystemEnv(t)
	cfg := testIsolatedConfig(t)
	cfg.CheckSecurityAdvisories = true
	r := fnRunner("", "", func(runner.CmdSpec) runner.Result {
		return runner.Result{Output: "Software Update Tool\n\nFinding available software\nNo new software available.\n"}
	})
	rec, _ := executeSteps(t, macOSStep(cfg, false), cfg, r, jsonFeeds(map[string]string{"macos_data_feed": sofaTrains(t)}))
	return rec
}

func TestMacOSPastSupportIsNotCalledUpToDate(t *testing.T) {
	for _, version := range []string{"13.7.8", "12.7.6", "11.7.10"} {
		rec := macOSRecord(t, version)
		text := recordText(rec)
		if rec.Status != state.StatusWarn || strings.Contains(text, "up to date") || !strings.Contains(text, "no longer receives security updates") {
			t.Errorf("%s: status %s\n%s", version, rec.Status, text)
		}
	}
}

// softwareupdate can lag behind a release that already fixes known CVEs.
func TestMacOSBehindAFixedReleaseSaysSo(t *testing.T) {
	rec := macOSRecord(t, "26.7.3")
	text := recordText(rec)
	if strings.Contains(text, "up to date") || !strings.Contains(rec.Summary, "no update offered") || !strings.Contains(rec.Summary, "26.8 lists 2 CVEs") {
		t.Errorf("status %s\n%s", rec.Status, text)
	}
	if rec := macOSRecord(t, "27.3"); !strings.Contains(rec.Summary, "up to date") {
		t.Errorf("current release:\n%s", recordText(rec))
	}
}
