package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"
)

// HookPayload carries structured run metrics to post_run / on_failure hooks and webhooks.
type HookPayload struct {
	Event       string   `json:"event"`
	Version     string   `json:"version"`
	Host        string   `json:"host"`
	Result      string   `json:"result"`
	DurationSec int      `json:"duration_secs"`
	Changes     int      `json:"total_changes"`
	Warnings    []string `json:"warnings,omitempty"`
	Failures    []string `json:"failures,omitempty"`
	LogPath     string   `json:"log_path,omitempty"`
}

// RunShellHook executes a user-configured lifecycle shell hook with structured MACUP_* env vars.
func RunShellHook(ctx context.Context, r Runner, cmdStr string, payload HookPayload) error {
	cmdStr = strings.TrimSpace(cmdStr)
	if cmdStr == "" {
		return nil
	}
	env := []string{
		"MACUP_EVENT=" + payload.Event,
		"MACUP_VERSION=" + payload.Version,
		"MACUP_HOST=" + payload.Host,
		"MACUP_RESULT=" + payload.Result,
		fmt.Sprintf("MACUP_DURATION=%d", payload.DurationSec),
		fmt.Sprintf("MACUP_CHANGES=%d", payload.Changes),
		fmt.Sprintf("MACUP_WARNINGS=%d", len(payload.Warnings)),
		fmt.Sprintf("MACUP_FAILURES=%d", len(payload.Failures)),
		"MACUP_LOG=" + payload.LogPath,
	}
	res := r.Run(ctx, CmdSpec{
		Name:    "/bin/bash",
		Args:    []string{"-c", cmdStr},
		Env:     env,
		Timeout: 30 * time.Second,
	})
	if res.ExitCode != 0 {
		return fmt.Errorf("hook exited %d: %s", res.ExitCode, RedactSecrets(CleanActivityLine(res.Output)))
	}
	return nil
}

// DetectWebhookFormat resolves the webhook payload format ("json" | "slack" | "discord" | "ntfy" | "pushover")
// from an explicit override or auto-detection on well-known endpoint hosts.
func DetectWebhookFormat(rawURL, configured string) string {
	switch strings.TrimSpace(strings.ToLower(configured)) {
	case "json", "slack", "discord", "ntfy", "pushover":
		return strings.TrimSpace(strings.ToLower(configured))
	}
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return "json"
	}
	host := strings.ToLower(parsed.Hostname())
	path := strings.ToLower(parsed.Path)
	switch {
	case host == "hooks.slack.com" || strings.HasSuffix(host, ".slack.com"):
		return "slack"
	case (host == "discord.com" || host == "discordapp.com") && strings.Contains(path, "/api/webhooks/"):
		return "discord"
	case host == "ntfy.sh" || strings.HasPrefix(host, "ntfy."):
		return "ntfy"
	case host == "api.pushover.net":
		return "pushover"
	default:
		return "json"
	}
}

func formatWebhookSummary(p HookPayload) string {
	var b strings.Builder
	fmt.Fprintf(&b, "macup (%s) on %s: %s — %d change(s) in %ds", p.Event, p.Host, p.Result, p.Changes, p.DurationSec)
	if len(p.Failures) > 0 {
		fmt.Fprintf(&b, " | %d failure(s): %s", len(p.Failures), strings.Join(p.Failures, "; "))
	} else if len(p.Warnings) > 0 {
		fmt.Fprintf(&b, " | %d warning(s)", len(p.Warnings))
	}
	return RedactSecrets(b.String())
}

// SendWebhook posts a HookPayload to an optional user-configured webhook URL using auto-detected formatting.
// Enforces HTTPS (allowing HTTP only for local loopback dev receivers) and disables redirects to prevent SSRF.
func SendWebhook(ctx context.Context, rawURL string, payload HookPayload) error {
	return SendWebhookWithFormat(ctx, rawURL, "auto", payload)
}

