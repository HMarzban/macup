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
