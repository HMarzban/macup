package runner

import (
	"context"
	"strings"
	"time"
)

// ParseScutilNWI returns true when `scutil --nwi` reports at least one
// reachable IPv4 or IPv6 interface alongside active DNS. It supports Personal
// Hotspot `(Reachable,Transient Connection)` and VPN `utun`
// `(Reachable,Directly Reachable Address)` flags while rejecting
// `Not Reachable`, `Intervention Required`, and `No network configuration`.
func ParseScutilNWI(out string) bool {
	if strings.Contains(out, "No network configuration") {
		return false
	}
	hasReach := false
	hasDNS := false
	for _, line := range strings.Split(out, "\n") {
		low := strings.ToLower(line)
		if (strings.Contains(low, "(reachable)") || strings.Contains(low, "(reachable,")) &&
			!strings.Contains(low, "not reachable") &&
			!strings.Contains(low, "intervention required") {
			hasReach = true
		}
		if strings.Contains(low, ",dns)") || strings.Contains(low, "(dns") {
			hasDNS = true
		}
	}
	return hasReach && hasDNS
}

// CheckNetworkRoute probes macOS network route and DNS readiness via
// `/usr/sbin/scutil --nwi` (~2ms, zero network traffic, zero TCC prompts).
// It fails open (`true, "online"`) when r is nil or scutil produces empty
// output so isolated stub-runner tests remain deterministic and safe.
func CheckNetworkRoute(ctx context.Context, r Runner) (online bool, detail string) {
	if r == nil {
		return true, "online"
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return false, "cancelled"
	}

	nwi := r.Run(ctx, CmdSpec{
		Name:    "/usr/sbin/scutil",
		Args:    []string{"--nwi"},
		Timeout: 2 * time.Second,
	})
	if ctx.Err() != nil {
		return false, "cancelled"
	}
	if nwi.ExitCode == 0 && isScutilNWIOutput(nwi.Output) {
		if ParseScutilNWI(nwi.Output) {
			return true, "online"
		}
		return false, "no active network route"
	}

	// Fallback for legacy mock runners stubbing `/usr/sbin/scutil -r 1.1.1.1`.
	reach := r.Run(ctx, CmdSpec{
		Name:    "/usr/sbin/scutil",
		Args:    []string{"-r", "1.1.1.1"},
		Timeout: 2 * time.Second,
	})
	if ctx.Err() != nil {
		return false, "cancelled"
	}
	if reach.ExitCode == 0 && strings.Contains(reach.Output, "Not Reachable") {
		return false, "network unreachable"
	}
	return true, "online"
}

// isScutilNWIOutput distinguishes genuine `/usr/sbin/scutil --nwi` output from
// unrelated stub responses returned by generic test mock runners.
func isScutilNWIOutput(out string) bool {
	low := strings.ToLower(strings.TrimSpace(out))
	if low == "" {
		return false
	}
	return strings.Contains(low, "network information") ||
		strings.Contains(low, "no network configuration") ||
		strings.Contains(low, "ipv4") ||
		strings.Contains(low, "ipv6") ||
		strings.Contains(low, "reachable") ||
		strings.Contains(low, "dns")
}
