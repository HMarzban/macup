package automate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/runner"
)

func evalRealTempDir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	if real, err := filepath.EvalSymlinks(d); err == nil {
		return real
	}
	return d
}

func TestIsTCCProtectedPathCaseInsensitiveAndFullCoverage(t *testing.T) {
	t.Parallel()
	home := "/Users/Alice"
	protected := []string{
		"/Users/Alice/Desktop/App.app",
		"/Users/alice/desktop/App.app",
		"/Users/ALICE/DOWNLOADS/Foo.app",
		"/Users/Alice/Documents/Work/Bar.app",
		"/Users/Alice/Library/CloudStorage/iCloud/App.app",
		"/Users/Alice/library/mobile documents/App.app",
		"/Users/Alice/Library/Calendars/Event.app",
		"/Users/Alice/Library/Mail/Mail.app",
		"/Users/Alice/Library/Messages/Msg.app",
		"/Users/Alice/Library/Reminders/Rem.app",
		"/Users/Alice/Library/Safari/Ext.app",
	}
	for _, p := range protected {
		if !IsTCCProtectedPath(p, home) {
			t.Errorf("IsTCCProtectedPath(%q, %q) = false, want true", p, home)
		}
	}
	allowed := []string{
		"/Applications/Slack.app",
		"/Users/Alice/Applications/Slack.app",
		"/Users/Alice/Library/Application Support/macup/macup.app",
		"/Users/Alice/DownloadsBackup/Foo.app",
	}
	for _, p := range allowed {
		if IsTCCProtectedPath(p, home) {
			t.Errorf("IsTCCProtectedPath(%q, %q) = true, want false", p, home)
		}
	}
}

func TestMacAppSystemResolveBundleAndTCCRefusal(t *testing.T) {
	t.Parallel()
	tmp := evalRealTempDir(t)
	home := filepath.Join(tmp, "home")

	// Real app in custom root + depth-2 subfolder + symlinked parent + symlinked .app + TCC folder.
	rootApps := filepath.Join(tmp, "Applications")
	realApp := filepath.Join(rootApps, "Stats.app")
	subApp := filepath.Join(rootApps, "Utilities", "SubTool.app")
	homeApp := filepath.Join(home, "Applications", "HomeTool.app")
	tccApp := filepath.Join(home, "downloads", "Unsafe.app")
	for _, d := range []string{realApp, subApp, homeApp, tccApp} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	linkApp := filepath.Join(rootApps, "Link.app")
	if err := os.Symlink(realApp, linkApp); err != nil {
		t.Fatal(err)
	}
	symParent := filepath.Join(tmp, "sym-apps")
	if err := os.Symlink(rootApps, symParent); err != nil {
		t.Fatal(err)
	}

	var reopenCalls [][]string
	sys := &MacAppSystem{
		HomeDir:  home,
		AppRoots: []string{rootApps, filepath.Join(home, "Applications"), filepath.Join(home, "downloads")},
		Reopen: func(args ...string) error {
			reopenCalls = append(reopenCalls, append([]string(nil), args...))
			return nil
		},
	}

	if got, ok := sys.ResolveBundle("", "", "Stats", realApp, ""); !ok || got != realApp {
		t.Fatalf("ResolveBundle(realApp) = (%q, %v), want (%q, true)", got, ok, realApp)
	}
	if got, ok := sys.ResolveBundle("", "", "Stats", filepath.Join(symParent, "Stats.app"), ""); !ok || got != realApp {
		t.Fatalf("ResolveBundle(symlink parent) = (%q, %v), want canonical (%q, true)", got, ok, realApp)
	}
	if got, ok := sys.ResolveBundle("", "", "SubTool", "", symParent); !ok || got != subApp {
		t.Fatalf("app search through an alias = (%q, %v), want %q", got, ok, subApp)
	}
	if got, ok := sys.resolveBundle("", "", "SubTool", "", symParent, false); !ok || got != filepath.Join(symParent, "Utilities", "SubTool.app") {
		t.Fatalf("lost configured app directory during search: (%q, %v)", got, ok)
	}
	if got, ok := sys.ResolveBundle("", "", "Link", linkApp, ""); ok || got != "" {
		t.Fatalf("ResolveBundle must reject symlinked .app, got (%q, %v)", got, ok)
	}
	if got, ok := sys.ResolveBundle("", "", "SubTool", "", ""); !ok || got != subApp {
		t.Fatalf("ResolveBundle(depth-2) = (%q, %v), want (%q, true)", got, ok, subApp)
	}
	if got, ok := sys.ResolveBundle("", "", "HomeTool", "", ""); !ok || got != homeApp {
		t.Fatalf("ResolveBundle(~/Applications) = (%q, %v), want (%q, true)", got, ok, homeApp)
	}
	// TCC-protected path MUST be refused both as explicitPath and via AppRoots!
	if got, ok := sys.ResolveBundle("", "", "Unsafe", tccApp, ""); ok || got != "" {
		t.Fatalf("ResolveBundle must refuse TCC-protected explicitPath, got (%q, %v)", got, ok)
	}
	if got, ok := sys.ResolveBundle("", "", "Unsafe", "", ""); ok || got != "" {
		t.Fatalf("ResolveBundle must refuse TCC-protected search root, got (%q, %v)", got, ok)
	}
	for _, bad := range []string{"-evil", "../Stats", "Foo/Bar", "..", ".app"} {
		if got, ok := sys.ResolveBundle("", "", bad, "", ""); ok || got != "" {
			t.Fatalf("ResolveBundle(%q) = (%q, %v), want empty/false", bad, got, ok)
		}
	}

	// Reopen safety: resolved path uses `-g -- <path>`, missing uses `-g -a`, dangerous refused.
	sys.ReopenDetached("Stats", realApp)
	sys.ReopenDetached("UnlistedApp", "")
	sys.ReopenDetached("-flag", "")
	sys.ReopenDetached("bad/name", "")
	if len(reopenCalls) != 2 {
		t.Fatalf("expected 2 safe reopen calls, got %+v", reopenCalls)
	}
	if strings.Join(reopenCalls[0], " ") != "-g -- "+realApp {
		t.Fatalf("reopen[0] = %v, want [-g -- %s]", reopenCalls[0], realApp)
	}
	if strings.Join(reopenCalls[1], " ") != "-g -a UnlistedApp" {
		t.Fatalf("reopen[1] = %v, want [-g -a UnlistedApp]", reopenCalls[1])
	}
}

