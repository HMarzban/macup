package automate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/runner"
)

type stubRunner struct {
	fn func(spec runner.CmdSpec) runner.Result
}

func (s *stubRunner) Run(_ context.Context, spec runner.CmdSpec) runner.Result {
	if s.fn != nil {
		return s.fn(spec)
	}
	return runner.Result{}
}

func (s *stubRunner) LookPath(file string) (string, error) { return "/usr/bin/" + file, nil }
func (s *stubRunner) BaseEnv() []string                    { return nil }

func TestV61ParseCodesignDetailAndIdentityVerify(t *testing.T) {
	sample := `Executable=/Applications/Example.app/Contents/MacOS/Example
Identifier=com.example.app
Format=app bundle with Mach-O universal (x86_64 arm64)
Authority=Developer ID Application: Example Inc (AB12CD34EF)
Authority=Developer ID Certification Authority
TeamIdentifier=AB12CD34EF
`
	team, auth := ParseCodesignDetail(sample)
	if team != "AB12CD34EF" {
		t.Fatalf("expected TeamID AB12CD34EF, got %q", team)
	}
	if !strings.Contains(auth, "Developer ID Application") {
		t.Fatalf("expected Developer ID authority, got %q", auth)
	}

	// Build a minimal mock .app bundle inside TempDir with Info.plist.
	tmp := t.TempDir()
	appPath := filepath.Join(tmp, "Demo.app")
	contents := filepath.Join(appPath, "Contents")
	if err := os.MkdirAll(filepath.Join(contents, "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	plistXML := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>com.example.demo</string>
<key>CFBundleExecutable</key><string>demo</string>
</dict></plist>`
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), []byte(plistXML), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(contents, "MacOS", "demo"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Matching TeamID + BundleID passes cleanly.
	okRunner := &stubRunner{fn: func(spec runner.CmdSpec) runner.Result {
		if len(spec.Args) > 0 && spec.Args[0] == "-dv" {
			return runner.Result{ExitCode: 0, Output: "TeamIdentifier=TEAM123456\nAuthority=Developer ID Application: Demo\n"}
		}
		return runner.Result{ExitCode: 0}
	}}
	before := AppSigInfo{Valid: true, TeamID: "TEAM123456", BundleID: "com.example.demo"}
	if res := VerifyCaskWithIdentity(context.Background(), okRunner, appPath, before); res.HardFailure || res.TeamIDMismatch {
		t.Fatalf("expected matching identity to pass, got %+v", res)
	}

	// 2. TeamID change triggers HardFailure + TeamIDMismatch!
	hijackRunner := &stubRunner{fn: func(spec runner.CmdSpec) runner.Result {
		if len(spec.Args) > 0 && spec.Args[0] == "-dv" {
			return runner.Result{ExitCode: 0, Output: "TeamIdentifier=EVIL999999\nAuthority=Developer ID Application: Evil\n"}
		}
		return runner.Result{ExitCode: 0}
	}}
	res := VerifyCaskWithIdentity(context.Background(), hijackRunner, appPath, before)
	if !res.HardFailure || !res.TeamIDMismatch {
		t.Fatalf("expected TeamID change to trigger HardFailure+TeamIDMismatch, got %+v", res)
	}

	// 3. Signed -> unsigned (not set) downgrade triggers HardFailure + TeamIDMismatch!
	adhocRunner := &stubRunner{fn: func(spec runner.CmdSpec) runner.Result {
		if len(spec.Args) > 0 && spec.Args[0] == "-dv" {
			return runner.Result{ExitCode: 0, Output: "TeamIdentifier=not set\nSignature=adhoc\n"}
		}
		return runner.Result{ExitCode: 0}
	}}
	res = VerifyCaskWithIdentity(context.Background(), adhocRunner, appPath, before)
	if !res.HardFailure || !res.TeamIDMismatch {
		t.Fatalf("expected signed->unsigned downgrade to trigger HardFailure+TeamIDMismatch, got %+v", res)
	}

	// 4. CFBundleIdentifier mismatch triggers HardFailure + TeamIDMismatch!
	res = VerifyCaskWithIdentity(context.Background(), okRunner, appPath, AppSigInfo{
		Valid: true, TeamID: "TEAM123456", BundleID: "com.original.other",
	})
	if !res.HardFailure || !res.TeamIDMismatch {
		t.Fatalf("expected CFBundleIdentifier mismatch to trigger HardFailure+TeamIDMismatch, got %+v", res)
	}

	// 5. codesign -dv timeout must NOT be misclassified as a signed->unsigned security downgrade!
	timeoutRunner := &stubRunner{fn: func(spec runner.CmdSpec) runner.Result {
		if len(spec.Args) > 0 && spec.Args[0] == "-dv" {
			return runner.Result{ExitCode: 124, TimedOut: true}
		}
		return runner.Result{ExitCode: 0}
	}}
	res = VerifyCaskWithIdentity(context.Background(), timeoutRunner, appPath, before)
	if res.HardFailure || res.TeamIDMismatch {
		t.Fatalf("codesign -dv timeout must warn rather than falsely triggering TeamIDMismatch rollback, got %+v", res)
	}
}

func TestV61RPathExpansionAndCaskAppDirResolution(t *testing.T) {
	// 1. @rpath resolution against @loader_path/../lib and /usr/lib/swift selectivity!
	tmp := t.TempDir()
	binDir := filepath.Join(tmp, "bin")
	libDir := filepath.Join(tmp, "lib")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(libDir, 0o755); err != nil {
		t.Fatal(err)
	}
	libPath := filepath.Join(libDir, "libdemo.dylib")
	if err := os.WriteFile(libPath, []byte("stub"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !resolveRPathLib("@rpath/libdemo.dylib", binDir, []string{"@loader_path/../lib"}) {
		t.Fatal("expected @rpath/libdemo.dylib to resolve via @loader_path/../lib")
	}
	if resolveRPathLib("@rpath/libmissing.dylib", binDir, []string{"@loader_path/../lib"}) {
		t.Fatal("expected missing @rpath dylib to return false")
	}
	if !resolveRPathLib("@rpath/libswiftCore.dylib", binDir, []string{"/usr/lib/swift"}) {
		t.Fatal("expected Apple Swift runtime libswiftCore.dylib to resolve via /usr/lib/swift")
	}
	if resolveRPathLib("@rpath/libprivate.dylib", binDir, []string{"/usr/lib/swift"}) {
		t.Fatal("expected /usr/lib/swift NOT to bypass missing private @rpath dylib")
	}

	// 2. HOMEBREW_CASK_OPTS --appdir parsing (equals, space-separated, quoted, tilde).
	if got := ParseHomebrewCaskAppDir("--fontdir=~/Library/Fonts --appdir=/opt/Apps"); got != "/opt/Apps" {
		t.Fatalf("expected /opt/Apps, got %q", got)
	}
	if got := ParseHomebrewCaskAppDir(`--appdir "/Custom/Apps Dir" --no-quarantine`); got != "/Custom/Apps Dir" {
		t.Fatalf("expected quoted /Custom/Apps Dir, got %q", got)
	}

	// 3. ResolveCaskAppPath locates app in explicit appDir cleanly.
	customAppDir := filepath.Join(tmp, "UserApps")
	appBundle := filepath.Join(customAppDir, "TestTool.app")
	if err := os.MkdirAll(appBundle, 0o755); err != nil {
		t.Fatal(err)
	}
	dir, full := ResolveCaskAppPath("TestTool.app", customAppDir)
	if dir != customAppDir || full != appBundle {
		t.Fatalf("expected (%q, %q), got (%q, %q)", customAppDir, appBundle, dir, full)
	}
}
