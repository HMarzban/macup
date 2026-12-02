package ui

import (
	"strings"

	"github.com/HMarzban/macup/internal/state"
)

var stepIconSpecs = map[string][2]string{
	// stepID: {nerd, unicode}
	"brew-update":       {"\uF0FC", "◆"}, // nf-fa-beer (v2+v3 universal)
	"brew-upgrade":      {"\uF487", "↑"}, // nf-oct-package
	"brew-cleanup":      {"\uEA81", "◇"}, // nf-cod-trash (v2+v3 universal)
	"brew-npm":          {"\uE71E", "▣"}, // nf-dev-npm
	"claude-code":       {"\uF0D0", "✦"}, // nf-fa-magic (v2+v3 universal)
	"supabase-cli":      {"\uF1C0", "▲"}, // nf-fa-database (v2+v3 universal)
	"nvm":               {"\uE718", "◈"}, // nf-dev-nodejs_small
	"rust":              {"\uE7A8", "◈"}, // nf-dev-rust
	"uv":                {"\uE73C", "◈"}, // nf-dev-python
	"pipx":              {"\uE606", "◈"}, // nf-seti-python
	"bun":               {"\uE76F", "◈"}, // nf-dev-bun
	"go-tools":          {"\uE724", "◈"}, // nf-dev-go
	"shell-plugins":     {"\uE795", "❯"}, // nf-dev-terminal
	"tmux-plugins":      {"\uE795", "❯"}, // nf-dev-terminal
	"editor-extensions": {"\uF121", "⊞"}, // nf-fa-code (v2+v3 universal)
	"nvim-lazy":         {"\uE62B", "▸"}, // nf-custom-neovim (v2+v3 universal)
	"pnpm-global":       {"\uE71E", "▣"}, // nf-dev-npm (v2+v3 universal)
	"yarn-global":       {"\uE71E", "▣"}, // nf-dev-npm (v2+v3 universal)
	"gh-extensions":     {"\uE709", "◉"}, // nf-dev-github_badge
	"composer-global":   {"\uE783", "◈"}, // nf-dev-composer
	"mise":              {"\uF1DE", "≡"}, // nf-fa-sliders
	"asdf":              {"\uF1DE", "≡"}, // nf-fa-sliders
	"deno-self":         {"\uE7C0", "◈"}, // nf-dev-denojs
	"flutter":           {"\uF10B", "◇"}, // nf-fa-mobile (v2+v3 universal)
	"agy-cli":           {"\uF427", "↗"}, // nf-oct-rocket
	"gcloud":            {"\uF0C2", "◎"}, // nf-fa-cloud (v2+v3 universal)
	"npm-global":        {"\uE71E", "▣"}, // nf-dev-npm
	"fnm":               {"\uE718", "◈"}, // nf-dev-nodejs_small
	"volta":             {"\uF0E7", "↯"}, // nf-fa-bolt
	"uv-python":         {"\uE73C", "◈"}, // nf-dev-python
	"poetry":            {"\uE606", "◈"}, // nf-seti-python
	"pdm":               {"\uE606", "◈"}, // nf-seti-python
	"pixi":              {"\uE73C", "◈"}, // nf-dev-python
	"conda":             {"\uE73C", "◈"}, // nf-dev-python
	"pyenv":             {"\uE73C", "◈"}, // nf-dev-python
	"sdkman":            {"\uE738", "◈"}, // nf-dev-java
	"coursier":          {"\uE737", "◈"}, // nf-dev-scala
	"jbang":             {"\uE738", "◈"}, // nf-dev-java
	"rbenv":             {"\uE791", "◈"}, // nf-dev-ruby
	"ruby-gems":         {"\uE791", "◈"}, // nf-dev-ruby
	"dotnet-tools":      {"\uE77F", "◈"}, // nf-dev-dotnet
	"elixir-mix":        {"\uE62D", "◈"}, // nf-custom-elixir
	"ghcup":             {"\uE777", "◈"}, // nf-dev-haskell
	"juliaup":           {"\uE624", "◈"}, // nf-seti-julia
	"opam":              {"\uF487", "◆"}, // nf-oct-package
	"elan":              {"\uF121", "◈"}, // nf-fa-code
	"zvm":               {"\uF0E7", "↯"}, // nf-fa-bolt
	"proto":             {"\uF1DE", "≡"}, // nf-fa-sliders
	"krew":              {"\uF1B3", "▣"}, // nf-fa-cubes
	"helm-plugins":      {"\uF1B3", "▣"}, // nf-fa-cubes
	"azure-cli":         {"\uF0C2", "◎"}, // nf-fa-cloud
	"cocoapods":         {"\uF179", "⌘"}, // nf-fa-apple
	"nix-profile":       {"\uF2DC", "◇"}, // nf-fa-snowflake_o
	"macports":          {"\uF487", "◆"}, // nf-oct-package
	"tldr":              {"\uF02D", "≡"}, // nf-fa-book
	"chezmoi-self":      {"\uF015", "◇"}, // nf-fa-home
	"vim-plug":          {"\uE62B", "▸"}, // nf-custom-neovim
	"macos-updates":     {"\uF179", "⌘"}, // nf-fa-apple
	"mas":               {"\uF290", "⊞"}, // nf-fa-shopping_bag (v2+v3 universal)
	"apps-audit":        {"\uEAE6", "◫"}, // nf-cod-extensions
	"docker":            {"\uF308", "◫"}, // nf-linux-docker
	"podman":            {"\uF308", "◫"}, // nf-linux-docker
	"containers":        {"\uF1B3", "▣"}, // nf-fa-cubes (v2+v3 universal)
	"raycast":           {"\uF0E7", "✦"}, // nf-fa-flash
	"housekeeping":      {"\uF48E", "◇"}, // nf-oct-trash
	"final-check":       {"\uF510", "✓"}, // nf-oct-shield_check
}

