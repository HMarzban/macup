package ui

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// arcadeTickMsg advances the hidden NEON DAG mini-game frame by 1 step.
type arcadeTickMsg struct{ seq int }

type arcadeItemKind int

const (
	itemFormula arcadeItemKind = iota // +10 mint bottle
	itemCask                          // +25 electric-teal cask
	itemBoost                         // +50 golden parallel boost (clears hazards + overdrive!)
	itemBroken                        // hazard: broken dependency (-1 shield)
	itemLocked                        // hazard: open running app lock (-1 shield)
)

type arcadeItem struct {
	x    int
	y    int
	kind arcadeItemKind
}

type arcadeBurst struct {
	x    int
	y    int
	ttl  int
	text string
	good bool
}

type arcadeSave struct {
	HighScore int `json:"high_score"`
	BestWave  int `json:"best_wave"`
}

// ArcadeGame is the hidden warm-neon cyberpunk mini-game unlocked by clicking
// the top-left custom brand icon 5 times (or typing "arcade" in the : palette).
type ArcadeGame struct {
	arenaW    int
	arenaH    int
	shipX     int
	items     []arcadeItem
	bursts    []arcadeBurst
	score     int
	highScore int
	bestWave  int
	shields   int
	combo     int
	overdrive int // ticks of 2x score boost remaining
	tick      int
	seq       int
	paused    bool
	gameOver  bool
	rng       *rand.Rand
	savePath  string
}

// NewArcadeGame initializes a fresh NEON DAG mini-game session and loads persistent high scores.
func NewArcadeGame() ArcadeGame {
	home, _ := os.UserHomeDir()
	savePath := ""
	if home != "" {
		savePath = filepath.Join(home, ".local", "share", "macup", "arcade.json")
	}
	g := ArcadeGame{
		arenaW:   56,
		arenaH:   14,
		shipX:    28,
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
		{x: g.arenaW/2 + 10, y: 1, kind: itemCask},
		{x: g.arenaW / 2, y: 0, kind: itemBoost},
	}
}

