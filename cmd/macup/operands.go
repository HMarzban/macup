package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// maxOperands is how many words may follow a command. Commands not listed here
// check their own.
var maxOperands = map[string]int{
	"": 0, "run": 0, "check": 0, "status": 0, "doctor": 0, "list": 0, "history": 0, "providers": 0, "audit": 0,
	"report": 1, "last": 1, "rollback": 1, "config": 1, "autopilot": 1, "open": 1, "notify": 1, "touchid": 1,
	"completion": 1, "diff": 2,
}

// commandWords are the only words these commands understand.
var commandWords = map[string][]string{
	"config":  {"show", "path", "init", "edit"},
	"touchid": {"enable", "disable", "status"},
}

// outputFlags only change how results look, so any command tolerates them.
var outputFlags = []string{
	"--plain", "--json", "--md", "-v", "--verbose", "--icons", "--full", "--compact", "--full-card",
	"--stay", "--no-stay", "-h", "--help", "-V", "--version",
}

// runFlags change how an update run or a check behaves.
var runFlags = []string{
	"-i", "--interactive", "-n", "--dry-run", "--only", "--include-snoozed", "--force", "--serial",
	"-v", "--verbose", "--plain", "--icons", "--json", "--md", "--full", "--compact", "--full-card",
	"--stay", "--no-stay",
}

// commandFlags are the flags, besides the output ones, that each command reads.
// --dry-run is also listed for commands that never change anything.
var commandFlags = map[string][]string{
	"adopt":      {"-n", "--dry-run", "--force", "--complete"},
	"audit":      {"-n", "--dry-run", "--deep"},
	"autopilot":  {"-n", "--dry-run", "--explain"},
	"completion": {"-n", "--dry-run"},
	"daemon":     {"-n", "--dry-run", "--explain", "--force"},
	"diff":       {"-n", "--dry-run", "--since"},
	"doctor":     {"-n", "--dry-run"},
	"fleet":      {"--exit-code"},
	"history":    {"-n", "--dry-run"},
	"init":       {"-n", "--dry-run", "--quick"},
	"last":       {"--last", "--tab"},
	"list":       {"-n", "--dry-run", "--list", "--complete"},
	"menubar":    {"-n", "--dry-run"},
	"notify":     {"--test"},
	"pin":        {"--list"},
	"plan":       {"-n", "--dry-run"},
	"providers":  {"-n", "--dry-run", "--list"},
	"report":     {"--last", "--tab"},
	"rollback":   {"-n", "--dry-run", "--force", "--yes", "-y", "--prune", "--unquarantine", "--list", "--last", "--complete"},
	"status":     {"-n", "--dry-run", "--prompt", "--greeting"},
	"touchid":    {"--touchid", "--enable", "--disable"},
	"unpin":      {"--list"},
}

// flagOwners names the command each other flag belongs to.
var flagOwners = map[string]string{
	"--complete": "macup adopt, list and rollback", "--deep": "macup audit", "--disable": "macup touchid",
	"--enable": "macup touchid", "--exit-code": "macup check and macup fleet",
	"--explain": "macup autopilot and macup daemon", "--greeting": "macup status",
	"--prompt": "macup status", "--prune": "macup rollback", "--since": "macup diff",
	"--tab": "macup report", "--test": "macup notify", "--unquarantine": "macup rollback",
	"--yes": "macup rollback", "-y": "macup rollback",
}

// checkFlags refuses what a command would silently ignore. A flag of another
// command must never start an upgrade or let a change go ahead unexplained.
func checkFlags(fl cliFlags, args []string) error {
	if fl.version {
		return nil
	}
	cmd := fl.subcmd
	if cmd == "run" || cmd == "check" {
		cmd = ""
	}
	// These forms show or set something else and never start a run.
	showsOnly := false
	if cmd == "" {
		switch {
		case fl.touchID:
			cmd = "touchid"
		case fl.last:
			cmd, showsOnly = "report", true
		case fl.list:
			cmd, showsOnly = "list", true
		}
	}
	for _, arg := range args {
		if arg == "--" {
			break
		}
		name, _, _ := strings.Cut(arg, "=")
		if !isFlagArg(name) {
			continue
		}
		if cmd == "" {
			if slices.Contains(runFlags, name) || name == "--exit-code" && (fl.dryRun || fl.subcmd == "check") {
				continue
			}
		} else if slices.Contains(outputFlags, name) || slices.Contains(commandFlags[cmd], name) ||
			slices.Contains(subArgFlags[fl.subcmd], name) ||
			showsOnly && (name == "-i" || name == "--interactive") {
			continue
		}
		if owner := flagOwners[name]; owner != "" {
			return fmt.Errorf("flag %q only works with %s. Nothing changed.", name, owner)
		}
		if cmd == "" {
			return fmt.Errorf("flag %q only works with another command. Nothing changed.", name)
		}
		return fmt.Errorf("flag %q does not work with macup %s. Nothing changed.", name, cmd)
	}
	if cmd == "" && fl.interactive && !isInteractiveTTYFn() {
		return fmt.Errorf("-i needs an interactive terminal. Nothing changed.")
	}
	return nil
}

// checkOperands refuses what a command would silently ignore. A stray word
// after a bare "macup" must never start an upgrade.
func checkOperands(fl cliFlags) error {
	limit, ok := maxOperands[fl.subcmd]
	if !ok {
		return nil
	}
	refuse := func(word string) error {
		if fl.subcmd == "" {
			return fmt.Errorf("unexpected argument %q. Nothing changed.", word)
		}
		return fmt.Errorf("unexpected argument %q for %s. Nothing changed.", word, fl.subcmd)
	}
	// Only "--" can put anything after a run.
	if fl.subcmd == "" || fl.subcmd == "run" || fl.subcmd == "check" {
		if len(fl.subArgs) > 0 {
			return refuse(fl.subArgs[0])
		}
		return nil
	}
	var words []string
	for i := 0; i < len(fl.subArgs); i++ {
		switch a := fl.subArgs[i]; {
		case a == "--unquarantine":
			i++
		case !isFlagArg(a):
			words = append(words, a)
		}
	}
	if fl.subcmd == "completion" && len(words) > 0 && strings.EqualFold(words[0], "install") {
		limit = 2
	}
	if len(words) > limit {
		return refuse(words[limit])
	}
	for _, word := range words {
		if allowed := commandWords[fl.subcmd]; allowed != nil && !slices.Contains(allowed, strings.ToLower(word)) {
			return refuse(word)
		}
		if fl.subcmd == "report" || fl.subcmd == "last" {
			if n, err := strconv.Atoi(word); err != nil || n < 1 {
				return refuse(word)
			}
		}
	}
	return nil
}