var (
	defaultNerdStepIcons    map[string]string
	defaultUnicodeStepIcons map[string]string
)

func init() {
	defaultNerdStepIcons = make(map[string]string, len(stepIconSpecs))
	defaultUnicodeStepIcons = make(map[string]string, len(stepIconSpecs))
	for id, pair := range stepIconSpecs {
		defaultNerdStepIcons[id] = pair[0]
		defaultUnicodeStepIcons[id] = pair[1]
	}
}

// Step returns the canonical provider icon for a step ID, falling back to its lane icon.
func (ic IconSet) Step(id string, lane state.Lane) string {
	if ic.Mode == IconASCII {
		return ""
	}
	if g, ok := ic.steps[strings.ToLower(strings.TrimSpace(id))]; ok && g != "" {
		return g
	}
	return ic.Lane(lane)
}

var groupIconRules = []struct {
	stepID  string
	lane    state.Lane
	needles []string
}{
	{stepID: "brew-upgrade", lane: state.LaneBrew, needles: []string{"formula"}},
	{stepID: "brew-update", lane: state.LaneBrew, needles: []string{"cask", "homebrew"}},
	{stepID: "pnpm-global", needles: []string{"pnpm"}},
	{stepID: "yarn-global", needles: []string{"yarn"}},
	{stepID: "npm-global", needles: []string{"npm global"}},
	{stepID: "brew-npm", lane: state.LaneBrew, needles: []string{"npm"}},
	{stepID: "claude-code", lane: state.LaneBrew, needles: []string{"claude"}},
	{stepID: "supabase-cli", lane: state.LaneBrew, needles: []string{"supabase"}},
	{stepID: "fnm", needles: []string{"fnm"}},
	{stepID: "volta", needles: []string{"volta"}},
	{stepID: "nvm", needles: []string{"node", "nvm"}},
	{stepID: "rust", needles: []string{"rust", "cargo"}},
	{stepID: "uv-python", needles: []string{"uv python"}},
	{stepID: "uv", needles: []string{"uv"}},
	{stepID: "pipx", needles: []string{"pipx"}},
	{stepID: "poetry", needles: []string{"poetry"}},
	{stepID: "pdm", needles: []string{"pdm"}},
	{stepID: "pixi", needles: []string{"pixi"}},
	{stepID: "conda", needles: []string{"conda"}},
	{stepID: "pyenv", needles: []string{"pyenv"}},
	{stepID: "bun", needles: []string{"bun"}},
	{stepID: "sdkman", needles: []string{"sdkman"}},
	{stepID: "coursier", needles: []string{"coursier"}},
	{stepID: "jbang", needles: []string{"jbang"}},
	{stepID: "rbenv", needles: []string{"rbenv"}},
	{stepID: "ruby-gems", needles: []string{"rubygems"}},
	{stepID: "dotnet-tools", needles: []string{".net"}},
	{stepID: "elixir-mix", needles: []string{"elixir"}},
	{stepID: "ghcup", needles: []string{"ghcup"}},
	{stepID: "juliaup", needles: []string{"juliaup"}},
	{stepID: "opam", needles: []string{"opam"}},
	{stepID: "elan", needles: []string{"elan"}},
	{stepID: "zvm", needles: []string{"zvm"}},
	{stepID: "proto", needles: []string{"proto"}},
	{stepID: "krew", needles: []string{"krew"}},
	{stepID: "helm-plugins", needles: []string{"helm"}},
	{stepID: "azure-cli", needles: []string{"azure"}},
	{stepID: "cocoapods", needles: []string{"cocoapods"}},
	{stepID: "nix-profile", needles: []string{"nix"}},
	{stepID: "macports", lane: state.LaneSystem, needles: []string{"macports"}},
	{stepID: "tldr", needles: []string{"tldr"}},
	{stepID: "chezmoi-self", needles: []string{"chezmoi"}},
	{stepID: "shell-plugins", needles: []string{"shell", "oh-my-zsh", "prezto", "zsh", "tmux"}},
	{stepID: "editor-extensions", needles: []string{"vs code", "vscodium", "cursor", "windsurf", "editor", "antigravity", "kiro", "positron"}},
	{stepID: "vim-plug", needles: []string{"vim-plug"}},
	{stepID: "nvim-lazy", needles: []string{"nvim", "neovim"}},
	{stepID: "gh-extensions", needles: []string{"gh", "github"}},
	{stepID: "composer-global", needles: []string{"composer"}},
	{stepID: "mise", needles: []string{"mise", "asdf"}},
	{stepID: "deno-self", needles: []string{"deno"}},
	{stepID: "flutter", needles: []string{"flutter"}},
	{stepID: "agy-cli", needles: []string{"agy"}},
	{stepID: "gcloud", needles: []string{"gcloud"}},
	{stepID: "mas", lane: state.LaneSystem, needles: []string{"app store", "mas"}},
	{stepID: "macos-updates", lane: state.LaneSystem, needles: []string{"macos"}},
	{stepID: "docker", lane: state.LaneServices, needles: []string{"docker", "orbstack", "podman"}},
	{stepID: "go-tools", needles: []string{"golang"}},
}

