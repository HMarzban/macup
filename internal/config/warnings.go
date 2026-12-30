package config

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

// Warning names one setting in config.toml that will not do what it says.
type Warning struct {
	Setting string // e.g. `[hooks] update_bun` or `greedy_casks = "off"`
	Problem string
	Env     bool // the setting is an environment variable, not a line in the file
}

func (w Warning) String() string { return w.Setting + ": " + w.Problem }

type configTable struct {
	name string
	typ  reflect.Type
}

// configTables lists every table macup reads; "" is the top of the file.
var configTables = []configTable{
	{"", reflect.TypeOf(Config{})},
	{"schedule", reflect.TypeOf(ScheduleConfig{})},
	{"hooks", reflect.TypeOf(HooksConfig{})},
	{"team", reflect.TypeOf(TeamPolicy{})},
	{"custom_steps", reflect.TypeOf(CustomStep{})},
}

// settingChoices lists the accepted values of settings that take a fixed set.
var settingChoices = map[string][]string{
	"node_channel":           {"lts", "current"},
	"greedy_casks":           {"auto-updates", "all", "none"},
	"icons":                  {"auto", "nerd", "unicode", "ascii"},
	"theme":                  {"cyberwarm", "midnight", "tokyo", "gruvbox", "catppuccin", "mono"},
	"ui_density":             {"compact", "comfortable", "spacious"},
	"brand_icon":             {"sparkle", "bolt", "rocket", "fire", "apple", "terminal"},
	"schedule.mode":          {"off", "prefetch", "smart-apply"},
	"schedule.notify_policy": {"actionable", "critical", "weekly", "off"},
	"hooks.webhook_format":   {"auto", "json", "slack", "discord", "ntfy", "pushover"},
}

func tomlFields(t reflect.Type) map[string]int {
	fields := make(map[string]int)
	for i := range t.NumField() {
		if tag, _, _ := strings.Cut(t.Field(i).Tag.Get("toml"), ","); tag != "" && tag != "-" {
			fields[tag] = i
		}
	}
	return fields
}

func tableLabel(name string) string {
	if name == "custom_steps" {
		return "[[custom_steps]]"
	}
	return "[" + name + "]"
}

// plainKey quotes a key that carries anything beyond ordinary TOML key characters.
func plainKey(key string) string {
	for _, r := range key {
		if !(r >= 'a' && r <= 'z') && !(r >= 'A' && r <= 'Z') && !(r >= '0' && r <= '9') && r != '_' && r != '-' {
			return strconv.QuoteToASCII(key)
		}
	}
	return key
}

// checkSpelling rejects one setting written in two letter cases. TOML keys are
// case-sensitive, but the decoder matches struct fields case-insensitively, so
// the winning value would be random.
func checkSpelling(md toml.MetaData) error {
	undecoded := make(map[string]bool)
	for _, key := range md.Undecoded() {
		undecoded[key.String()] = true
	}
	seen := make(map[string]string)
	for _, key := range md.Keys() {
		// Array-of-tables keys repeat once per element.
		if len(key) == 0 || strings.EqualFold(key[0], "custom_steps") || undecoded[key.String()] {
			continue
		}
		written := key.String()
		folded := strings.ToUpper(written)
		if first, ok := seen[folded]; ok && first != written {
			if strings.EqualFold(key[0], "team") {
				return fmt.Errorf("ambiguous [team] setting %q", written)
			}
			return fmt.Errorf("ambiguous setting %+q: it is also written %+q", written, first)
		}
		seen[folded] = written
	}
	return nil
}

// unknownKeyWarnings reports keys and tables that no setting reads.
func unknownKeyWarnings(md toml.MetaData) []Warning {
	var out []Warning
	reported := make(map[string]bool)
	for _, key := range md.Undecoded() {
		if len(key) == 0 {
			continue
		}
		table, depth := configTables[0], 0
		// Descend into known tables so only the first unknown part is reported.
		for depth < len(key)-1 {
			i := slices.IndexFunc(configTables[1:], func(c configTable) bool {
				return table.name == "" && strings.EqualFold(c.name, key[depth])
			})
			if i < 0 {
				break
			}
			table = configTables[i+1]
			depth++
		}
		path := key[:depth+1]
		if reported[path.String()] {
			continue
		}
		reported[path.String()] = true
		name := key[depth]
		isTable := md.Type(path...) == "Hash" || md.Type(path...) == "ArrayHash" || depth < len(key)-1
		if table.name == "" && isTable {
			var names []string
			for _, c := range configTables[1:] {
				names = append(names, c.name)
			}
			problem := "unknown table"
			if near := nearest(name, names); near != "" {
				problem += ". Did you mean " + tableLabel(near) + "?"
			}
			out = append(out, Warning{Setting: "[" + plainKey(name) + "]", Problem: problem})
			continue
		}
		setting := plainKey(name)
		if table.name != "" {
			setting = tableLabel(table.name) + " " + setting
		}
		out = append(out, Warning{Setting: setting, Problem: unknownKeyProblem(table.name, table.typ, name)})
	}
	return out
}

