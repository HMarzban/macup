package automate

import (
	"context"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/runner"
)

// DetectMacOSProxyEnv discovers active macOS System Settings HTTP/HTTPS proxy settings
// via TCC-free `/usr/sbin/scutil --proxy` whenever HTTPS_PROXY/HTTP_PROXY env vars are unset.
// Host and port values are strictly validated and credentials are never stored.
func DetectMacOSProxyEnv(ctx context.Context, r runner.Runner) []string {
	if r == nil {
		return nil
	}
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		if strings.TrimSpace(os.Getenv(k)) != "" {
			return nil
		}
	}
	res := r.Run(ctx, runner.CmdSpec{
		Name:    "/usr/sbin/scutil",
		Args:    []string{"--proxy"},
		Timeout: 3 * time.Second,
	})
	if res.ExitCode != 0 || strings.TrimSpace(res.Output) == "" {
		return nil
	}
	parsed := ParseScutilProxy(res.Output)
	if len(parsed) == 0 {
		return nil
	}
	hasNoProxy := strings.TrimSpace(os.Getenv("NO_PROXY")) != "" || strings.TrimSpace(os.Getenv("no_proxy")) != ""
	if !hasNoProxy {
		return parsed
	}
	out := make([]string, 0, len(parsed))
	for _, kv := range parsed {
		if strings.HasPrefix(kv, "NO_PROXY=") {
			continue
		}
		out = append(out, kv)
	}
	return out
}

func parseScutilDict(out string) (map[string]string, []string) {
	kv := make(map[string]string)
	var exceptions []string
	seenExc := make(map[string]bool)
	depth := 0
	inExceptions := false

	for _, rawLine := range strings.Split(out, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if line == "}" {
			if inExceptions && depth == 2 {
				inExceptions = false
			}
			if depth > 0 {
				depth--
			}
			continue
		}
		if strings.HasSuffix(line, "{") && !strings.HasPrefix(line, "ProxyAutoConfigURLString") {
			if depth == 1 && strings.HasPrefix(line, "ExceptionsList") {
				inExceptions = true
			}
			depth++
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if inExceptions && depth == 2 {
			if isValidNoProxyException(v) && !seenExc[v] {
				seenExc[v] = true
				exceptions = append(exceptions, v)
			}
			continue
		}
		if depth == 1 {
			kv[k] = v
		}
	}
	return kv, exceptions
}

// ParseScutilProxy parses `/usr/sbin/scutil --proxy` output into validated
// HTTPS_PROXY, HTTP_PROXY, and NO_PROXY environment assignments (zero credentials).
func ParseScutilProxy(out string) []string {
	kv, exceptions := parseScutilDict(out)
	var env []string
	for _, row := range []struct{ enKey, hostKey, portKey, envKey string }{
		{"HTTPSEnable", "HTTPSProxy", "HTTPSPort", "HTTPS_PROXY"},
		{"HTTPEnable", "HTTPProxy", "HTTPPort", "HTTP_PROXY"},
	} {
		if kv[row.enKey] != "1" && !strings.EqualFold(kv[row.enKey], "true") {
			continue
		}
		if host, ok := normalizeScutilProxyHost(kv[row.hostKey]); ok && isValidScutilProxyPort(kv[row.portKey]) {
			env = append(env, row.envKey+"=http://"+net.JoinHostPort(host, kv[row.portKey]))
		}
	}
	if len(env) > 0 && len(exceptions) > 0 {
		env = append(env, "NO_PROXY="+strings.Join(exceptions, ","))
	}
	return env
}

// DetectMacOSPACURL probes active macOS System Settings PAC auto-proxy configuration
// via TCC-free `/usr/sbin/scutil --proxy`, returning a secret-stripped URL or "".
func DetectMacOSPACURL(ctx context.Context, r runner.Runner) string {
	if r == nil {
		return ""
	}
	res := r.Run(ctx, runner.CmdSpec{Name: "/usr/sbin/scutil", Args: []string{"--proxy"}, Timeout: 3 * time.Second})
	if res.ExitCode != 0 || strings.TrimSpace(res.Output) == "" {
		return ""
	}
	return ParseScutilPACURL(res.Output)
}

// ParseScutilPACURL parses top-level ProxyAutoConfigEnable and ProxyAutoConfigURLString
// from `/usr/sbin/scutil --proxy`, returning a sanitized http(s) URL ("configured" if
// enabled with a malformed/non-http(s) value), or "" when PAC auto-proxy is disabled.
func ParseScutilPACURL(scutilOut string) string {
	kv, _ := parseScutilDict(scutilOut)
	en := kv["ProxyAutoConfigEnable"]
	raw := kv["ProxyAutoConfigURLString"]
	if (en != "1" && !strings.EqualFold(en, "true")) || raw == "" {
		return ""
	}
	return sanitizePACURL(raw)
}

func sanitizePACURL(raw string) string {
	if strings.ContainsAny(raw, " \t\r\n\v\f\x1b") {
		return "configured"
	}
	cleaned := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return -1
		}
		return r
	}, raw)
	u, err := url.Parse(cleaned)
	if err != nil || (!strings.EqualFold(u.Scheme, "http") && !strings.EqualFold(u.Scheme, "https")) {
		return "configured"
	}
	host, ok := normalizeScutilProxyHost(u.Hostname())
	if !ok {
		return "configured"
	}
	hostPort := host
	if port := u.Port(); port != "" {
		if !isValidScutilProxyPort(port) {
			return "configured"
		}
		hostPort = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		hostPort = "[" + host + "]"
	}
	safe := runner.RedactSecrets((&url.URL{Scheme: strings.ToLower(u.Scheme), Host: hostPort, Path: u.Path}).String())
	if safe == "" || len(safe) > 256 {
		return "configured"
	}
	return safe
}

func normalizeScutilProxyHost(raw string) (string, bool) {
	host := strings.TrimSpace(raw)
	if host == "" || len(host) > 253 {
		return "", false
	}
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	if host == "" || strings.ContainsAny(host, " \t\r\n@/?#\\;\"'$`") {
		return "", false
	}
	for _, r := range host {
		if r < 0x21 || r >= 0x7f {
			return "", false
		}
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if addr.Zone() != "" {
			return "", false
		}
		return addr.String(), true
	}
	if strings.Contains(host, ":") || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") || strings.Contains(host, "..") {
		return "", false
	}
	for _, lbl := range strings.Split(host, ".") {
		if len(lbl) == 0 || len(lbl) > 63 || lbl[0] == '-' || lbl[len(lbl)-1] == '-' {
			return "", false
		}
		for i := 0; i < len(lbl); i++ {
			c := lbl[i]
			if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-') {
				return "", false
			}
		}
	}
	return host, true
}

func isValidScutilProxyPort(raw string) bool {
	port := strings.TrimSpace(raw)
	if port == "" || len(port) > 5 {
		return false
	}
	for i := 0; i < len(port); i++ {
		if port[i] < '0' || port[i] > '9' {
			return false
		}
	}
	n, err := strconv.Atoi(port)
	return err == nil && n >= 1 && n <= 65535
}

func isValidNoProxyException(s string) bool {
	if s == "" || len(s) > 255 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '-' || c == '_' || c == '*' || c == '/' || c == ':' || c == '[' || c == ']') {
			return false
		}
	}
	return true
}
