package providers

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HMarzban/macup/internal/config"
	"github.com/HMarzban/macup/internal/runner"
)

func TestValidatePublicHTTPSURLBlocksSSRFAndHTTP(t *testing.T) {
	blocked := []string{
		"",
		"http://example.com/appcast.xml",
		"file:///etc/passwd",
		"https://localhost/appcast.xml",
		"https://foo.localhost/appcast.xml",
		"https://printer.local/feed.xml",
		"https://meta.internal/feed.xml",
		"https://127.0.0.1/appcast.xml",
		"https://[::1]/appcast.xml",
		"https://169.254.169.254/latest/meta-data/",
		"https://10.0.0.5/appcast.xml",
		"https://192.168.1.1/appcast.xml",
		"https://100.64.0.1/appcast.xml",
		"https://user:pass@example.com/appcast.xml",
		"https://example.com/a\nb",
	}
	for _, u := range blocked {
		if _, err := ValidatePublicHTTPSURL(u); err == nil {
			t.Errorf("expected ValidatePublicHTTPSURL(%q) to fail", u)
		}
	}
	if u, err := ValidatePublicHTTPSURL("https://updates.example.com/appcast.xml"); err != nil || u.Hostname() != "updates.example.com" {
		t.Fatalf("expected valid public HTTPS URL, got (%v, %v)", u, err)
	}
}

func TestParseSparkleFeedRejectsUnsafeDownloadURL(t *testing.T) {
	xmlData := []byte(`<?xml version="1.0"?>
<rss version="2.0" xmlns:sparkle="http://www.andymatuschak.org/xml-namespaces/sparkle">
  <channel>
    <item>
      <enclosure url="file:///System/Applications/Calculator.app" sparkle:shortVersionString="2.0.0"/>
    </item>
  </channel>
</rss>`)
	ver, dl := ParseSparkleFeedDetails(xmlData, "15.2")
	if ver != "2.0.0" {
		t.Fatalf("expected version 2.0.0, got %q", ver)
	}
	if dl != "" {
		t.Fatalf("expected unsafe file:// DownloadURL to be stripped, got %q", dl)
	}
}

func TestInputValidatorsRejectInjectionPayloads(t *testing.T) {
	if IsValidNodeVersion("v22.0.0$(id)") || IsValidNodeVersion("v22.0.0;rm -rf /") {
		t.Errorf("IsValidNodeVersion must reject shell metacharacters")
	}
	if !IsValidNodeVersion("v22.13.1") || !IsValidNodeVersion("v24.0.0-rc.1") {
		t.Errorf("IsValidNodeVersion rejected valid versions")
	}
	if IsValidGoModulePath("-toolexec=evil.com/x") || IsValidGoModulePath("example.com/a/../b") || IsValidGoModulePath("example.com/pkg?x=1") {
		t.Errorf("IsValidGoModulePath must reject flags, traversal, and query chars")
	}
	if !IsValidGoModulePath("golang.org/x/tools/gopls") {
		t.Errorf("IsValidGoModulePath rejected valid module path")
	}
	if IsValidBrewToken("--no-quarantine") || IsValidBrewToken("../evil") || IsValidBrewToken("foo bar") {
		t.Errorf("IsValidBrewToken must reject leading dashes, traversal, and spaces")
	}
	if !IsValidBrewToken("supabase/tap/supabase") || !IsValidBrewToken("python@3.13") {
		t.Errorf("IsValidBrewToken rejected valid Homebrew token")
	}
	if IsValidSlug("../admin") || IsValidSlug("a/b") || IsValidSlug("chan?x=1") {
		t.Errorf("IsValidSlug must reject traversal/slash/query")
	}
}

func TestMatchGoPrivatePatternsSegmentSemantics(t *testing.T) {
	cases := []struct {
		mod  string
		list string
		want bool
	}{
		{"git.corp.example.com/team/tool", "*.corp.example.com", true},
		{"github.com/myorg/repo/v2", "github.com/myorg/*", true},
		{"github.com/myorg/repo/sub/pkg", "github.com/myorg", true},
		{"github.com/other/repo", "github.com/myorg/*", false},
		{"internal.local/a/b", "*", true},
	}
	for _, tc := range cases {
		if got := MatchGoPrivatePatterns(tc.mod, tc.list); got != tc.want {
			t.Errorf("MatchGoPrivatePatterns(%q, %q) = %v, want %v", tc.mod, tc.list, got, tc.want)
		}
	}
}

func TestPruneAgedSubdirsRefusesSymlinkRoot(t *testing.T) {
	tmp := t.TempDir()
	victim := filepath.Join(tmp, "victim")
	if err := os.MkdirAll(victim, 0o755); err != nil {
		t.Fatal(err)
	}
	oldFile := filepath.Join(victim, "keep.txt")
	if err := os.WriteFile(oldFile, []byte("important"), 0o600); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-30 * 24 * time.Hour)
	_ = os.Chtimes(oldFile, oldTime, oldTime)

	linkRoot := filepath.Join(tmp, "_npx")
	if err := os.Symlink(victim, linkRoot); err != nil {
		t.Fatal(err)
	}
	_, removed := pruneAgedSubdirs(linkRoot, time.Now().Add(-14*24*time.Hour))
	if removed != 0 {
		t.Fatalf("pruneAgedSubdirs deleted %d entries through symlink root", removed)
	}
	if _, err := os.Stat(oldFile); err != nil {
		t.Fatalf("victim file was deleted through symlink: %v", err)
	}
}

type spyRunner struct {
	calls int
}

func (s *spyRunner) Run(_ context.Context, _ runner.CmdSpec) runner.Result {
	s.calls++
	return runner.Result{ExitCode: 0}
}
func (s *spyRunner) LookPath(_ string) (string, error) { return "", os.ErrNotExist }
func (s *spyRunner) BaseEnv() []string                 { return nil }

func TestBuildStepsForModeSkipsCustomCheckCmdInSafeMode(t *testing.T) {
	cfg := config.Default()
	cfg.AutoDiscoverEcosystems = false
	cfg.CustomSteps = []config.CustomStep{
		{ID: "my-custom", Name: "Custom", CheckCmd: "echo should-not-run", UpdateCmd: "echo hi"},
		{ID: "brew-upgrade", Name: "Duplicate Builtin", CheckCmd: "echo dup", UpdateCmd: "echo dup"},
	}
	spy := &spyRunner{}
	steps, _ := BuildStepsForMode(context.Background(), cfg, spy, nil, true)
	if spy.calls != 0 {
		t.Fatalf("expected 0 runner calls in safeMode BuildStepsForMode, got %d", spy.calls)
	}
	for _, st := range steps {
		if st.ID == "my-custom" {
			t.Fatalf("custom interactive step should not be active in safeMode")
		}
	}
}
