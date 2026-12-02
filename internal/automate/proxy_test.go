package automate

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/HMarzban/macup/internal/runner"
)

func TestParseScutilProxyAndDetectMacOSProxyEnv(t *testing.T) {
	t.Run("both_http_and_https_with_exceptions_and_nested_dict", func(t *testing.T) {
		sample := `<dictionary> {
  ExceptionsList : <array> {
    0 : *.local
    1 : 169.254/16
    2 : corp.internal
    3 : *.local
    4 : bad host with space
    5 : evil;cmd
  }
  FTPPassive : 1
  HTTPEnable : 1
  HTTPPort : 8080
  HTTPProxy : proxy.corp.example
  HTTPSEnable : 1
  HTTPSPort : 8443
  HTTPSProxy : 10.20.30.40
  __SCOPED__ : <dictionary> {
    en0 : <dictionary> {
      HTTPProxy : should-be-ignored.invalid
      HTTPPort : 9999
    }
  }
}`
		got := ParseScutilProxy(sample)
		want := []string{
			"HTTPS_PROXY=http://10.20.30.40:8443",
			"HTTP_PROXY=http://proxy.corp.example:8080",
			"NO_PROXY=*.local,169.254/16,corp.internal",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("ParseScutilProxy() = %v, want %v", got, want)
		}
	})

	t.Run("ipv6_and_single_scheme_only", func(t *testing.T) {
		sample := `<dictionary> {
  HTTPEnable : 0
  HTTPPort : 8080
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 3128
  HTTPSProxy : [fd00::1]
}`
		got := ParseScutilProxy(sample)
		want := []string{"HTTPS_PROXY=http://[fd00::1]:3128"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("ParseScutilProxy(ipv6) = %v, want %v", got, want)
		}
	})

	t.Run("disabled_and_malformed_entries_ignored", func(t *testing.T) {
		disabled := `<dictionary> {
  ExceptionsList : <array> {
    0 : *.local
  }
  HTTPEnable : 0
  HTTPPort : 8080
  HTTPProxy : proxy.corp.example
  HTTPSEnable : 0
  HTTPSPort : 8443
  HTTPSProxy : proxy.corp.example
}`
		if got := ParseScutilProxy(disabled); len(got) != 0 {
			t.Fatalf("disabled proxies must return empty slice, got %v", got)
		}

		for _, malformed := range []string{
			"",
			"garbage without braces",
			"<dictionary> {\n HTTPSEnable : 1\n HTTPSProxy : user:pass@proxy.corp\n HTTPSPort : 8080\n}",
			"<dictionary> {\n HTTPSEnable : 1\n HTTPSProxy : proxy.corp;id\n HTTPSPort : 8080\n}",
			"<dictionary> {\n HTTPSEnable : 1\n HTTPSProxy : fe80::1%en0\n HTTPSPort : 8080\n}",
			"<dictionary> {\n HTTPSEnable : 1\n HTTPSProxy : proxy.corp\n HTTPSPort : 70000\n}",
			"<dictionary> {\n HTTPSEnable : 1\n HTTPSProxy : proxy.corp\n HTTPSPort : 0\n}",
			"<dictionary> {\n HTTPSEnable : 1\n HTTPSProxy : -bad.corp\n HTTPSPort : 8080\n}",
		} {
			if got := ParseScutilProxy(malformed); len(got) != 0 {
				t.Errorf("malformed scutil input should return empty, got %v for:\n%s", got, malformed)
			}
		}
	})

	t.Run("detect_macos_proxy_env_runner_and_overrides", func(t *testing.T) {
		for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy"} {
			t.Setenv(k, "")
		}

		scutilOut := `<dictionary> {
  ExceptionsList : <array> {
    0 : *.local
  }
  HTTPSEnable : 1
  HTTPSPort : 8080
  HTTPSProxy : proxy.corp.example
}`
		mr := &mockRunner{
			handler: func(spec runner.CmdSpec) runner.Result {
				if spec.Name == "/usr/sbin/scutil" && len(spec.Args) == 1 && spec.Args[0] == "--proxy" {
					return runner.Result{ExitCode: 0, Output: scutilOut}
				}
				return runner.Result{ExitCode: 1}
			},
		}

		// 1. No env vars set -> returns HTTPS_PROXY and NO_PROXY from scutil.
		got := DetectMacOSProxyEnv(context.Background(), mr)
		want := []string{"HTTPS_PROXY=http://proxy.corp.example:8080", "NO_PROXY=*.local"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("DetectMacOSProxyEnv() = %v, want %v", got, want)
		}

		// 2. Existing NO_PROXY is preserved (stripped from returned slice).
		t.Setenv("NO_PROXY", ".mycorp.internal")
		got2 := DetectMacOSProxyEnv(context.Background(), mr)
		want2 := []string{"HTTPS_PROXY=http://proxy.corp.example:8080"}
		if !reflect.DeepEqual(got2, want2) {
			t.Fatalf("DetectMacOSProxyEnv(with NO_PROXY) = %v, want %v", got2, want2)
		}

		// 3. Existing HTTPS_PROXY short-circuits without invoking scutil.
		mr2 := &mockRunner{}
		t.Setenv("HTTPS_PROXY", "http://explicit.proxy:8080")
		if got3 := DetectMacOSProxyEnv(context.Background(), mr2); got3 != nil {
			t.Fatalf("expected nil when HTTPS_PROXY already set, got %v", got3)
		}
		if len(mr2.recordedCalls()) != 0 {
			t.Fatalf("expected 0 scutil calls when HTTPS_PROXY already set, got %v", mr2.recordedCalls())
		}

		// 4. Nil runner and failing scutil return nil safely.
		t.Setenv("HTTPS_PROXY", "")
		if got4 := DetectMacOSProxyEnv(context.Background(), nil); got4 != nil {
			t.Fatalf("expected nil for nil runner, got %v", got4)
		}
		failMR := &mockRunner{handler: func(runner.CmdSpec) runner.Result { return runner.Result{ExitCode: 1} }}
		if got5 := DetectMacOSProxyEnv(context.Background(), failMR); got5 != nil {
			t.Fatalf("expected nil for failing scutil, got %v", got5)
		}
	})
}

