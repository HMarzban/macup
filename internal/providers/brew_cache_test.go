package providers

import (
	"path/filepath"
	"testing"
)

const relocatedCaskPayload = `{"payload":"[{\"token\":\"oldtool\",\"deprecated\":true,\"deprecation_reason\":\"discontinued\",\"version\":\"1.0\"}]"}`

// relocatedBrew is a temp prefix with one installed cask and nothing in the
// default ~/Library/Caches/Homebrew.
func relocatedBrew(t *testing.T) (home string, brew *BrewEnv) {
	t.Helper()
	home = isolateEcosystemEnv(t)
	prefix := t.TempDir()
	t.Setenv("HOMEBREW_PREFIX", prefix)
	t.Setenv("HOMEBREW_CACHE", "")
	t.Setenv("HOMEBREW_XDG_CONFIG_HOME", "")
	mkDir(t, filepath.Join(prefix, "Caskroom", "oldtool", "1.0"))
	return home, &BrewEnv{Prefix: prefix}
}

func writeCaskCatalog(t *testing.T, cacheDir string) {
	t.Helper()
	mkDir(t, filepath.Join(cacheDir, "api"))
	mkFile(t, filepath.Join(cacheDir, "api", "cask.jws.json"), relocatedCaskPayload, 0o600)
}

func wantDeprecatedOldtool(t *testing.T, brew *BrewEnv) {
	t.Helper()
	_, casks := CheckDeprecatedBrew(brew)
	if len(casks) != 1 || casks[0].Name != "oldtool" {
		t.Fatalf("deprecated casks = %+v, want oldtool from the relocated cache", casks)
	}
}

func TestBrewCatalogHonoursHomebrewCacheEnv(t *testing.T) {
	_, brew := relocatedBrew(t)
	cache := t.TempDir()
	writeCaskCatalog(t, cache)
	t.Setenv("HOMEBREW_CACHE", cache)
	wantDeprecatedOldtool(t, brew)
}

func TestBrewCatalogHonoursHomebrewCacheFromBrewEnvFiles(t *testing.T) {
	for _, where := range []string{"prefix", "user"} {
		t.Run(where, func(t *testing.T) {
			home, brew := relocatedBrew(t)
			cache := t.TempDir()
			writeCaskCatalog(t, cache)
			dir := filepath.Join(home, ".homebrew")
			if where == "prefix" {
				dir = filepath.Join(brew.Prefix, "etc", "homebrew")
			}
			mkDir(t, dir)
			mkFile(t, filepath.Join(dir, "brew.env"), "# comment\nHOMEBREW_CACHE="+cache+"\n", 0o600)
			// bin/brew exports brew.env over the inherited environment.
			t.Setenv("HOMEBREW_CACHE", t.TempDir())
			wantDeprecatedOldtool(t, brew)
		})
	}
}

func TestDeepAuditSaysWhenTheCatalogIsUnavailable(t *testing.T) {
	_, brew := relocatedBrew(t)
	rep := RunDeepHygieneAudit(t.Context(), emptyRunner(), nil, brew)
	if !rep.CatalogUnavailable {
		t.Fatal("no catalog anywhere, but the audit did not mark deprecations as unchecked")
	}

	cache := t.TempDir()
	writeCaskCatalog(t, cache)
	t.Setenv("HOMEBREW_CACHE", cache)
	if rep := RunDeepHygieneAudit(t.Context(), emptyRunner(), nil, brew); rep.CatalogUnavailable {
		t.Fatal("catalog is present, but the audit says it is unavailable")
	}
}