func (g *ArcadeGame) loadHighScore() {
	if g.savePath == "" {
		return
	}
	data, err := os.ReadFile(g.savePath)
	if err != nil {
		return
	}
	var sv arcadeSave
	if json.Unmarshal(data, &sv) == nil {
		g.highScore = sv.HighScore
		g.bestWave = sv.BestWave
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
	_ = os.MkdirAll(filepath.Dir(g.savePath), 0o755)
	if b, err := json.Marshal(arcadeSave{HighScore: g.highScore, BestWave: g.bestWave}); err == nil {
		_ = os.WriteFile(g.savePath, b, 0o644)
	}
}

func (g *ArcadeGame) reset() {
	g.bursts = nil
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

func (g ArcadeGame) tickCmd() tea.Cmd {
	seq := g.seq
	interval := 85 * time.Millisecond
	if w := g.wave(); w > 1 {
		step := time.Duration(minInt(w-1, 6)) * 6 * time.Millisecond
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

// Step advances the NEON DAG simulation by one tick.
func (g *ArcadeGame) Step() {
	if g.paused || g.gameOver {
		return
	}
	g.tick++
	if g.overdrive > 0 {
		g.overdrive--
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

	// Advance falling objects & evaluate catches/collisions
	shipRow := g.arenaH - 1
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
					g.overdrive = 45
					// Clear all active hazards on screen!
					var clean []arcadeItem
					for _, rem := range kept {
						if rem.kind != itemBroken && rem.kind != itemLocked {
							clean = append(clean, rem)
						}
					}
					kept = clean
					g.bursts = append(g.bursts, arcadeBurst{x: g.shipX, y: shipRow - 2, ttl: 8, text: "2x DAG!", good: true})
				case itemBroken, itemLocked:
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
		case roll < 38:
			kind = itemFormula
		case roll < 60:
			kind = itemCask
		case roll < 68:
			kind = itemBoost
		case roll < 86:
			kind = itemBroken
		default:
			kind = itemLocked
		}
		g.items = append(g.items, arcadeItem{x: x, y: 0, kind: kind})
	}
}

func (g ArcadeGame) mult() int {
	m := 1 + minInt(g.combo/5, 3)
	if g.overdrive > 0 {
		m *= 2
	}
	return m
}

// Render draws the NEON DAG mini-game card centered inside w x bodyH.
func (g ArcadeGame) Render(w, bodyH int, theme Theme) string {
	ascii := theme.IsASCII()
	ic := theme.Icons

	modalW := minInt(w, g.arenaW+8)
	if modalW < 52 {
		modalW = minInt(w, 52)
	}
	iw := CardInnerWidth(modalW, theme)
	aw := minInt(g.arenaW, iw)
	if aw < 30 {
		aw = 30
	}

	// Build arena grid
	grid := make([][]string, g.arenaH)
	for r := 0; r < g.arenaH; r++ {
		grid[r] = make([]string, aw)
		for c := 0; c < aw; c++ {
			grid[r][c] = " "
		}
	}

	// Subtle dusk skyline horizon stars along top/mid rows
	starCh := "·"
	if ascii {
		starCh = "."
	}
	for r := 1; r < g.arenaH-2; r += 3 {
		col := (r*17 + g.tick/4) % aw
		grid[r][col] = theme.Hairline.Render(starCh)
	}

	// Place falling items
	for _, it := range g.items {
		if it.y < 0 || it.y >= g.arenaH || it.x < 0 || it.x >= aw {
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
			if ascii || len(ch) > 1 {
				ch = "X"
			}
			grid[it.y][it.x] = theme.RedBold.Render(ch)
		case itemLocked:
			ch := ic.StatusWarn
			if ascii || len(ch) > 1 {
				ch = "!"
			}
			grid[it.y][it.x] = theme.Yellow.Render(ch)
		}
	}

	// Place ship on bottom row: `< ✦ >`
	sx := minInt(maxInt(2, g.shipX), aw-3)
	shipRow := g.arenaH - 1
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

	// Overlay floating catch/hit bursts
	for _, b := range g.bursts {
		if b.y < 0 || b.y >= g.arenaH {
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
		hudRight = theme.RenderPill(SanitizeText("2× OVERDRIVE", ascii), theme.PillWarn) + "  " + hudRight
	} else if g.mult() > 1 {
		hudRight = theme.RenderPill(SanitizeText(fmt.Sprintf("×%d COMBO", g.mult()), ascii), theme.PillPar) + "  " + hudRight
	}

	var lines []string
	lines = append(lines, FitLineLeftRight(hudLeft, hudRight, iw))
	lines = append(lines, RenderHairline(theme, iw))

	for r := 0; r < g.arenaH; r++ {
		rowStr := strings.Join(grid[r], "")
		if g.paused && r == g.arenaH/2 {
			msg := theme.RenderPill(SanitizeText("PAUSED — press Space to resume", ascii), theme.PillInfo)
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
	legend := fmt.Sprintf("%s +10  %s +25  %s %s   %s/%s dodge",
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
		SanitizeText("2× boost", ascii),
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
	controls := theme.Dim.Render(SanitizeText("5× secret", ascii))
	lines = append(lines, FitLineLeftRight(legend, controls, iw))

	bdrS, bdrC := theme.BorderFocus, theme.BorderFocusC
	if g.overdrive > 0 {
		bdrS, bdrC = theme.BorderWarn, theme.BorderWarnC
	} else if g.gameOver {
		bdrS, bdrC = theme.BorderDanger, theme.BorderDangC
	}
	card := RenderTitledCard(IconPrefix(ic.Brand, "NEON DAG // SECRET ARCADE"), "easter egg unlocked!", lines, modalW, 0, bdrS, bdrC, theme)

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
