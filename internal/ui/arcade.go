package ui

import (
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/HMarzban/macup/internal/state"
)

// arcadeTickMsg advances the hidden NEON DAG mini-game frame by 1 step.
type arcadeTickMsg struct{ seq int }

type arcadeItemKind int

const (
	itemFormula arcadeItemKind = iota // +10 mint bottle
	itemCask                          // +25 electric-teal cask
	itemBoost                         // +50 golden parallel boost (clears hazards + twin-beam 2x overdrive!)
	itemBroken                        // hazard: broken dependency (-1 shield; blast for +15)
	itemLocked                        // hazard: open running app lock (-1 shield; blast for +20)
	itemBossBolt                      // boss projectile (-1 shield; dodge or intercept!)
)

type arcadeItem struct {
	x    int
	y    int
	kind arcadeItemKind
}

type arcadeLaser struct {
	x int
	y int
}

type arcadeBurst struct {
	x    int
	y    int
	ttl  int
	text string
	good bool
}

type arcadeBoss struct {
	active bool
	x      int // center column
	dir    int // -1 or +1
	hp     int
	maxHP  int
	name   string
	hitTTL int
}

type arcadeSave struct {
	HighScore   int `json:"high_score"`
	BestWave    int `json:"best_wave"`
	BossesSlain int `json:"bosses_slain"`
}

// ArcadeGame is the hidden warm-neon cyberpunk terminal arcade unlocked by clicking
// the top-left custom brand emblem 5 times (in macup report, settings, or autopilot)
// or typing "arcade" in the : Command Palette.
type ArcadeGame struct {
	arenaW        int
	arenaH        int
	shipX         int
	items         []arcadeItem
	lasers        []arcadeLaser
	bursts        []arcadeBurst
	boss          arcadeBoss
	lastBossWave  int
	fireCooldown  int
	score         int
	highScore     int
	bestWave      int
	bossesSlain   int
	shields       int
	combo         int
	overdrive     int // ticks of twin-beam 2x score boost remaining
	tick          int
	seq           int
	paused        bool
	gameOver      bool
	rng           *rand.Rand
	savePath      string
}

// NewArcadeGame initializes a fresh NEON DAG 2.0 session and loads persistent high scores.
func NewArcadeGame() ArcadeGame {
	savePath := ""
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" && filepath.IsAbs(xdg) {
		savePath = filepath.Join(xdg, "macup", "arcade.json")
	} else if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
		savePath = filepath.Join(home, ".local", "share", "macup", "arcade.json")
	}
	g := ArcadeGame{
		arenaW:   58,
		arenaH:   15,
		shipX:    29,
		shields:  3,
		rng:      rand.New(rand.NewSource(time.Now().UnixNano())),
		savePath: savePath,
	}
	g.loadHighScore()
	g.seedInitialWave()
	return g
}

func (g *ArcadeGame) seedInitialWave() {
	g.items = []arcadeItem{
		{x: g.arenaW/2 - 14, y: 2, kind: itemFormula},
		{x: g.arenaW/2 + 12, y: 1, kind: itemCask},
		{x: g.arenaW / 2, y: 0, kind: itemBoost},
		{x: g.arenaW/2 - 5, y: 3, kind: itemBroken},
	}
}