// SendWebhookWithFormat posts a HookPayload formatted for json, slack, discord, ntfy, or pushover.
func SendWebhookWithFormat(ctx context.Context, rawURL, format string, payload HookPayload) error {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Host == "" {
		return fmt.Errorf("invalid webhook URL")
	}
	scheme := strings.ToLower(parsed.Scheme)
	host := strings.ToLower(parsed.Hostname())
	isLoopback := host == "localhost" || host == "127.0.0.1" || host == "::1"
	if scheme != "https" && !(scheme == "http" && isLoopback) {
		return fmt.Errorf("webhook URL must use https:// (got %q)", parsed.Scheme)
	}

	safe := payload
	if len(payload.Warnings) > 0 {
		safe.Warnings = make([]string, len(payload.Warnings))
		for i, w := range payload.Warnings {
			safe.Warnings[i] = RedactSecrets(w)
		}
	}
	if len(payload.Failures) > 0 {
		safe.Failures = make([]string, len(payload.Failures))
		for i, f := range payload.Failures {
			safe.Failures[i] = RedactSecrets(f)
		}
	}

	resolvedFmt := DetectWebhookFormat(rawURL, format)
	var body []byte
	contentType := "application/json"
	extraHeaders := map[string]string{}

	switch resolvedFmt {
	case "slack":
		body, err = json.Marshal(map[string]string{"text": formatWebhookSummary(safe)})
	case "discord":
		body, err = json.Marshal(map[string]string{"content": formatWebhookSummary(safe)})
	case "ntfy":
		contentType = "text/plain; charset=utf-8"
		body = []byte(formatWebhookSummary(safe))
		extraHeaders["Title"] = sanitizeASCIIHeader(fmt.Sprintf("macup on %s (%s)", safe.Host, safe.Result))
		if len(safe.Failures) > 0 {
			extraHeaders["Priority"] = "4"
			extraHeaders["Tags"] = "rotating_light"
		} else if len(safe.Warnings) > 0 {
			extraHeaders["Priority"] = "3"
			extraHeaders["Tags"] = "warning"
		} else {
			extraHeaders["Priority"] = "2"
			extraHeaders["Tags"] = "white_check_mark"
		}
	case "pushover":
		if host != "api.pushover.net" && !isLoopback {
			return fmt.Errorf("pushover webhook_format requires https://api.pushover.net (refusing to send credentials to %q)", host)
		}
		tok := strings.TrimSpace(os.Getenv("MACUP_PUSHOVER_TOKEN"))
		usr := strings.TrimSpace(os.Getenv("MACUP_PUSHOVER_USER"))
		if tok == "" || usr == "" {
			return fmt.Errorf("pushover webhook requires MACUP_PUSHOVER_TOKEN and MACUP_PUSHOVER_USER env vars")
		}
		body, err = json.Marshal(map[string]string{
			"token":   tok,
			"user":    usr,
			"title":   fmt.Sprintf("macup (%s)", safe.Host),
			"message": formatWebhookSummary(safe),
		})
	default:
		body, err = json.Marshal(safe)
	}
	if err != nil {
		return err
	}

	cctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, parsed.String(), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("webhook request to %s failed: invalid request", parsed.Host)
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("User-Agent", "macup/"+payload.Version)
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	client := &http.Client{
		Timeout: 6 * time.Second,
		Transport: &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			DialContext:         safeWebhookDialContext(isLoopback),
			TLSHandshakeTimeout: 4 * time.Second,
			DisableKeepAlives:   true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		// Unwrap *url.Error so raw webhook secret URLs (Slack/Discord tokens) never leak into logs/stderr.
		var ue *url.Error
		if errors.As(err, &ue) && ue.Err != nil {
			return fmt.Errorf("webhook POST to %s failed: %s", parsed.Host, RedactSecrets(ue.Err.Error()))
		}
		return fmt.Errorf("webhook POST to %s failed: %s", parsed.Host, RedactSecrets(err.Error()))
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("webhook %s returned HTTP %d", parsed.Host, resp.StatusCode)
	}
	return nil
}

func sanitizeASCIIHeader(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\u2018' || r == '\u2019':
			b.WriteByte('\'')
		case r >= 0x20 && r <= 0x7e:
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

func isPublicWebhookIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return false
	}
	addr = addr.Unmap()
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsMulticast() || addr.IsUnspecified() {
		return false
	}
	if addr.Is4() {
		b := addr.As4()
		// Block 100.64.0.0/10 (CGNAT) and 169.254.0.0/16 (cloud metadata)
		if b[0] == 100 && b[1] >= 64 && b[1] <= 127 {
			return false
		}
		if b[0] == 169 && b[1] == 254 {
			return false
		}
	}
	return true
}

func safeWebhookDialContext(allowLoopback bool) func(ctx context.Context, network, address string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 4 * time.Second}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil || len(ips) == 0 {
			return nil, fmt.Errorf("DNS lookup failed for %s", host)
		}
		for _, ip := range ips {
			addr, ok := netip.AddrFromSlice(ip.IP)
			if !ok {
				continue
			}
			addr = addr.Unmap()
			if allowLoopback && addr.IsLoopback() {
				return dialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
			}
			if isPublicWebhookIP(ip.IP) {
				return dialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
			}
		}
		return nil, fmt.Errorf("blocked non-public webhook destination IP for %s", host)
	}
}
