package runner

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRedactSecretsComprehensive(t *testing.T) {
	if len(secretRedactors) > 15 {
		t.Fatalf("secretRedactors has %d regexes, expected <= 15", len(secretRedactors))
	}
	rubygemsKey := "rubygems_" + strings.Repeat("0123456789abcdef", 3)
	cases := []struct {
		name   string
		input  string
		secret string
	}{
		{"github_pat_standalone", "token=github_pat_11ABCDEF012345678901234567890", "github_pat_11ABCDEF012345678901234567890"},
		{"bearer_standalone", "Using Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.abc", "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.abc"},
		{"url_single_token", "git clone https://supersecrettoken1234567890@github.com/org/repo.git", "supersecrettoken1234567890"},
		{"url_empty_user_basic_auth", "curl https://:emptyusersecret123@registry.example.com/pkg.tgz", "emptyusersecret123"},
		{"oci_basic_auth", "helm pull oci://ociuser:myocipass987@ghcr.io/org/chart", "myocipass987"},
		{"oci_empty_user_basic_auth", "helm pull oci://:myocipass654@ghcr.io/org/chart", "myocipass654"},
		{"query_api_key", "GET https://api.example.com/v1?api_key=mysecretapikey999&foo=1", "mysecretapikey999"},
		{"env_brew_token", "HOMEBREW_GITHUB_API_TOKEN=custom_opaque_token_xyz123", "custom_opaque_token_xyz123"},
		{"gitlab_pat", "glpat-abcdefghijklmnopqrst1234", "glpat-abcdefghijklmnopqrst1234"},
		{"pypi_token", "pypi-AgEIcHlwaS5vcmcCJDEyMzQ1Njc4OTA", "pypi-AgEIcHlwaS5vcmcCJDEyMzQ1Njc4OTA"},
		{"aws_sts", "ASIAIOSFODNN7EXAMPLE", "ASIAIOSFODNN7EXAMPLE"},
		{"rubygems_key", "gem push auth " + rubygemsKey + " done", rubygemsKey},
		{"gem_host_api_key", "GEM_HOST_API_KEY=gem_secret_token_9876", "gem_secret_token_9876"},
		{"nuget_api_key", "NUGET_API_KEY=oy2a1b2c3d4e5f6g7h8i9j0", "oy2a1b2c3d4e5f6g7h8i9j0"},
		{"composer_auth_plain", "COMPOSER_AUTH=opaque_composer_secret_123", "opaque_composer_secret_123"},
		{"composer_auth_json_quoted", `COMPOSER_AUTH='{"http-basic":{"repo.example.com":{"username":"u","password":"composer_json_secret"}}}'`, "composer_json_secret"},
		{"composer_auth_json_unquoted", `COMPOSER_AUTH={"github-oauth":{"github.com":"composer_unquoted_secret"}}`, "composer_unquoted_secret"},
		{"conda_token", "CONDA_TOKEN=conda_secret_abc123", "conda_secret_abc123"},
		{"anaconda_api_token", "ANACONDA_API_TOKEN=an-secret-token-xyz789", "an-secret-token-xyz789"},
		{"hex_api_key", "HEX_API_KEY=hex_secret_key_456", "hex_secret_key_456"},
		{"pub_token", "PUB_TOKEN=pub_secret_token_789", "pub_secret_token_789"},
		{"poetry_http_basic_password", "POETRY_HTTP_BASIC_CORP_PYPI_PASSWORD=poetry_secret_pass_321", "poetry_secret_pass_321"},
		{"poetry_pypi_token", "POETRY_PYPI_TOKEN_PYPI=opaque_poetry_pypi_secret_654", "opaque_poetry_pypi_secret_654"},
		{"uv_index_password", "UV_INDEX_PRIVATE_CORP_PASSWORD=uv_private_index_pass_987", "uv_private_index_pass_987"},
		{"azure_client_secret", "AZURE_CLIENT_SECRET=azure_secret_value_42", "azure_secret_value_42"},
		{"nix_access_tokens", "NIX_ACCESS_TOKENS=github.com=nix_opaque_secret_77", "nix_opaque_secret_77"},
		{"nix_conf_access_tokens", "access-tokens = github.com=nix_conf_secret_88", "nix_conf_secret_88"},
		{"npmrc_auth", "//registry.npmjs.org/:_auth=dXNlcjpzZWNyZXRwYXNz", "dXNlcjpzZWNyZXRwYXNz"},
		{"google_oauth_ya29", "token ya29.a0AfH6SMBx1234567890abcdefghij received", "ya29.a0AfH6SMBx1234567890abcdefghij"},
		{"header_x_api_key", "X-Api-Key: secret_x_api_key_value_123", "secret_x_api_key_value_123"},
		{"header_x_auth_token", "X-Auth-Token: secret_x_auth_token_456", "secret_x_auth_token_456"},
		{"header_private_token", "Private-Token: secret_private_token_789", "secret_private_token_789"},
		{"azure_account_key", "DefaultEndpointsProtocol=https;AccountName=demo;AccountKey=AbCdEfGhIjKlMnOpQrStUvWxYz012345==;EndpointSuffix=core.windows.net", "AbCdEfGhIjKlMnOpQrStUvWxYz012345=="},
		{"azure_sas", "https://demo.blob.core.windows.net/c?SharedAccessSignature=sv=2022-11-02&ss=bfqt&sig=mysecretazuresas123;foo", "mysecretazuresas123"},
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

func TestSendWebhookSecurityAndLoopback(t *testing.T) {
	clearProxyEnv(t)

	// 1. Remote cleartext http:// URL is rejected.
	if err := SendWebhook(context.Background(), "http://hooks.example.com/notify", HookPayload{Event: "post_run"}); err == nil {
		t.Fatalf("expected SendWebhook to reject remote cleartext http:// URL")
	}

	// 2. Invalid/SSRF URLs are rejected up front BEFORE Pushover env secret checks.
	t.Setenv("MACUP_PUSHOVER_TOKEN", "")
	t.Setenv("MACUP_PUSHOVER_USER", "")
	for _, bad := range []string{
		"https://169.254.169.254/hook",
		"https://user:topsecret@api.pushover.net/1/messages.json",
		"https://printer.local/hook",
		"https://127.0.0.2/hook",
	} {
		err := SendWebhookWithFormat(context.Background(), bad, "pushover", HookPayload{Event: "post_run"})
		if err == nil {
			t.Fatalf("expected invalid webhook URL %q to be rejected", bad)
		}
		if strings.Contains(err.Error(), "MACUP_PUSHOVER") {
			t.Fatalf("URL validation must run before Pushover secret lookup for %q; got %v", bad, err)
		}
		if strings.Contains(err.Error(), "topsecret") {
			t.Fatalf("webhook URL error leaked userinfo secret: %v", err)
		}
	}

	// 3. Local loopback receiver succeeds when HTTP_PROXY is unset.
	var hookGot atomic.Int32
	hookSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hookGot.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer hookSrv.Close()
	if err := SendWebhook(context.Background(), hookSrv.URL, HookPayload{Event: "post_run", Result: "ok"}); err != nil {
		t.Fatalf("expected local loopback SendWebhook to succeed, got: %v", err)
	}
	if hookGot.Load() != 1 {
		t.Fatalf("expected 1 webhook delivery, got %d", hookGot.Load())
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

func TestCleanActivityLineRedactsAndSanitizes(t *testing.T) {
	// C1 and OSC stripping.
	raw := "hello \x1b]52;c;YWJj\x07\u009b31mworld"
	if got := CleanActivityLine(raw); strings.ContainsAny(got, "\x1b\x07\u009b") || !strings.Contains(got, "hello") || !strings.Contains(got, "world") {
		t.Fatalf("CleanActivityLine failed to strip escapes: %q", got)
	}

	pad := strings.Repeat("p", 145)
	cases := []struct {
		name   string
		raw    string
		secret string
		frag   string
	}{
		{
			name:   "url_basic_auth_crossing_160",
			raw:    strings.Repeat("a", 140) + " https://alice:supersecretpassword123@registry.example.com/pkg",
			secret: "supersecretpassword123",
			frag:   "supersecret",
		},
		{
			name:   "github_pat_crossing_160",
			raw:    strings.Repeat("x", 150) + " github_pat_11ABCDEF012345678901234567890",
			secret: "github_pat_11ABCDEF012345678901234567890",
			frag:   "11ABCDEF",
		},
		{
			name:   "ghp_token_crossing_160",
			raw:    pad + " token ghp_1234567890abcdefghij1234567890",
			secret: "ghp_1234567890abcdefghij1234567890",
			frag:   "ghp_1234",
		},
		{
			name:   "empty_user_url_secret_crossing_160",
			raw:    pad + " https://:verysecretcred987654@registry.example.com/pkg.tgz",
			secret: "verysecretcred987654",
			frag:   "verysec",
		},
		{
			name:   "aws_secret_env_crossing_160",
			raw:    pad + " AWS_SECRET_ACCESS_KEY=SuperSecretAwsKeyValue1234567890",
			secret: "SuperSecretAwsKeyValue1234567890",
			frag:   "SuperSec",
		},
		{
			name:   "ansi_wrapped_ghp_token_and_emoji",
			raw:    "==> Downloading \x1b[32mghp_abcdefghijklmnopqrst1234567890\x1b[0m \U0001F680",
			secret: "ghp_abcdefghijklmnopqrst1234567890",
			frag:   "ghp_abcd",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := CleanActivityLine(tc.raw)
			if len([]rune(got)) > 160 {
				t.Fatalf("CleanActivityLine length = %d runes, want <= 160", len([]rune(got)))
			}
			if strings.Contains(got, tc.secret) || strings.Contains(got, tc.frag) {
				t.Fatalf("CleanActivityLine leaked secret/fragment %q in %q", tc.frag, got)
			}
			if strings.ContainsAny(got, "\x1b\x07\u009b") {
				t.Fatalf("CleanActivityLine retained control bytes: %q", got)
			}
		})
	}

	if got := CleanActivityLine("###### 100.0%"); got != "" {
		t.Errorf("expected progress noise to be dropped, got %q", got)
	}
	if got := CleanActivityLine("==> ✔ Updating Homebrew"); got != "Updating Homebrew" {
		t.Errorf("unexpected prefix trim result: %q", got)
	}
}

func TestExecRunnerLookPathRejectsRelativeAndCWD(t *testing.T) {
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

	r := NewExecRunner([]string{"PATH=:/usr/bin:.:/usr/bin"})
	if p, err := r.LookPath("evil-tool"); err == nil {
		t.Fatalf("LookPath resolved CWD binary %q", p)
	}
	if p, err := r.LookPath("./evil-tool"); err == nil {
		t.Fatalf("LookPath resolved relative path binary %q", p)
	}
	if p, err := r.LookPath("/bin/sh"); err != nil || p != "/bin/sh" {
		t.Fatalf("LookPath failed on absolute /bin/sh: %q, %v", p, err)
	}

	// SetBaseEnv rebuilds cache and resolves binaries in new absolute PATH.
	r.SetBaseEnv([]string{"PATH=" + tmp + ":" + tmp})
	p, err := r.LookPath("evil-tool")
	if err != nil || p != evilBin {
		t.Fatalf("LookPath after SetBaseEnv = (%q, %v), want %q", p, err, evilBin)
	}

	// Runner without PATH in baseEnv tracks dynamic os.Getenv("PATH") updates.
	dyn := NewExecRunner([]string{"HOME=" + tmp})
	t.Setenv("PATH", "/usr/bin")
	if _, err := dyn.LookPath("evil-tool"); err == nil {
		t.Fatal("expected evil-tool missing when PATH=/usr/bin")
	}
	t.Setenv("PATH", tmp)
	if p2, err := dyn.LookPath("evil-tool"); err != nil || p2 != evilBin {
		t.Fatalf("dynamic LookPath after PATH change = (%q, %v), want %q", p2, err, evilBin)
	}
}

func TestPrepareNeutralWorkDir(t *testing.T) {
	// 1. Safe user-owned 0700 TMPDIR creates an empty 0700 ephemeral macup-cwd-* dir cleaned by cleanup().
	safeTmp := filepath.Join(t.TempDir(), "private-tmp")
	if err := os.Mkdir(safeTmp, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", safeTmp)
	dir, cleanup := PrepareNeutralWorkDir(t.TempDir())
	if dir == "" || !strings.HasPrefix(dir, safeTmp) {
		t.Fatalf("expected neutral workdir under %q, got %q", safeTmp, dir)
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Fatalf("expected 0700 neutral workdir, err=%v mode=%v", err, info.Mode())
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("expected empty neutral workdir, err=%v entries=%v", err, entries)
	}
	cleanup()
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("expected cleanup to remove %q, stat err=%v", dir, err)
	}

	// 2. World-writable 0777 TMPDIR falls back to 0700 <stateDir>/cwd.
	looseTmp := filepath.Join(t.TempDir(), "loose-tmp")
	if err := os.Mkdir(looseTmp, 0o777); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(looseTmp, 0o777)
	t.Setenv("TMPDIR", looseTmp)
	stateDir := t.TempDir()
	fbDir, fbCleanup := PrepareNeutralWorkDir(stateDir)
	defer fbCleanup()
	wantFB := filepath.Join(stateDir, "cwd")
	if fbDir != wantFB {
		t.Fatalf("expected fallback workdir %q, got %q", wantFB, fbDir)
	}
	fbInfo, err := os.Lstat(fbDir)
	if err != nil || fbInfo.Mode().Perm() != 0o700 {
		t.Fatalf("expected 0700 fallback dir, err=%v mode=%v", err, fbInfo.Mode())
	}

	// 3. Symlinked TMPDIR also falls back to 0700 <stateDir>/cwd.
	realTmp := filepath.Join(t.TempDir(), "real-tmp")
	if err := os.Mkdir(realTmp, 0o700); err != nil {
		t.Fatal(err)
	}
	symTmp := filepath.Join(t.TempDir(), "sym-tmp")
	if err := os.Symlink(realTmp, symTmp); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", symTmp)
	stateDir2 := t.TempDir()
	fbDir2, fbCleanup2 := PrepareNeutralWorkDir(stateDir2)
	defer fbCleanup2()
	if fbDir2 != filepath.Join(stateDir2, "cwd") {
		t.Fatalf("expected symlinked TMPDIR fallback %q, got %q", filepath.Join(stateDir2, "cwd"), fbDir2)
	}

	// 4. Symlinked and regular-file <stateDir>/cwd fallbacks are rejected cleanly.
	symState := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(symState, "cwd")); err != nil {
		t.Fatal(err)
	}
	if gotDir, _ := PrepareNeutralWorkDir(symState); gotDir != "" {
		t.Fatalf("expected empty dir for symlinked fallback cwd, got %q", gotDir)
	}

	fileState := t.TempDir()
	if err := os.WriteFile(filepath.Join(fileState, "cwd"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if gotDir, _ := PrepareNeutralWorkDir(fileState); gotDir != "" {
		t.Fatalf("expected empty dir for regular-file fallback cwd, got %q", gotDir)
	}
}
