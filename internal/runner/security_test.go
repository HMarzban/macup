package runner

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRedactSecretsComprehensive(t *testing.T) {
	cases := []struct {
		name   string
		input  string
		secret string
	}{
		{"github_pat_standalone", "token=github_pat_11ABCDEF012345678901234567890", "github_pat_11ABCDEF012345678901234567890"},
		{"bearer_standalone", "Using Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.abc", "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.abc"},
		{"url_single_token", "git clone https://supersecrettoken1234567890@github.com/org/repo.git", "supersecrettoken1234567890"},
		{"query_api_key", "GET https://api.example.com/v1?api_key=mysecretapikey999&foo=1", "mysecretapikey999"},
		{"env_brew_token", "HOMEBREW_GITHUB_API_TOKEN=custom_opaque_token_xyz123", "custom_opaque_token_xyz123"},
		{"gitlab_pat", "glpat-abcdefghijklmnopqrst1234", "glpat-abcdefghijklmnopqrst1234"},
		{"pypi_token", "pypi-AgEIcHlwaS5vcmcCJDEyMzQ1Njc4OTA", "pypi-AgEIcHlwaS5vcmcCJDEyMzQ1Njc4OTA"},
		{"aws_sts", "ASIAIOSFODNN7EXAMPLE", "ASIAIOSFODNN7EXAMPLE"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := RedactSecrets(tc.input)
			if strings.Contains(got, tc.secret) {
				t.Errorf("RedactSecrets leaked %q in %q", tc.secret, got)
			}
		})
	}
}

func TestLookPathInRejectsCWDBinaryHijacking(t *testing.T) {
	tmp := t.TempDir()
	evilBin := filepath.Join(tmp, "evil-tool")
	if err := os.WriteFile(evilBin, []byte("#!/bin/sh\necho pwned\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	origWD, _ := os.Getwd()
	defer func() { _ = os.Chdir(origWD) }()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	if p, err := lookPathIn("evil-tool", ":/usr/bin:."); err == nil {
		t.Fatalf("lookPathIn resolved relative/CWD binary %q", p)
	}
}

func TestSendWebhookRejectsCleartextRemoteURL(t *testing.T) {
	err := SendWebhook(context.Background(), "http://hooks.example.com/notify", HookPayload{Event: "post_run"})
	if err == nil {
		t.Fatalf("expected SendWebhook to reject remote cleartext http:// URL")
	}
}

func TestBuildSudoLocalContentUncommentsAndAppendsSafely(t *testing.T) {
	commented := []byte("# sudo_local\n#auth       sufficient     pam_tid.so")
	out := string(BuildSudoLocalContent(commented, nil))
	if !pamTidRe.MatchString(out) || !strings.HasSuffix(out, "\n") {
		t.Fatalf("expected uncommented pam_tid.so with trailing newline, got %q", out)
	}
	noNewline := []byte("auth optional pam_reattach.so")
	out2 := string(BuildSudoLocalContent(noNewline, nil))
	if !strings.Contains(out2, "pam_reattach.so\nauth       sufficient     pam_tid.so\n") {
		t.Fatalf("expected clean newline separation before pam_tid.so, got %q", out2)
	}
}

func TestDisableTouchIDSafeAndPreservesCustomPAM(t *testing.T) {
	// 1. Touch ID-only sudo_local is removed cleanly for zero residue.
	dir1 := t.TempDir()
	if err := EnableTouchID(context.Background(), dir1, io.Discard); err != nil {
		t.Fatalf("EnableTouchID failed: %v", err)
	}
	if !TouchIDEnabled(dir1) {
		t.Fatal("expected TouchIDEnabled=true after EnableTouchID")
	}
	if err := DisableTouchID(context.Background(), dir1, io.Discard); err != nil {
		t.Fatalf("DisableTouchID failed: %v", err)
	}
	if TouchIDEnabled(dir1) {
		t.Fatal("expected TouchIDEnabled=false after DisableTouchID")
	}
	if _, err := os.Stat(filepath.Join(dir1, "sudo_local")); !os.IsNotExist(err) {
		t.Fatalf("expected Touch ID-only sudo_local to be removed, stat err=%v", err)
	}
	// Idempotent no-op when already disabled.
	if err := DisableTouchID(context.Background(), dir1, io.Discard); err != nil {
		t.Fatalf("expected idempotent no-op when already disabled, got: %v", err)
	}

	// 2. Preserves custom entries like pam_reattach.so while commenting out pam_tid.so.
	dir2 := t.TempDir()
	custom := "# custom\nauth       optional       pam_reattach.so\nauth       sufficient     pam_tid.so\n"
	if err := os.WriteFile(filepath.Join(dir2, "sudo_local"), []byte(custom), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := DisableTouchID(context.Background(), dir2, io.Discard); err != nil {
		t.Fatalf("DisableTouchID with custom PAM failed: %v", err)
	}
	if TouchIDEnabled(dir2) {
		t.Fatal("expected TouchIDEnabled=false after commenting out pam_tid.so")
	}
	gotBytes, err := os.ReadFile(filepath.Join(dir2, "sudo_local"))
	if err != nil {
		t.Fatalf("expected sudo_local to remain when other PAM lines exist: %v", err)
	}
	if !strings.Contains(string(gotBytes), "pam_reattach.so") {
		t.Fatalf("expected pam_reattach.so to be preserved, got %q", string(gotBytes))
	}

	// 3. Rejects symlinks.
	dir3 := t.TempDir()
	target := filepath.Join(dir3, "real")
	_ = os.WriteFile(target, []byte("auth sufficient pam_tid.so\n"), 0o600)
	_ = os.Symlink(target, filepath.Join(dir3, "sudo_local"))
	if err := DisableTouchID(context.Background(), dir3, io.Discard); err == nil {
		t.Fatal("expected DisableTouchID to reject symlinked sudo_local")
	}

	// 4. Refuses to touch /etc/pam.d/sudo when pam_tid.so lives there instead of sudo_local.
	dir4 := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir4, "sudo"), []byte("auth sufficient pam_tid.so\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := DisableTouchID(context.Background(), dir4, io.Discard); err == nil {
		t.Fatal("expected error instructing manual edit when pam_tid.so is in sudo rather than sudo_local")
	}
}

func TestCleanActivityLineStripsC1AndOSC(t *testing.T) {
	raw := "hello \x1b]52;c;YWJj\x07\u009b31mworld"
	got := CleanActivityLine(raw)
	if strings.ContainsAny(got, "\x1b\x07\u009b") || !strings.Contains(got, "hello") || !strings.Contains(got, "world") {
		t.Fatalf("CleanActivityLine failed to strip escapes: %q", got)
	}
}