// Group returns an ecosystem icon for a What Changed group heading (e.g. "Formulae", "Casks", "Rust").
func (ic IconSet) Group(group string) string {
	if ic.Mode == IconASCII {
		return ""
	}
	low := strings.ToLower(strings.TrimSpace(group))
	for _, rule := range groupIconRules {
		for _, needle := range rule.needles {
			if strings.Contains(low, needle) {
				lane := rule.lane
				if lane == "" {
					lane = state.LaneToolchains
				}
				return ic.Step(rule.stepID, lane)
			}
		}
	}
	if low == "go" || strings.HasPrefix(low, "go ") || strings.HasPrefix(low, "go-") || strings.HasSuffix(low, " go") || strings.Contains(low, " go ") {
		return ic.Step("go-tools", state.LaneToolchains)
	}
	return ic.LaneFallback
}

// HealthIcon returns the aligned leading icon for a Health card row label.
func (ic IconSet) HealthIcon(label string) string {
	if ic.Mode == IconASCII {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "disk":
		return ic.Disk
	case "freed":
		return ic.Broom
	case "homebrew":
		return ic.LaneBrew
	case "docker":
		return ic.Docker
	case "auth":
		return ic.TouchID
	case "versions":
		return ic.LaneToolchains
	default:
		return ic.Shield
	}
}

// AllNerdGlyphs returns all Nerd Font glyphs with labels for diagnostics and invariant tests.
func AllNerdGlyphs() []struct {
	Name  string
	Glyph string
} {
	n := NerdIcons()
	out := []struct {
		Name  string
		Glyph string
	}{
		{"Brand", n.Brand},
		{"TabOverview", n.TabOverview},
		{"TabChanges", n.TabChanges},
		{"TabAttention", n.TabAttention},
		{"TabSteps", n.TabSteps},
		{"TabLogs", n.TabLogs},
		{"TabApps", n.TabApps},
		{"TabHistory", n.TabHistory},
		{"LaneBrew", n.LaneBrew},
		{"LaneToolchains", n.LaneToolchains},
		{"LaneSystem", n.LaneSystem},
		{"LaneServices", n.LaneServices},
		{"LaneWrapup", n.LaneWrapup},
		{"LaneFallback", n.LaneFallback},
		{"KPIUpdates", n.KPIUpdates},
		{"KPIDuration", n.KPIDuration},
		{"KPISpace", n.KPISpace},
		{"KPIHealth", n.KPIHealth},
		{"StatusOK", n.StatusOK},
		{"StatusChanged", n.StatusChanged},
		{"StatusWarn", n.StatusWarn},
		{"StatusFail", n.StatusFail},
		{"StatusRunning", n.StatusRunning},
		{"StatusPending", n.StatusPending},
		{"StatusSkip", n.StatusSkip},
		{"StatusDeferred", n.StatusDeferred},
		{"StatusParallel", n.StatusParallel},
		{"Cursor", n.Cursor},
		{"Expanded", n.Expanded},
		{"Collapsed", n.Collapsed},
		{"Checked", n.Checked},
		{"Unchecked", n.Unchecked},
		{"Arrow", n.Arrow},
		{"Filter", n.Filter},
		{"Search", n.Search},
		{"Palette", n.Palette},
		{"Lock", n.Lock},
		{"TouchID", n.TouchID},
		{"Disk", n.Disk},
		{"Docker", n.Docker},
		{"Clock", n.Clock},
		{"Shield", n.Shield},
		{"Broom", n.Broom},
		{"Apple", n.Apple},
		{"Package", n.Package},
		{"Terminal", n.Terminal},
		{"Autopilot", n.Autopilot},
		{"Play", n.Play},
		{"Snooze", n.Snooze},
		{"Pin", n.Pin},
		{"Rollback", n.Rollback},
		{"Migrate", n.Migrate},
		{"Cached", n.Cached},
		{"Blocked", n.Blocked},
		{"Battery", n.Battery},
		{"Wifi", n.Wifi},
		{"Call", n.Call},
		{"Therm", n.Therm},
		{"CPU", n.CPU},
	}
	for id, g := range n.steps {
		out = append(out, struct {
			Name  string
			Glyph string
		}{"Step:" + id, g})
	}
	return out
}
