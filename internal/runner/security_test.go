package runner

import (
	"context"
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

func TestCleanActivityLineStripsC1AndOSC(t *testing.T) {
	raw := "hello \x1b]52;c;YWJj\x07\u009b31mworld"
	got := CleanActivityLine(raw)
	if strings.ContainsAny(got, "\x1b\x07\u009b") || !strings.Contains(got, "hello") || !strings.Contains(got, "world") {
		t.Fatalf("CleanActivityLine failed to strip escapes: %q", got)
	}
}
