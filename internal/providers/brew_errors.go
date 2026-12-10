package providers

import (
	"strings"

	"github.com/HMarzban/macup/internal/automate"
)

// BrewErrorTriage aliases automate.BrewErrorTriage for provider callers and tests.
type BrewErrorTriage = automate.BrewErrorTriage

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// ClassifyBrewError delegates to automate.ClassifyBrewError.
func ClassifyBrewError(pkgName, kind, output string, exitCode int) BrewErrorTriage {
	return automate.ClassifyBrewError(pkgName, kind, output, exitCode)
}

// IsBrewDisabledError delegates to automate.IsBrewDisabledError.
func IsBrewDisabledError(output string) bool {
	return automate.IsBrewDisabledError(output)
}

// ExtractBrewDisabledSummary delegates to automate.ExtractBrewDisabledSummary.
func ExtractBrewDisabledSummary(pkgName, output string) string {
	return automate.ExtractBrewDisabledSummary(pkgName, output)
}

// ClassifyGitHubAuthError delegates to automate.ClassifyGitHubAuthError.
func ClassifyGitHubAuthError(output string) (matched bool, summary, fix string) {
	return automate.ClassifyGitHubAuthError(output)
}

// IsMDMOrRootOwnedApp delegates to automate.IsMDMOrRootOwnedApp.
func IsMDMOrRootOwnedApp(appPath string) bool {
	return automate.IsMDMOrRootOwnedApp(appPath)
}
