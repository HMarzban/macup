package automate

import (
	"context"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/runner"
)

// extractPlistEnvDict parses the EnvironmentVariables <dict> from a generated launchd plist
// preserving key order so tests can assert strict deterministic sorting and XML unescaping.
func extractPlistEnvDict(t *testing.T, plistXML string) (keys []string, vals map[string]string) {
	t.Helper()
	dec := xml.NewDecoder(strings.NewReader(plistXML))
	vals = make(map[string]string)
	depth := 0
	awaitEnvDict := false
	inEnvDict := false
	envDepth := 0
	var curKey string

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("xml.Decoder error: %v\nplist:\n%s", err, plistXML)
		}
		switch el := tok.(type) {
		case xml.StartElement:
			switch el.Name.Local {
			case "dict":
				depth++
				if awaitEnvDict {
					awaitEnvDict = false
					inEnvDict = true
					envDepth = depth
				}
			case "key":
				var text string
				if err := dec.DecodeElement(&text, &el); err != nil {
					t.Fatalf("decode <key>: %v", err)
				}
				if !inEnvDict && depth == 1 && text == "EnvironmentVariables" {
					awaitEnvDict = true
				} else if inEnvDict && depth == envDepth {
					curKey = text
				}
			case "string":
				var text string
				if err := dec.DecodeElement(&text, &el); err != nil {
					t.Fatalf("decode <string>: %v", err)
				}
				if inEnvDict && depth == envDepth && curKey != "" {
					keys = append(keys, curKey)
					vals[curKey] = text
					curKey = ""
				}
			}
		case xml.EndElement:
			if el.Name.Local == "dict" {
				if inEnvDict && depth == envDepth {
					inEnvDict = false
				}
				depth--
			}
		}
	}
	return keys, vals
}