func (g *ArcadeGame) loadHighScore() {
	if g.savePath == "" {
		return
	}
	f, err := os.Open(g.savePath)
	if err != nil {
		return
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() || st.Size() > 64*1024 {
		return
	}
	data, err := io.ReadAll(io.LimitReader(f, 64*1024))
	if err != nil {
		return
	}
	var sv arcadeSave
	if json.Unmarshal(data, &sv) == nil {
		if sv.HighScore > 0 {
			g.highScore = sv.HighScore
		}
		if sv.BestWave > 0 {
			g.bestWave = sv.BestWave
		}
		if sv.BossesSlain > 0 {
			g.bossesSlain = sv.BossesSlain
		}
	}
}

func (g *ArcadeGame) persistHighScore() {
	if g.savePath == "" {
		return
	}
	if g.score > g.highScore {
		g.highScore = g.score
	}
	if w := g.wave(); w > g.bestWave {
		g.bestWave = w
	}
	if b, err := json.Marshal(arcadeSave{
		HighScore:   g.highScore,
		BestWave:    g.bestWave,
		BossesSlain: g.bossesSlain,
	}); err == nil {
		_ = state.WriteAtomic(g.savePath, b, 0o600)
	}
}

func (g *ArcadeGame) reset() {
	g.lasers = nil
	g.bursts = nil
	g.boss = arcadeBoss{}
	g.lastBossWave = 0
	g.fireCooldown = 0
	g.shipX = g.arenaW / 2
	g.score = 0
	g.shields = 3
	g.combo = 0
	g.overdrive = 0
	g.tick = 0
	g.paused = false
	g.gameOver = false
	g.seedInitialWave()
}

func (g ArcadeGame) wave() int {
	return 1 + g.score/150
}

func (g ArcadeGame) rankTitle() string {
	switch {
	case g.score >= 1400 || g.highScore >= 1400:
		return "Neon Sovereign"
	case g.score >= 800 || g.highScore >= 800:
		return "Kernel Breaker"
	case g.score >= 400 || g.highScore >= 400:
		return "DAG Architect"
	case g.score >= 150 || g.highScore >= 150:
		return "Cask Runner"
	default:
		return "Brew Apprentice"
	}
}

func (g ArcadeGame) tickCmd() tea.Cmd {
	seq := g.seq
	interval := 82 * time.Millisecond
	if w := g.wave(); w > 1 {
		step := time.Duration(minInt(w-1, 6)) * 5 * time.Millisecond
		interval -= step
	}
	return tea.Tick(interval, func(time.Time) tea.Msg {
		return arcadeTickMsg{seq: seq}
	})
}

func (g *ArcadeGame) moveShip(delta int) {
	if g.paused || g.gameOver {
		return
	}
	g.shipX += delta
	if g.shipX < 2 {
		g.shipX = 2
	}
	if g.shipX > g.arenaW-3 {
		g.shipX = g.arenaW - 3
	}
}

// Fire launches a plasma beam (or twin wing beams during 2x overdrive!) straight upward.
func (g *ArcadeGame) Fire() {
	if g.paused || g.gameOver || g.fireCooldown > 0 {
		return
	}
	shipRow := g.arenaH - 2
	if g.overdrive > 0 {
		g.lasers = append(g.lasers,
			arcadeLaser{x: maxInt(1, g.shipX-1), y: shipRow - 1},
			arcadeLaser{x: minInt(g.arenaW-2, g.shipX+1), y: shipRow - 1},
		)
		g.fireCooldown = 1
	} else {
		g.lasers = append(g.lasers, arcadeLaser{x: g.shipX, y: shipRow - 1})
		g.fireCooldown = 2
	}
}

// HandleKey processes arcade controls cleanly across Report, Settings, and Autopilot views.
// Returns (closed, quitApp).
func (g *ArcadeGame) HandleKey(msg tea.KeyMsg) (closed bool, quitApp bool) {
	switch msg.String() {
	case "esc", "q":
		g.persistHighScore()
		return true, false
	case "ctrl+c":
		g.persistHighScore()
		return true, true
	case "left", "a", "h":
		g.moveShip(-3)
	case "right", "d", "l":
		g.moveShip(3)
	case " ", "up", "w", "k":
		g.Fire()
	case "p":
		if !g.gameOver {
			g.paused = !g.paused
		}
	case "r":
		g.reset()
	}
	return false, false
}

func (g *ArcadeGame) spawnBoss(wave int) {
	names := []string{"STALE LOCK", "KERNEL PANIC", "DYLD HYDRA", "ZOMBIE CASK"}
	name := names[(wave/3)%len(names)]
	hp := 10 + (wave/3)*4
	g.boss = arcadeBoss{
		active: true,
		x:      g.arenaW / 2,
		dir:    1,
		hp:     hp,
		maxHP:  hp,
		name:   name,
	}
	g.lastBossWave = wave
	g.bursts = append(g.bursts, arcadeBurst{x: g.arenaW / 2, y: 3, ttl: 10, text: "BOSS: " + name, good: false})
}

func isHazardKind(k arcadeItemKind) bool {
	return k == itemBroken || k == itemLocked || k == itemBossBolt
}

// Step advances the NEON DAG 2.0 simulation by one tick (lasers, boss, items, bursts).
func (g *ArcadeGame) Step() {
	if g.paused || g.gameOver {
		return
	}
	g.tick++
	if g.overdrive > 0 {
		g.overdrive--
	}
	if g.fireCooldown > 0 {
		g.fireCooldown--
	}
	if g.boss.hitTTL > 0 {
		g.boss.hitTTL--
	}

	// Age particle bursts
	keptBursts := g.bursts[:0]
	for _, b := range g.bursts {
		b.ttl--
		if b.ttl > 0 {
			keptBursts = append(keptBursts, b)
		}
	}
	g.bursts = keptBursts

	// Trigger boss on every 3rd wave (3, 6, 9, ...)
	if w := g.wave(); !g.boss.active && w >= 3 && w%3 == 0 && w > g.lastBossWave {
		g.spawnBoss(w)
	}

	// Move boss horizontally and fire slow warning bolts
	if g.boss.active {
		if g.tick%2 == 0 {
			g.boss.x += g.boss.dir
			if g.boss.x <= 6 {
				g.boss.x = 6
				g.boss.dir = 1
			} else if g.boss.x >= g.arenaW-7 {
				g.boss.x = g.arenaW - 7
				g.boss.dir = -1
			}
		}
		if g.tick%9 == 0 {
			g.items = append(g.items, arcadeItem{x: g.boss.x, y: 2, kind: itemBossBolt})
		}
	}

	// Advance player plasma lasers upward & test collisions against hazards & boss!
	var liveLasers []arcadeLaser
	for _, lz := range g.lasers {
		lz.y -= 2
		if lz.y < 0 {
			continue
		}
		// Check boss hit (rows 0..2, width +/-5 around boss.x)
		if g.boss.active && lz.y <= 2 && lz.x >= g.boss.x-5 && lz.x <= g.boss.x+5 {
			dmg := 1
			if g.overdrive > 0 {
				dmg = 2
			}
			g.boss.hp -= dmg
			g.boss.hitTTL = 2
			g.bursts = append(g.bursts, arcadeBurst{x: lz.x, y: 2, ttl: 3, text: "*", good: true})
			if g.boss.hp <= 0 {
				g.boss.active = false
				g.bossesSlain++
				pts := 250 * g.mult()
				g.score += pts
				if g.shields < 3 {
					g.shields++
				}
				g.bursts = append(g.bursts, arcadeBurst{x: g.boss.x, y: 2, ttl: 10, text: fmt.Sprintf("+%d +HP!", pts), good: true})
				// Clear boss bolts on kill
				var clean []arcadeItem
				for _, it := range g.items {
					if it.kind != itemBossBolt {
						clean = append(clean, it)
					}
				}
				g.items = clean
				if g.score > g.highScore {
					g.highScore = g.score
				}
			}
			continue
		}
		// Check hazard hit (passes cleanly through friendly formulae/casks/boosts!)
		consumed := false
		for i := range g.items {
			it := g.items[i]
			if !isHazardKind(it.kind) {
				continue
			}
			if it.x >= lz.x-1 && it.x <= lz.x+1 && it.y >= lz.y-1 && it.y <= lz.y+1 {
				pts := 15 * g.mult()
				label := "ZAP!"
				if it.kind == itemLocked {
					pts = 20 * g.mult()
					label = "FREE!"
				} else if it.kind == itemBossBolt {
					pts = 10 * g.mult()
					label = "PARRY"
				}
				g.score += pts
				g.combo++
				g.bursts = append(g.bursts, arcadeBurst{x: it.x, y: maxInt(1, it.y), ttl: 5, text: label, good: true})
				g.items = append(g.items[:i], g.items[i+1:]...)
				consumed = true
				if g.score > g.highScore {
					g.highScore = g.score
				}
				break
			}
		}
		if !consumed {
			liveLasers = append(liveLasers, lz)
		}
	}
	g.lasers = liveLasers

	// Advance falling objects & evaluate ship catches/collisions (ship sits on arenaH-2 above neon skyline!)
	shipRow := g.arenaH - 2
	kept := g.items[:0]
	for _, it := range g.items {
		it.y++
		if it.y >= shipRow {
			hit := it.x >= g.shipX-2 && it.x <= g.shipX+2
			if hit {
				switch it.kind {
				case itemFormula:
					g.combo++
					pts := 10 * g.mult()
					g.score += pts
					g.bursts = append(g.bursts, arcadeBurst{x: it.x, y: shipRow - 1, ttl: 5, text: fmt.Sprintf("+%d", pts), good: true})
				case itemCask:
					g.combo++
					pts := 25 * g.mult()
					g.score += pts
					g.bursts = append(g.bursts, arcadeBurst{x: it.x, y: shipRow - 1, ttl: 6, text: fmt.Sprintf("+%d", pts), good: true})
				case itemBoost:
					g.combo += 2
					pts := 50 * g.mult()
					g.score += pts
					g.overdrive = 50
					var clean []arcadeItem
					for _, rem := range kept {
						if !isHazardKind(rem.kind) {
							clean = append(clean, rem)
						}
					}
					kept = clean
					g.bursts = append(g.bursts, arcadeBurst{x: g.shipX, y: shipRow - 2, ttl: 8, text: "2x TWIN!", good: true})
				case itemBroken, itemLocked, itemBossBolt:
					g.combo = 0
					g.shields--
					g.bursts = append(g.bursts, arcadeBurst{x: it.x, y: shipRow - 1, ttl: 6, text: "HIT!", good: false})
					if g.shields <= 0 {
						g.gameOver = true
						g.persistHighScore()
					}
				}
				if g.score > g.highScore {
					g.highScore = g.score
				}
			}
			continue
		}
		kept = append(kept, it)
	}
	g.items = kept

	// Spawn rate scales smoothly with wave
	spawnEvery := maxInt(2, 5-minInt(g.wave()-1, 3))
	if g.tick%spawnEvery == 0 && !g.gameOver {
		x := 2 + g.rng.Intn(g.arenaW-4)
		roll := g.rng.Intn(100)
		var kind arcadeItemKind
		switch {
		case roll < 35:
			kind = itemFormula
		case roll < 56:
			kind = itemCask
		case roll < 64:
			kind = itemBoost
		case roll < 84:
			kind = itemBroken
		default:
			kind = itemLocked
		}
		startY := 0
		if g.boss.active {
			startY = 2
		}
		g.items = append(g.items, arcadeItem{x: x, y: startY, kind: kind})
	}
}

func (g ArcadeGame) mult() int {
	m := 1 + minInt(g.combo/5, 3)
	if g.overdrive > 0 {
		m *= 2
	}
	return m
}

// Render draws the NEON DAG 2.0 mini-game card centered inside w x bodyH.
func (g ArcadeGame) Render(w, bodyH int, theme Theme) string {
	ascii := theme.IsASCII()
	ic := theme.Icons

	modalW := minInt(w, g.arenaW+8)
	if modalW < 54 {
		modalW = minInt(w, 54)
	}
	iw := CardInnerWidth(modalW, theme)
	if iw < 30 {
		msg := []string{
			theme.YellowB.Render("Terminal too narrow for NEON DAG Arcade."),
			theme.Dim.Render("Widen terminal to at least 42 columns (Esc to close)."),
		}
		return RenderTitledCard(IconPrefix(ic.Brand, "NEON DAG // SECRET ARCADE"), "narrow", msg, maxInt(24, modalW), 0, theme.BorderFocus, theme.BorderFocusC, theme)
	}
	aw := minInt(g.arenaW, iw)

	grid := make([][]string, g.arenaH)
	for r := 0; r < g.arenaH; r++ {
		grid[r] = make([]string, aw)
		for c := 0; c < aw; c++ {
			grid[r][c] = " "
		}
	}

	// Drifting dusk stars
	starCh := "·"
	if ascii {
		starCh = "."
	}
	for r := 1; r < g.arenaH-3; r += 3 {
		col := (r*17 + g.tick/4) % aw
		grid[r][col] = theme.Hairline.Render(starCh)
	}

	// Animated warm-neon cyberpunk skyline silhouette along bottom row (arenaH-1)
	skyGlyphs := []rune("▁▂▄▃▆▂▅▃▁▄▂▇▃▅▁▂▃▆▂▄▁▅▃▂")
	if ascii {
		skyGlyphs = []rune("._^=-_#=_^.-=#_^-_.=^#_.")
	}
	skyRow := g.arenaH - 1
	shift := (g.tick / 3) % len(skyGlyphs)
	for c := 0; c < aw; c++ {
		ch := string(skyGlyphs[(c+shift)%len(skyGlyphs)])
		grid[skyRow][c] = theme.Hairline.Render(ch)
	}

	// Boss mothership on row 1
	if g.boss.active {
		bx := minInt(maxInt(5, g.boss.x), aw-6)
		body := "╠═[BOSS]═╣"
		if ascii {
			body = "<=[BOSS]=>"
		}
		bSty := theme.RedBold
		if g.boss.hitTTL > 0 {
			bSty = theme.YellowB
		}
		startX := bx - len([]rune(body))/2
		for i, ch := range []rune(body) {
			if startX+i >= 0 && startX+i < aw {
				grid[1][startX+i] = bSty.Render(string(ch))
			}
		}
	}

	// Player plasma beams
	beamCh := "┃"
	if ascii {
		beamCh = "|"
	}
	beamSty := theme.Title
	if g.overdrive > 0 {
		beamSty = theme.YellowB
	}
	for _, lz := range g.lasers {
		if lz.y >= 0 && lz.y < skyRow && lz.x >= 0 && lz.x < aw {
			grid[lz.y][lz.x] = beamSty.Render(beamCh)
		}
	}

	// Falling items & hazards
	for _, it := range g.items {
		if it.y < 0 || it.y >= skyRow || it.x < 0 || it.x >= aw {
			continue
		}
		switch it.kind {
		case itemFormula:
			ch := ic.KPIUpdates
			if ascii || ch == "" {
				ch = "^"
			}
			grid[it.y][it.x] = theme.GreenBold.Render(ch)
		case itemCask:
			ch := ic.Package
			if ascii || ch == "" {
				ch = "#"
			}
			grid[it.y][it.x] = theme.Cyan.Render(ch)
		case itemBoost:
			ch := "\uF0E7"
			if theme.IconMode == IconUnicode {
				ch = "↯"
			} else if ascii {
				ch = "*"
			}
			grid[it.y][it.x] = theme.YellowB.Render(ch)
		case itemBroken:
			ch := ic.StatusFail
			if ascii || len([]rune(ch)) > 1 {
				ch = "X"
			}
			grid[it.y][it.x] = theme.RedBold.Render(ch)
		case itemLocked:
			ch := ic.StatusWarn
			if ascii || len([]rune(ch)) > 1 {
				ch = "!"
			}
			grid[it.y][it.x] = theme.Yellow.Render(ch)
		case itemBossBolt:
			ch := "▼"
			if ascii {
				ch = "v"
			}
			grid[it.y][it.x] = theme.RedBold.Render(ch)
		}
	}

	// Ship on arenaH-2 + glowing thruster pulse on skyline row directly below ship!
	sx := minInt(maxInt(2, g.shipX), aw-3)
	shipRow := g.arenaH - 2
	shipGlyph := ic.Brand
	if shipGlyph == "" || len([]rune(shipGlyph)) > 1 {
		shipGlyph = "*"
	}
	wingL, wingR := "╰", "╯"
	if ascii {
		wingL, wingR = "<", ">"
	}
	shipSty := theme.Title
	if g.overdrive > 0 {
		shipSty = theme.YellowB
	}
	grid[shipRow][sx-2] = theme.Magenta.Render(wingL)
	grid[shipRow][sx-1] = shipSty.Render("─")
	grid[shipRow][sx] = shipSty.Render(shipGlyph)
	grid[shipRow][sx+1] = shipSty.Render("─")
	grid[shipRow][sx+2] = theme.Magenta.Render(wingR)
	if ascii {
		grid[shipRow][sx-1] = "="
		grid[shipRow][sx+1] = "="
	}
	thrustCh := "╽"
	if g.tick%2 == 0 {
		thrustCh = "∙"
	}
	if ascii {
		thrustCh = ":"
		if g.tick%2 == 0 {
			thrustCh = "."
		}
	}
	grid[skyRow][sx] = shipSty.Render(thrustCh)

	// Floating bursts
	for _, b := range g.bursts {
		if b.y < 0 || b.y >= skyRow {
			continue
		}
		startX := minInt(maxInt(0, b.x-len(b.text)/2), aw-len(b.text))
		sty := theme.GreenBold
		if !b.good {
			sty = theme.RedBold
		}
		for i, ch := range b.text {
			if startX+i >= 0 && startX+i < aw {
				grid[b.y][startX+i] = sty.Render(string(ch))
			}
		}
	}

	// HUD row
	heart := "\uF004"
	if theme.IconMode == IconUnicode {
		heart = "♥"
	} else if ascii {
		heart = "+"
	}
	var shBits []string
	for i := 0; i < 3; i++ {
		if i < g.shields {
			shBits = append(shBits, theme.RedBold.Render(heart))
		} else {
			shBits = append(shBits, theme.Hairline.Render(heart))
		}
	}
	hudLeft := fmt.Sprintf("%s %s  %s %s  %s %s",
		theme.Dim.Render("SCORE"), theme.HeroValue.Render(fmt.Sprintf("%04d", g.score)),
		theme.Dim.Render("BEST"), theme.YellowB.Render(fmt.Sprintf("%04d", g.highScore)),
		theme.Dim.Render("WAVE"), theme.Cyan.Render(fmt.Sprintf("%d", g.wave())),
	)
	hudRight := strings.Join(shBits, " ")
	if g.overdrive > 0 {
		hudRight = theme.RenderPill(SanitizeText("2× TWIN BEAM", ascii), theme.PillWarn) + "  " + hudRight
	} else if g.mult() > 1 {
		hudRight = theme.RenderPill(SanitizeText(fmt.Sprintf("×%d COMBO", g.mult()), ascii), theme.PillPar) + "  " + hudRight
	}

	var lines []string
	lines = append(lines, FitLineLeftRight(hudLeft, hudRight, iw))
	if g.boss.active {
		barW := 16
		filled := (g.boss.hp * barW) / maxInt(1, g.boss.maxHP)
		if filled < 1 && g.boss.hp > 0 {
			filled = 1
		}
		fillCh, emptyCh := "█", "░"
		if ascii {
			fillCh, emptyCh = "#", "-"
		}
		hpBar := theme.RedBold.Render(strings.Repeat(fillCh, filled)) + theme.Hairline.Render(strings.Repeat(emptyCh, barW-filled))
		lines = append(lines, FitLineLeftRight(theme.RedBold.Render("BOSS: "+g.boss.name), hpBar, iw))
	} else {
		lines = append(lines, RenderHairline(theme, iw))
	}

	for r := 0; r < g.arenaH; r++ {
		rowStr := strings.Join(grid[r], "")
		if g.paused && r == g.arenaH/2 {
			msg := theme.RenderPill(SanitizeText("PAUSED — press [p] to resume", ascii), theme.PillInfo)
			rowStr = strings.Repeat(" ", maxInt(0, (aw-lipgloss.Width(msg))/2)) + msg
		} else if g.gameOver && r == g.arenaH/2-1 {
			msg := theme.RenderPill(SanitizeText("DAG OVERLOADED — GAME OVER", ascii), theme.PillFail)
			rowStr = strings.Repeat(" ", maxInt(0, (aw-lipgloss.Width(msg))/2)) + msg
		} else if g.gameOver && r == g.arenaH/2+1 {
			msg := theme.Bold.Render(SanitizeText(fmt.Sprintf("Score %d  ·  Best %d  ·  [r] replay  [Esc] return", g.score, g.highScore), ascii))
			rowStr = strings.Repeat(" ", maxInt(0, (aw-lipgloss.Width(msg))/2)) + msg
		}
		lines = append(lines, rowStr)
	}

	lines = append(lines, RenderHairline(theme, iw))
	legend := fmt.Sprintf("%s+10 %s+25 %s2x  %s/%s blast",
		theme.GreenBold.Render(fallbackStr(ic.KPIUpdates, "^")),
		theme.Cyan.Render(fallbackStr(ic.Package, "#")),
		theme.YellowB.Render(func() string {
			if ascii {
				return "*"
			}
			if theme.IconMode == IconUnicode {
				return "↯"
			}
			return "\uF0E7"
		}()),
		theme.RedBold.Render(func() string {
			if ascii {
				return "X"
			}
			return ic.StatusFail
		}()),
		theme.Yellow.Render(func() string {
			if ascii {
				return "!"
			}
			return ic.StatusWarn
		}()),
	)
	rankCue := theme.Dim.Render(SanitizeText(g.rankTitle(), ascii))
	lines = append(lines, FitLineLeftRight(legend, rankCue, iw))

	bdrS, bdrC := theme.BorderFocus, theme.BorderFocusC
	if g.boss.active || g.gameOver {
		bdrS, bdrC = theme.BorderDanger, theme.BorderDangC
	} else if g.overdrive > 0 {
		bdrS, bdrC = theme.BorderWarn, theme.BorderWarnC
	}
	card := RenderTitledCard(IconPrefix(ic.Brand, "NEON DAG // SECRET ARCADE"), SanitizeText(g.rankTitle(), ascii), lines, modalW, 0, bdrS, bdrC, theme)

	cardLines := strings.Split(card, "\n")
	padLeft := ""
	if modalW < w {
		padLeft = strings.Repeat(" ", (w-modalW)/2)
	}
	topPad := 0
	if len(cardLines) < bodyH {
		topPad = (bodyH - len(cardLines)) / 2
		if topPad > 3 {
			topPad = 2
		}
	}
	var out []string
	for i := 0; i < topPad; i++ {
		out = append(out, "")
	}
	for _, cl := range cardLines {
		if len(out) >= bodyH {
			break
		}
		out = append(out, padLeft+cl)
	}
	return padToHeight(strings.Join(out, "\n"), bodyH)
}

// brandTapTracker tracks rapid clicks on the top-left custom brand emblem across views.
type brandTapTracker struct {
	clicks  int
	lastTap time.Time
}

// tap registers a click on the brand emblem and returns (unlockNow, hintToast).
func (b *brandTapTracker) tap(brandGlyph string) (bool, string) {
	if time.Since(b.lastTap) > 4*time.Second {
		b.clicks = 0
	}
	b.clicks++
	b.lastTap = time.Now()
	g := fallbackStr(brandGlyph, "*")
	switch b.clicks {
	case 1:
		return false, g + "  macup · tap the emblem again… (1/5)"
	case 2:
		return false, g + "  warm neon hums… (2/5)"
	case 3:
		return false, g + "  signal detected behind the DAG… (3/5)"
	case 4:
		return false, g + "  one more click to jack into NEON DAG… (4/5)"
	default:
		b.clicks = 0
		return true, ""
	}
}