func TestParseScutilPACURLAndDetectMacOSPACURL(t *testing.T) {
	t.Run("enabled_http_and_https_with_userinfo_query_fragment_stripped", func(t *testing.T) {
		sample := `<dictionary> {
  ExceptionsList : <array> {
    0 : *.local
  }
  ProxyAutoConfigEnable : 1
  ProxyAutoConfigURLString : https://user:secret@pac.corp.internal/proxy.pac?token=abc#frag
  __SCOPED__ : <dictionary> {
    en0 : <dictionary> {
      ProxyAutoConfigEnable : 1
      ProxyAutoConfigURLString : http://scoped-should-not-win.invalid/other.pac
    }
  }
}`
		got := ParseScutilPACURL(sample)
		want := "https://pac.corp.internal/proxy.pac"
		if got != want {
			t.Fatalf("ParseScutilPACURL() = %q, want %q", got, want)
		}
		for _, leak := range []string{"user", "secret", "token", "abc", "frag", "scoped"} {
			if strings.Contains(got, leak) {
				t.Errorf("sanitized PAC URL leaked %q: %q", leak, got)
			}
		}

		withPort := "<dictionary> {\n  ProxyAutoConfigEnable : 1\n  ProxyAutoConfigURLString : http://wpad.corp.example:8080/wpad.dat?env=prod\n}"
		if got2 := ParseScutilPACURL(withPort); got2 != "http://wpad.corp.example:8080/wpad.dat" {
			t.Fatalf("ParseScutilPACURL(withPort) = %q, want http://wpad.corp.example:8080/wpad.dat", got2)
		}

		ipv6 := "<dictionary> {\n  ProxyAutoConfigEnable : 1\n  ProxyAutoConfigURLString : http://[fd00::1]:3128/proxy.pac\n}"
		if got3 := ParseScutilPACURL(ipv6); got3 != "http://[fd00::1]:3128/proxy.pac" {
			t.Fatalf("ParseScutilPACURL(ipv6) = %q, want http://[fd00::1]:3128/proxy.pac", got3)
		}

		pathSecret := "<dictionary> {\n  ProxyAutoConfigEnable : 1\n  ProxyAutoConfigURLString : https://pac.corp.internal/ghp_1234567890abcdefghij1234567890/proxy.pac\n}"
		got4 := ParseScutilPACURL(pathSecret)
		if strings.Contains(got4, "ghp_1234567890") || !strings.Contains(got4, "[REDACTED_GH_TOKEN]") {
			t.Fatalf("ParseScutilPACURL(pathSecret) did not redact embedded token: %q", got4)
		}

		ctrlChar := "<dictionary> {\n  ProxyAutoConfigEnable : 1\n  ProxyAutoConfigURLString : https://pac.corp.internal/proxy\x07.pac\n}"
		if got5 := ParseScutilPACURL(ctrlChar); got5 != "https://pac.corp.internal/proxy.pac" {
			t.Fatalf("ParseScutilPACURL(ctrlChar) = %q, want https://pac.corp.internal/proxy.pac", got5)
		}
	})

	t.Run("disabled_missing_and_nested_only_return_empty", func(t *testing.T) {
		cases := []string{
			"",
			"<dictionary> {\n  ProxyAutoConfigEnable : 0\n  ProxyAutoConfigURLString : https://pac.corp.internal/proxy.pac\n}",
			"<dictionary> {\n  ProxyAutoConfigEnable : 1\n}",
			"<dictionary> {\n  ProxyAutoConfigEnable : 1\n  ProxyAutoConfigURLString :   \n}",
			"<dictionary> {\n  ProxyAutoConfigURLString : https://pac.corp.internal/proxy.pac\n}",
			`<dictionary> {
  ProxyAutoConfigEnable : 0
  __SCOPED__ : <dictionary> {
    en0 : <dictionary> {
      ProxyAutoConfigEnable : 1
      ProxyAutoConfigURLString : https://nested-only.corp.internal/proxy.pac
    }
  }
}`,
		}
		for _, in := range cases {
			if got := ParseScutilPACURL(in); got != "" {
				t.Errorf("expected empty string, got %q for:\n%s", got, in)
			}
		}
	})

	t.Run("invalid_scheme_whitespace_ansi_or_garbage_returns_configured", func(t *testing.T) {
		badURLs := []string{
			"file:///etc/proxy.pac",
			"javascript:alert(1)",
			"ftp://pac.corp.internal/proxy.pac",
			"not-a-valid-url",
			"https://",
			"https://pac.corp.internal/my proxy.pac",
			"https://pac.corp.internal/proxy.pac\x1b[31m",
			"https://pac.corp.internal:99999/proxy.pac",
			"https://pac.corp.internal:abc/proxy.pac",
			"https://bad_host/proxy.pac",
		}
		for _, raw := range badURLs {
			in := "<dictionary> {\n  ProxyAutoConfigEnable : 1\n  ProxyAutoConfigURLString : " + raw + "\n}"
			if got := ParseScutilPACURL(in); got != "configured" {
				t.Errorf("ParseScutilPACURL(%q) = %q, want \"configured\"", raw, got)
			}
		}
	})

	t.Run("detect_macos_pac_url_with_fake_runner", func(t *testing.T) {
		scutilOut := `<dictionary> {
  ProxyAutoConfigEnable : 1
  ProxyAutoConfigURLString : https://alice:topsecret@pac.corp.internal/proxy.pac?token=xyz
}`
		mr := &mockRunner{
			handler: func(spec runner.CmdSpec) runner.Result {
				if spec.Name == "/usr/sbin/scutil" && len(spec.Args) == 1 && spec.Args[0] == "--proxy" {
					return runner.Result{ExitCode: 0, Output: scutilOut}
				}
				return runner.Result{ExitCode: 1}
			},
		}
		// Still reports active PAC even when HTTPS_PROXY is already set.
		t.Setenv("HTTPS_PROXY", "http://127.0.0.1:3128")
		if got := DetectMacOSPACURL(context.Background(), mr); got != "https://pac.corp.internal/proxy.pac" {
			t.Fatalf("DetectMacOSPACURL() = %q, want https://pac.corp.internal/proxy.pac", got)
		}
		if got := DetectMacOSPACURL(context.Background(), nil); got != "" {
			t.Fatalf("DetectMacOSPACURL(nil) = %q, want empty", got)
		}
		failMR := &mockRunner{handler: func(runner.CmdSpec) runner.Result { return runner.Result{ExitCode: 1} }}
		if got := DetectMacOSPACURL(context.Background(), failMR); got != "" {
			t.Fatalf("DetectMacOSPACURL(fail) = %q, want empty", got)
		}
	})
}