func unknownKeyProblem(current string, typ reflect.Type, name string) string {
	for _, other := range configTables {
		if _, ok := tomlFields(other.typ)[strings.ToLower(name)]; ok && other.name != current {
			if other.name == "" {
				return "this key belongs at the top of the file"
			}
			return "this key belongs under " + tableLabel(other.name)
		}
	}
	var known []string
	for field := range tomlFields(typ) {
		known = append(known, field)
	}
	slices.Sort(known)
	if near := nearest(name, known); near != "" {
		return "unknown. Did you mean " + near + "?"
	}
	return "unknown"
}

// invalidValueWarnings compares what the file says with what normalize will use.
func invalidValueWarnings(md toml.MetaData, decoded Config) []Warning {
	defined := make(map[string]bool)
	for _, key := range md.Keys() {
		defined[strings.ToLower(key.String())] = true
	}
	used := decoded
	used.normalize()
	// A team cap is a policy, not a mistake in the mode.
	used.Schedule.Mode = NormalizeScheduleMode(decoded.Schedule.Mode)

	var out []Warning
	var walk func(table string, before, after reflect.Value)
	walk = func(table string, before, after reflect.Value) {
		for i := range before.NumField() {
			tag, _, _ := strings.Cut(before.Type().Field(i).Tag.Get("toml"), ",")
			if tag == "" || tag == "-" {
				continue
			}
			was, now := before.Field(i), after.Field(i)
			if table == "" && was.Kind() == reflect.Struct {
				walk(tag, was, now)
				continue
			}
			path, setting := tag, tag
			if table != "" {
				path, setting = table+"."+tag, "["+table+"] "+tag
			}
			if !defined[path] {
				continue
			}
			switch was.Kind() {
			case reflect.Int:
				if was.Int() != now.Int() {
					out = append(out, Warning{
						Setting: fmt.Sprintf("%s = %d", setting, was.Int()),
						Problem: fmt.Sprintf("out of range, using %d", now.Int()),
					})
				}
			case reflect.String:
				if w, bad := stringWarning(path, setting, was.String(), now.String()); bad {
					out = append(out, w)
				}
			}
		}
	}
	walk("", reflect.ValueOf(decoded), reflect.ValueOf(used))
	return out
}

// stringWarning reports a choice or clock setting that macup replaces. Paths
// and free text are left alone.
func stringWarning(path, setting, raw, used string) (Warning, bool) {
	choices := settingChoices[path]
	isClock := path == "schedule.quiet_start" || path == "schedule.quiet_end"
	value := strings.ToLower(strings.TrimSpace(raw))
	if value == "" || (choices == nil && !isClock) || strings.EqualFold(value, strings.TrimSpace(used)) {
		return Warning{}, false
	}
	if (path == "schedule.mode" && value == "safe-apply") || (path == "schedule.notify_policy" && value == "security-only") {
		return Warning{}, false
	}
	problem := fmt.Sprintf("not a valid value, using %+q", used)
	if near := nearestChoice(value, choices); near != "" && near != used {
		problem += fmt.Sprintf(". Did you mean %+q?", near)
	}
	return Warning{Setting: fmt.Sprintf("%s = %+q", setting, raw), Problem: problem}, true
}

func nearestChoice(value string, choices []string) string {
	switch value {
	case "off", "false", "no", "never", "disabled":
		for _, off := range []string{"none", "off"} {
			if slices.Contains(choices, off) {
				return off
			}
		}
	}
	return nearest(value, choices)
}

// nearest returns the known word closest to a likely misspelling, or "".
func nearest(word string, known []string) string {
	word = strings.ToLower(word)
	best, bestDistance := "", 2+len(word)/6
	for _, candidate := range known {
		if d := editDistance(word, strings.ToLower(candidate)); d < bestDistance && d < len(word) {
			best, bestDistance = candidate, d
		}
	}
	return best
}

func editDistance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(a); i++ {
		diagonal := row[0]
		row[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			diagonal, row[j] = row[j], min(row[j]+1, row[j-1]+1, diagonal+cost)
		}
	}
	return row[len(b)]
}

// DisabledStepWarnings reports disable_steps entries that name no known step.
// The caller supplies the step IDs, which include custom and detected steps.
func (c *Config) DisabledStepWarnings(known []string) []Warning {
	var out []Warning
	for _, entry := range c.DisableSteps {
		id := strings.ToLower(strings.TrimSpace(entry))
		if id == "" || slices.ContainsFunc(known, func(k string) bool { return strings.EqualFold(k, id) }) {
			continue
		}
		var suggest []string
		for _, k := range known {
			if strings.HasPrefix(strings.ToLower(k), id+"-") {
				suggest = append(suggest, k)
			}
		}
		slices.Sort(suggest)
		if near := nearest(id, known); len(suggest) == 0 && near != "" {
			suggest = []string{near}
		}
		problem := "no step has this ID"
		if len(suggest) > 0 {
			problem += ". Did you mean " + strings.Join(suggest, ", ") + "?"
		}
		out = append(out, Warning{Setting: fmt.Sprintf("disable_steps = %+q", entry), Problem: problem})
	}
	return out
}
