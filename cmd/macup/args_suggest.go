package main

import (
	"fmt"
	"slices"
	"strings"
)

// subArgFlags are the flags a command reads itself. Any other flag that the
// global parser does not know is a typo.
var subArgFlags = map[string][]string{
	"adopt":     {"--all"},
	"audit":     {"--deep"},
	"daemon":    {"--mode"},
	"icons":     {"--mode"},
	"pin":       {"--list", "--app", "--go", "--mas"},
	"unpin":     {"--list", "--app", "--go", "--mas"},
	"providers": {"--active"},
	"rollback":  {"--no-pin"},
	"schedule":  {"--mode", "--every", "--at"},
	"touchid":   {"--enable", "--disable"},
}

var globalFlags = []string{
	"--dry-run", "--json", "--plain", "--md", "--only", "--force", "--yes", "--verbose",
	"--full", "--help", "--version", "--explain", "--prune", "--list", "--last", "--unquarantine",
	"--include-snoozed", "--exit-code", "--tab", "--test", "--quick", "--interactive",
}

// switchFlags take no value.
var switchFlags = []string{
	"-i", "--interactive", "-v", "--verbose", "-y", "--yes", "-h", "--help", "-V", "--version",
	"--json", "--plain", "--md", "--full", "--compact", "--full-card", "--stay", "--no-stay", "--serial",
	"--force", "--include-snoozed", "--exit-code", "--test", "--quick", "--explain", "--prune", "--list",
	"--complete", "--deep", "--prompt", "--greeting", "--touchid", "--enable", "--disable",
	"--all", "--app", "--go", "--mas", "--active", "--no-pin",
}

func isFlagArg(arg string) bool {
	rest := strings.TrimLeft(arg, "-")
	return strings.HasPrefix(arg, "-") && rest != "" && (rest[0] < '0' || rest[0] > '9')
}

func unknownFlag(subcmd, arg string) error {
	name, _, _ := strings.Cut(arg, "=")
	msg := fmt.Sprintf("unknown flag %q.", name)
	if best := closest(name, append(slices.Clone(subArgFlags[subcmd]), globalFlags...)); best != "" {
		msg += fmt.Sprintf(" Did you mean %q?", best)
	}
	return fmt.Errorf("%s Nothing changed.", msg)
}

func unknownCommand(word string, commands map[string]bool) error {
	names := make([]string, 0, len(commands))
	for name := range commands {
		names = append(names, name)
	}
	slices.Sort(names)
	msg := fmt.Sprintf("unknown command %q.", word)
	if best := closest(word, names); best != "" {
		msg += fmt.Sprintf(" Did you mean %q?", best)
	}
	return fmt.Errorf("%s Nothing changed.", msg)
}

// closest returns the candidate within two edits of word, or "".
func closest(word string, candidates []string) string {
	best, bestDist := "", 3
	for _, c := range candidates {
		if d := editDistance(strings.ToLower(word), c); d < bestDist && d < len(strings.TrimLeft(c, "-")) {
			best, bestDist = c, d
		}
	}
	return best
}

// editDistance counts inserts, deletes, substitutions and adjacent swaps.
func editDistance(a, b string) int {
	rows := make([][]int, len(a)+1)
	for i := range rows {
		rows[i] = make([]int, len(b)+1)
		rows[i][0] = i
	}
	for j := range rows[0] {
		rows[0][j] = j
	}
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			rows[i][j] = min(rows[i-1][j]+1, rows[i][j-1]+1, rows[i-1][j-1]+cost)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				rows[i][j] = min(rows[i][j], rows[i-2][j-2]+1)
			}
		}
	}
	return rows[len(a)][len(b)]
}