func TestRefreshLaunchServicesGuardsNoDoubleDashAndInvalidPaths(t *testing.T) {
	t.Parallel()
	tmp := evalRealTempDir(t)
	realApp := filepath.Join(tmp, "Valid.app")
	dotApp := filepath.Join(tmp, ".app")
	if err := os.MkdirAll(realApp, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dotApp, 0o755); err != nil {
		t.Fatal(err)
	}

	var calls []runner.CmdSpec
	mr := &mockRunner{handler: func(spec runner.CmdSpec) runner.Result {
		calls = append(calls, spec)
		return runner.Result{ExitCode: 0}
	}}

	// Invalid paths must never invoke lsregister.
	for _, bad := range []string{"", "relative/Foo.app", "-flag.app", dotApp, realApp + "\n", realApp + "\x00"} {
		RefreshLaunchServices(context.Background(), mr, bad)
	}
	if len(calls) != 0 {
		t.Fatalf("expected 0 lsregister calls for invalid paths, got %+v", calls)
	}

	// Valid bundle passes `-f <path>` WITHOUT `--` (lsregister exits 255 on `--`).
	RefreshLaunchServices(context.Background(), mr, realApp)
	if _, err := os.Stat(lsRegisterBin); err == nil {
		if len(calls) != 1 || len(calls[0].Args) != 2 || calls[0].Args[0] != "-f" || calls[0].Args[1] != realApp {
			t.Fatalf("expected lsregister -f %s (no --), got %+v", realApp, calls)
		}
	}
}

func TestSymlinkedHomeAndAppDirTCCProtection(t *testing.T) {
	base := t.TempDir()
	realHome := filepath.Join(base, "real-home")
	linkHome := filepath.Join(base, "link-home")
	docsApp := filepath.Join(realHome, "Documents", "Secret.app")
	deskApp := filepath.Join(realHome, "Desktop", "DeskSecret.app")
	safeApp := filepath.Join(realHome, "Applications", "Safe.app")
	for _, d := range []string{docsApp, deskApp, safeApp} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(realHome, linkHome); err != nil {
		t.Fatal(err)
	}
	docsAlias := filepath.Join(realHome, "docs-alias")
	if err := os.Symlink("Documents", docsAlias); err != nil {
		t.Fatal(err)
	}
	symDesktop := filepath.Join(base, "sym-desktop")
	if err := os.Symlink(filepath.Join(linkHome, "Desktop"), symDesktop); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", linkHome)

	for _, protected := range []string{
		filepath.Join(linkHome, "Documents", "Secret.app"),
		docsApp,
		filepath.Join(linkHome, "docs-alias", "Secret.app"),
		filepath.Join(symDesktop, "DeskSecret.app"),
		symDesktop,
	} {
		if !IsProtectedUserPath(protected, linkHome) {
			t.Errorf("IsProtectedUserPath(%q, %q) = false, want true", protected, linkHome)
		}
	}
	if IsProtectedUserPath(filepath.Join(linkHome, "Applications", "Safe.app"), linkHome) {
		t.Fatalf("IsProtectedUserPath rejected safe ~/Applications bundle under symlinked HOME")
	}

	// MacAppSystem must refuse TCC folders both via symlinked appdir and depth-2 descent under symlinked HOME.
	sys := &MacAppSystem{
		HomeDir:  linkHome,
		AppRoots: []string{linkHome, symDesktop},
	}
	if got, ok := sys.ResolveBundle("", "", "Secret", "", ""); ok || got != "" {
		t.Fatalf("ResolveBundle descended into Documents under symlinked HOME: (%q, %v)", got, ok)
	}
	if got, ok := sys.ResolveBundle("", "", "DeskSecret", "", symDesktop); ok || got != "" {
		t.Fatalf("ResolveBundle followed symlinked appdir into Desktop: (%q, %v)", got, ok)
	}
	if got, ok := sys.ResolveBundle("", "", "Safe", "", ""); !ok || got == "" {
		t.Fatalf("ResolveBundle failed to find safe app under symlinked HOME: (%q, %v)", got, ok)
	}

	// RefreshLaunchServices must never invoke lsregister through a symlinked appdir -> Desktop.
	var lsCalls []runner.CmdSpec
	mr := &mockRunner{handler: func(spec runner.CmdSpec) runner.Result {
		lsCalls = append(lsCalls, spec)
		return runner.Result{ExitCode: 0}
	}}
	RefreshLaunchServices(context.Background(), mr, filepath.Join(symDesktop, "DeskSecret.app"))
	RefreshLaunchServices(context.Background(), mr, filepath.Join(linkHome, "docs-alias", "Secret.app"))
	if len(lsCalls) != 0 {
		t.Fatalf("RefreshLaunchServices invoked lsregister on symlinked TCC target: %+v", lsCalls)
	}
}