func TestInstallAgentAndWithEnvPermissionsAndLaunchctl(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	t.Setenv("MACUP_LAUNCHAGENTS_DIR", "")

	binPath := filepath.Join(tmpHome, ".local", "bin", "macup")
	if err := os.MkdirAll(filepath.Dir(binPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	logDir := filepath.Join(tmpHome, "logs")

	mr := &mockRunner{}
	extra := map[string]string{
		"HOMEBREW_API_DOMAIN": "https://mirror.corp.example/api",
		"CARGO_HOME":          filepath.Join(tmpHome, "cargo"),
	}

	if err := InstallAgent(context.Background(), mr, binPath, logDir, extra); err != nil {
		t.Fatalf("InstallAgent failed: %v", err)
	}

	wantPlist := filepath.Join(tmpHome, "Library", "LaunchAgents", AgentLabel+".plist")
	if got := PlistPath(); got != wantPlist {
		t.Fatalf("PlistPath() = %q, want %q", got, wantPlist)
	}
	st, err := os.Lstat(wantPlist)
	if err != nil {
		t.Fatalf("Lstat(%q): %v", wantPlist, err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("plist permissions = %o, want 0600", st.Mode().Perm())
	}
	logSt, err := os.Lstat(logDir)
	if err != nil || logSt.Mode().Perm() != 0o700 {
		t.Fatalf("logDir permissions = %v (err=%v), want 0700", logSt, err)
	}

	raw, err := os.ReadFile(wantPlist)
	if err != nil {
		t.Fatal(err)
	}
	_, envVals := extractPlistEnvDict(t, string(raw))
	if envVals["HOMEBREW_API_DOMAIN"] != "https://mirror.corp.example/api" {
		t.Errorf("plist missing HOMEBREW_API_DOMAIN, got %+v", envVals)
	}
	if envVals["CARGO_HOME"] != filepath.Join(tmpHome, "cargo") {
		t.Errorf("plist missing CARGO_HOME, got %+v", envVals)
	}

	calls := mr.recordedCalls()
	if len(calls) != 3 {
		t.Fatalf("expected 3 launchctl calls (bootout/enable/bootstrap), got %v", calls)
	}
	if !strings.HasPrefix(calls[0], "/bin/launchctl bootout ") ||
		!strings.HasPrefix(calls[1], "/bin/launchctl enable ") ||
		!strings.HasPrefix(calls[2], "/bin/launchctl bootstrap ") ||
		!strings.HasSuffix(calls[2], wantPlist) {
		t.Fatalf("unexpected launchctl call sequence: %v", calls)
	}

	// Also verify InstallAgent with nil extraEnv, MACUP_LAUNCHAGENTS_DIR override, and bootstrap error propagation.
	customAgentsDir := filepath.Join(tmpHome, "CustomAgents")
	t.Setenv("MACUP_LAUNCHAGENTS_DIR", customAgentsDir)
	failMR := &mockRunner{
		handler: func(spec runner.CmdSpec) runner.Result {
			if len(spec.Args) > 0 && spec.Args[0] == "bootstrap" {
				return runner.Result{ExitCode: 5, Output: "bootstrap failed"}
			}
			return runner.Result{ExitCode: 0}
		},
	}
	if err := InstallAgent(context.Background(), failMR, binPath, logDir, nil); err == nil || !strings.Contains(err.Error(), "bootstrap failed") {
		t.Fatalf("expected InstallAgent bootstrap error, got: %v", err)
	}
	customPlist := filepath.Join(customAgentsDir, AgentLabel+".plist")
	// A failed first install leaves nothing for launchd to load at the next login.
	if _, err := os.Lstat(customPlist); !os.IsNotExist(err) {
		t.Fatalf("expected no plist after a failed install, lstat err=%v", err)
	}
}

func TestBuildLaunchdPlistCanonicalPathSortingAndEscaping(t *testing.T) {
	tmpHome := t.TempDir()
	t.Setenv("HOME", tmpHome)
	logDir := filepath.Join(tmpHome, "logs&<dir>")

	// 1. Workbrew binary path includes /opt/workbrew/bin AND user bins.
	wbPlist := BuildLaunchdPlist("/opt/workbrew/bin/macup", logDir, nil)
	_, wbEnv := extractPlistEnvDict(t, wbPlist)
	wbPath := wbEnv["PATH"]
	if !strings.HasPrefix(wbPath, "/opt/workbrew/bin:") {
		t.Errorf("Workbrew PATH should start with /opt/workbrew/bin:, got %q", wbPath)
	}
	for _, wantDir := range []string{
		filepath.Join(tmpHome, ".local", "bin"),
		filepath.Join(tmpHome, ".cargo", "bin"),
		filepath.Join(tmpHome, ".bun", "bin"),
		"/usr/local/go/bin",
	} {
		if !strings.Contains(":"+wbPath+":", ":"+wantDir+":") {
			t.Errorf("Workbrew PATH missing %q in %q", wantDir, wbPath)
		}
	}

	// 2. Non-Homebrew custom binary STILL includes user bins + /usr/local/go/bin,
	// ignores PATH override, sorts XML keys deterministically, escapes XML metacharacters, and drops secrets/invalid keys.
	extra := map[string]string{
		"PATH":           "/tmp/attacker-path",
		"Z_KEY":          "z-val",
		"A_KEY":          `a&b<c>"d"'e'`,
		"M_KEY":          "middle\x00\x07val",
		"1INVALID":       "drop-me",
		"BAD-NAME":       "drop-me",
		"EMPTY_VAL":      "   \x00  ",
		"SECRET_DROP":    "ghp_1234567890abcdefghij1234567890",
		"CRED_URL_DROP":  "https://alice:topsecret@mirror.corp.example/api",
		"HOMEBREW_CASK":  "--appdir=/Applications",
		"CARGO_HOME":     filepath.Join(tmpHome, ".cargo"),
		"SSL_CERT_FILE":  filepath.Join(tmpHome, "corp-ca.pem"),
		"B_CUSTOM_ROUTE": "https://mirror.corp.example/path",
	}
	plist1 := BuildLaunchdPlist(filepath.Join(tmpHome, ".local", "bin", "macup"), logDir, extra)
	plist2 := BuildLaunchdPlist(filepath.Join(tmpHome, ".local", "bin", "macup"), logDir, extra)
	if plist1 != plist2 {
		t.Fatalf("BuildLaunchdPlist is non-deterministic across calls")
	}

	keys, envVals := extractPlistEnvDict(t, plist1)
	if !sort.StringsAreSorted(keys) {
		t.Fatalf("EnvironmentVariables keys are not sorted: %v", keys)
	}
	if strings.Contains(envVals["PATH"], "attacker-path") {
		t.Fatalf("extraEnv must not overwrite canonical PATH, got %q", envVals["PATH"])
	}
	for _, wantDir := range []string{
		filepath.Join(tmpHome, ".local", "bin"),
		filepath.Join(tmpHome, ".cargo", "bin"),
		filepath.Join(tmpHome, ".bun", "bin"),
		"/usr/local/go/bin",
	} {
		if !strings.Contains(":"+envVals["PATH"]+":", ":"+wantDir+":") {
			t.Errorf("non-Homebrew PATH missing %q in %q", wantDir, envVals["PATH"])
		}
	}
	if envVals["A_KEY"] != `a&b<c>"d"'e'` {
		t.Errorf("XML escape/unescape mismatch for A_KEY: got %q", envVals["A_KEY"])
	}
	if envVals["M_KEY"] != "middleval" {
		t.Errorf("expected control bytes stripped in M_KEY, got %q", envVals["M_KEY"])
	}
	for _, dropped := range []string{"1INVALID", "BAD-NAME", "EMPTY_VAL", "SECRET_DROP", "CRED_URL_DROP"} {
		if _, ok := envVals[dropped]; ok {
			t.Errorf("expected %q to be dropped from plist env, got %q", dropped, envVals[dropped])
		}
	}
	if strings.Contains(plist1, "topsecret") || strings.Contains(plist1, "ghp_1234567890") {
		t.Fatalf("secret leaked into generated plist XML")
	}
}

func TestCaptureLaunchdEnvAllowlistAndSecretRejection(t *testing.T) {
	tmp := t.TempDir()
	caFile := filepath.Join(tmp, "corp-ca.pem")
	if err := os.WriteFile(caFile, []byte("ca"), 0o600); err != nil {
		t.Fatal(err)
	}
	caDir := filepath.Join(tmp, "certs.d")
	if err := os.Mkdir(caDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cargoDir := filepath.Join(tmp, "cargo")
	if err := os.Mkdir(cargoDir, 0o700); err != nil {
		t.Fatal(err)
	}
	nvmDir := filepath.Join(tmp, "nvm")
	if err := os.Mkdir(nvmDir, 0o700); err != nil {
		t.Fatal(err)
	}
	helmCfg := filepath.Join(tmp, "repositories.yaml")
	if err := os.WriteFile(helmCfg, []byte("repositories: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	environ := []string{
		// Allowlisted CA paths (must exist and be absolute).
		"SSL_CERT_FILE=" + caFile,
		"SSL_CERT_DIR=" + caDir,
		"NODE_EXTRA_CA_CERTS=" + filepath.Join(tmp, "missing-ca.pem"), // missing -> skipped
		"CURL_CA_BUNDLE=relative/ca.pem",                              // relative -> skipped
		"GIT_SSL_CAINFO=/",                                            // root '/' -> skipped

		// Allowlisted routing keys (valid).
		"HOMEBREW_API_DOMAIN=https://mirror.corp.example/api",
		"HOMEBREW_BOTTLE_DOMAIN=https://mirror.corp.example/bottles",
		"HOMEBREW_CASK_OPTS=--appdir=/Applications",
		"GOPRIVATE=github.com/myorg/*\x07", // control byte stripped cleanly
		"NO_PROXY=.corp.example,10.0.0.0/8",

		// Allowlisted toolchain roots (valid vs invalid).
		"CARGO_HOME=" + cargoDir,
		"NVM_DIR=" + nvmDir,
		"HELM_REPOSITORY_CONFIG=" + helmCfg,
		"PYENV_ROOT=" + caFile, // file instead of dir -> skipped
		"RBENV_ROOT=/",         // root '/' -> skipped

		// Secret env vars (NOT allowlisted -> silently excluded).
		"GITHUB_TOKEN=ghp_1234567890abcdefghij1234567890",
		"HOMEBREW_GITHUB_API_TOKEN=github_pat_11ABCDEF012345678901234567890",
		"AWS_SECRET_ACCESS_KEY=SuperSecretAwsKey1234567890",
		"NPM_TOKEN=npm_1234567890abcdefghij1234567890",

		// Transient proxy env vars (never persisted into plist).
		"HTTPS_PROXY=http://proxy.corp.example:8080",
		"https_proxy=http://proxy.corp.example:8080",
		"HTTP_PROXY=http://proxy.corp.example:8080",
		"http_proxy=http://proxy.corp.example:8080",
		"ALL_PROXY=socks5://proxy.corp.example:1080",
		"all_proxy=socks5://proxy.corp.example:1080",

		// Allowlisted routing keys with unsafe values -> rejected WITH warnings.
		"HOMEBREW_ARTIFACT_DOMAIN=https://user:pass@mirror.corp.example/artifacts",
		"MACUP_BREW=https://mirror.corp.example/brew?token=abc",
		"MACUP_CONFIG=ghp_1234567890abcdefghij1234567890",
		"GONOPROXY=https://mirror.corp.example/go?sig=123",
	}

	got, warnings := CaptureLaunchdEnv(environ)

	wantKept := map[string]string{
		"SSL_CERT_FILE":          caFile,
		"SSL_CERT_DIR":           caDir,
		"HOMEBREW_API_DOMAIN":    "https://mirror.corp.example/api",
		"HOMEBREW_BOTTLE_DOMAIN": "https://mirror.corp.example/bottles",
		"HOMEBREW_CASK_OPTS":     "--appdir=/Applications",
		"GOPRIVATE":              "github.com/myorg/*",
		"NO_PROXY":               ".corp.example,10.0.0.0/8",
		"CARGO_HOME":             cargoDir,
		"NVM_DIR":                nvmDir,
		"HELM_REPOSITORY_CONFIG": helmCfg,
	}
	if !reflect.DeepEqual(got, wantKept) {
		t.Fatalf("CaptureLaunchdEnv() =\n%#v\nwant:\n%#v", got, wantKept)
	}

	// Verify warnings were emitted for the unsafe allowlisted values.
	joinedWarn := strings.Join(warnings, "\n")
	for _, key := range []string{"HOMEBREW_ARTIFACT_DOMAIN", "MACUP_BREW", "MACUP_CONFIG", "GONOPROXY"} {
		if !strings.Contains(joinedWarn, key) {
			t.Errorf("expected warning mentioning %q, got warnings:\n%s", key, joinedWarn)
		}
	}

	// Specifically verify query-param rejection on a domain URL key without RedactSecrets triggering first.
	got2, warn2 := CaptureLaunchdEnv([]string{
		"HOMEBREW_API_DOMAIN=https://mirror.corp.example/api?env=prod",
		"HOMEBREW_BOTTLE_DOMAIN=https://alice@mirror.corp.example/bottles",
	})
	if len(got2) != 0 {
		t.Fatalf("expected userinfo and query-param domain URLs rejected, got %+v", got2)
	}
	if len(warn2) != 2 {
		t.Fatalf("expected 2 warnings for unsafe domain URLs, got %v", warn2)
	}
}
