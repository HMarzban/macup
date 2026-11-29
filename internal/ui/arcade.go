package ui

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/HMarzban/macup/internal/state"
	tea "github.com/charmbracelet/bubbletea"
)

// arcadeTickMsg advances the hidden NEON DAG mini-game frame by 1 step (~30 FPS).
type arcadeTickMsg struct{ seq int }

type arcadeItemKind int

const (
	itemFormula  arcadeItemKind = iota // +10 mint bottle
	itemCask                           // +25 electric-teal cask
	itemBoost                          // +50 golden parallel boost (clears hazards + twin-beam 2x overdrive!)
	itemBroken                         // hazard: broken dependency (-1 shield; blast for +15)
	itemLocked                         // hazard: open running app lock (-1 shield; blast for +20)
	itemBossBolt                       // boss projectile (-1 shield; dodge or intercept!)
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
	shipPos       float64
	shipVel       float64
	mouseTarget   float64 // < 0 when inactive; smooth glide target when mouse clicked/dragged
	autoFire      bool
	invulnTicks   int
	fallAccum     float64
	spawnAccum    float64
	bossMoveAccum float64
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

// NewArcadeGame initializes a fresh NEON DAG session and loads persistent high scores.
func NewArcadeGame() ArcadeGame {
	savePath := ""
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" && filepath.IsAbs(xdg) {
		savePath = filepath.Join(xdg, "macup", "arcade.json")
	} else if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
		savePath = filepath.Join(home, ".local", "share", "macup", "arcade.json")
	}
	g := ArcadeGame{
		arenaW:      76,
		arenaH:      22,
		shipX:       38,
		shipPos:     38,
		mouseTarget: -1,
		shields:     3,
		rng:         rand.New(rand.NewSource(time.Now().UnixNano())),
		savePath:    savePath,
	}
	g.loadHighScore()
	g.seedInitialWave()
	return g
}

// Resize adapts the arena width and height to the live terminal viewport while
// keeping the ship and active entities proportionally clamped inside bounds.
func (g *ArcadeGame) Resize(shellW, bodyH int) {
	if shellW <= 0 || bodyH <= 0 {
		return
	}
	_, newW, newH := arcadeModalDims(shellW, bodyH)
	if newW == g.arenaW && newH == g.arenaH {
		return
	}
	oldW := g.arenaW
	if oldW <= 0 {
		oldW = newW
	}
	ratio := g.shipPos / float64(oldW)
	g.arenaW = newW
	g.arenaH = newH
	g.shipPos = clampFloat(ratio*float64(newW), 2, float64(newW-3))
	g.shipX = int(math.Round(g.shipPos))
	if g.mouseTarget >= 0 {
		g.mouseTarget = clampFloat(g.mouseTarget, 2, float64(newW-3))
	}
	if g.boss.active {
		g.boss.x = minInt(maxInt(6, g.boss.x), maxInt(6, newW-7))
	}
	maxItemY := maxInt(1, newH-3)
	for i := range g.items {
		g.items[i].x = minInt(maxInt(2, g.items[i].x), newW-3)
		if g.items[i].y > maxItemY {
			g.items[i].y = maxItemY
		}
	}
	for i := range g.lasers {
		g.lasers[i].x = minInt(maxInt(1, g.lasers[i].x), newW-2)
		if g.lasers[i].y > maxItemY {
			g.lasers[i].y = maxItemY
		}
	}
	if g.tick == 0 && g.score == 0 {
		g.shipX = newW / 2
		g.shipPos = float64(g.shipX)
		g.seedInitialWave()
	}
}

func (g *ArcadeGame) seedInitialWave() {
	mid := g.arenaW / 2
	g.items = []arcadeItem{
		{x: maxInt(3, mid-18), y: 2, kind: itemFormula},
		{x: minInt(g.arenaW-4, mid+16), y: 1, kind: itemCask},
		{x: mid, y: 0, kind: itemBoost},
		{x: maxInt(3, mid-7), y: 4, kind: itemBroken},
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
	g.invulnTicks = 0
	g.fallAccum = 0
	g.spawnAccum = 0
	g.bossMoveAccum = 0
	g.shipX = g.arenaW / 2
	g.shipPos = float64(g.shipX)
	g.shipVel = 0
	g.mouseTarget = -1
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

// tickCmd schedules a smooth ~30 FPS (33ms) simulation tick so ship steering,
// plasma beams, and parallax feel fluid across macOS terminals.
func (g ArcadeGame) tickCmd() tea.Cmd {
	seq := g.seq
	return tea.Tick(33*time.Millisecond, func(time.Time) tea.Msg {
		return arcadeTickMsg{seq: seq}
	})
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// Steer applies immediate 1-column precision plus smooth glide momentum in dir (-1 left, +1 right),
// masking OS key-repeat delay while reversing instantly with zero slippery overshoot.
func (g *ArcadeGame) Steer(dir int, dash bool) {
	if g.paused || g.gameOver || dir == 0 {
		return
	}
	g.mouseTarget = -1
	fdir := float64(dir)
	// Instant direction reversal (zero icy drift)
	if (fdir < 0 && g.shipVel > 0) || (fdir > 0 && g.shipVel < 0) {
		g.shipVel = 0
	}
	if dash {
		g.shipPos += fdir * 2.0
		g.shipVel = fdir * 2.4
	} else {
		g.shipPos += fdir * 1.0
		targetVel := g.shipVel + fdir*0.85
		if math.Abs(targetVel) < 1.05 {
			targetVel = fdir * 1.05
		}
		g.shipVel = clampFloat(targetVel, -1.65, 1.65)
	}
	g.syncShipBounds()
}

// Brake halts glide momentum immediately for pinpoint aiming.
func (g *ArcadeGame) Brake() {
	if g.paused || g.gameOver {
		return
	}
	g.shipVel = 0
	g.mouseTarget = -1
}

func (g *ArcadeGame) syncShipBounds() {
	minX := 2.0
	maxX := float64(maxInt(2, g.arenaW-3))
	if g.shipPos <= minX {
		g.shipPos = minX
		if g.shipVel < 0 {
			g.shipVel = 0
		}
	} else if g.shipPos >= maxX {
		g.shipPos = maxX
		if g.shipVel > 0 {
			g.shipVel = 0
		}
	}
	g.shipX = int(math.Round(g.shipPos))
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
		g.fireCooldown = 3
	} else {
		g.lasers = append(g.lasers, arcadeLaser{x: g.shipX, y: shipRow - 1})
		g.fireCooldown = 5
	}
}

// HandleMouse maps clicks, click-and-drag motion, right-click fire, and wheel scrolls
// onto exact arena coordinates for effortless pointer piloting across all hosts.
func (g *ArcadeGame) HandleMouse(msg tea.MouseMsg, shellW, bodyH, marginCols int) {
	if g.paused || g.gameOver {
		return
	}
	if msg.Action == tea.MouseActionPress {
		switch msg.Button {
		case tea.MouseButtonWheelUp, tea.MouseButtonWheelLeft:
			g.Steer(-1, false)
			return
		case tea.MouseButtonWheelDown, tea.MouseButtonWheelRight:
			g.Steer(1, false)
			return
		case tea.MouseButtonRight:
			g.Fire()
			return
		}
	}
	isLeftPress := msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft
	isLeftDrag := msg.Action == tea.MouseActionMotion && msg.Button == tea.MouseButtonLeft
	if !isLeftPress && !isLeftDrag {
		return
	}
	modalW, _, _ := arcadeModalDims(shellW, bodyH)
	padLeft := maxInt(0, (shellW-modalW)/2)
	arenaLeft := marginCols + padLeft + 3 // 1 border + 2 inner padding
	col := clampFloat(float64(msg.X-arenaLeft), 2, float64(maxInt(2, g.arenaW-3)))
	g.mouseTarget = col
	g.shipVel = 0
	if isLeftPress {
		g.Fire()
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
		g.Steer(-1, false)
	case "right", "d", "l":
		g.Steer(1, false)
	case "shift+left", "A", "H":
		g.Steer(-1, true)
	case "shift+right", "D", "L":
		g.Steer(1, true)
	case "down", "s", "j":
		g.Brake()
	case " ", "up", "w", "k":
		g.Fire()
	case "f":
		if !g.gameOver {
			g.autoFire = !g.autoFire
		}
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
	hp := 12 + (wave/3)*5
	g.boss = arcadeBoss{
		active: true,
		x:      g.arenaW / 2,
		dir:    1,
		hp:     hp,
		maxHP:  hp,
		name:   name,
	}
	g.lastBossWave = wave
	g.bursts = append(g.bursts, arcadeBurst{x: g.arenaW / 2, y: 3, ttl: 24, text: "BOSS: " + name, good: false})
}

func isHazardKind(k arcadeItemKind) bool {
	return k == itemBroken || k == itemLocked || k == itemBossBolt
}

// Step advances the NEON DAG simulation by one ~30 FPS frame (ship glide, lasers, boss, items, bursts).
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
	if g.invulnTicks > 0 {
		g.invulnTicks--
	}
	if g.boss.hitTTL > 0 {
		g.boss.hitTTL--
	}

	// 1. Smooth ship physics (mouse glide target or keyboard velocity with ease-out damping)
	if g.mouseTarget >= 0 {
		diff := g.mouseTarget - g.shipPos
		if math.Abs(diff) <= 0.45 {
			g.shipPos = g.mouseTarget
			g.shipVel = 0
			g.mouseTarget = -1
		} else {
			step := clampFloat(diff*0.35, -2.2, 2.2)
			g.shipVel = step
			g.shipPos += step
		}
		g.syncShipBounds()
	} else if g.shipVel != 0 {
		g.shipPos += g.shipVel
		g.shipVel *= 0.78
		if math.Abs(g.shipVel) < 0.10 {
			g.shipVel = 0
		}
		g.syncShipBounds()
	}

	// Optional auto-fire
	if g.autoFire && g.fireCooldown == 0 {
		g.Fire()
	}

	// 2. Age particle bursts
	keptBursts := g.bursts[:0]
	for _, b := range g.bursts {
		b.ttl--
		if b.ttl > 0 {
			keptBursts = append(keptBursts, b)
		}
	}
	g.bursts = keptBursts

	// 3. Trigger boss on every 3rd wave (3, 6, 9, ...)
	if w := g.wave(); !g.boss.active && w >= 3 && w%3 == 0 && w > g.lastBossWave {
		g.spawnBoss(w)
	}

	// 4. Move boss smoothly and fire readable warning bolts
	if g.boss.active {
		g.bossMoveAccum += 0.28 + float64(minInt(g.wave()/3, 4))*0.04
		if g.bossMoveAccum >= 1.0 {
			g.bossMoveAccum -= 1.0
			g.boss.x += g.boss.dir
			if g.boss.x <= 6 {
				g.boss.x = 6
				g.boss.dir = 1
			} else if g.boss.x >= g.arenaW-7 {
				g.boss.x = g.arenaW - 7
				g.boss.dir = -1
			}
		}
		if g.tick%24 == 0 {
			g.items = append(g.items, arcadeItem{x: g.boss.x, y: 2, kind: itemBossBolt})
		}
	}

	// 5. Advance player plasma lasers upward (1 row/tick at 30 FPS — crisp & zero row-skipping!)
	var liveLasers []arcadeLaser
	for _, lz := range g.lasers {
		lz.y--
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
			g.boss.hitTTL = 4
			g.bursts = append(g.bursts, arcadeBurst{x: lz.x, y: 2, ttl: 7, text: "*", good: true})
			if g.boss.hp <= 0 {
				g.boss.active = false
				g.bossesSlain++
				pts := 250 * g.mult()
				g.score += pts
				if g.shields < 3 {
					g.shields++
				}
				g.bursts = append(g.bursts, arcadeBurst{x: g.boss.x, y: 2, ttl: 24, text: fmt.Sprintf("+%d +HP!", pts), good: true})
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
				g.bursts = append(g.bursts, arcadeBurst{x: it.x, y: maxInt(1, it.y), ttl: 14, text: label, good: true})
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

	// 6. Advance falling objects at a comfortable, fair wave-scaled speed
	fallRate := 0.20 + float64(minInt(g.wave()-1, 7))*0.025
	g.fallAccum += fallRate
	fallRows := 0
	for g.fallAccum >= 1.0 {
		g.fallAccum -= 1.0
		fallRows++
	}
	if fallRows > 0 {
		shipRow := g.arenaH - 2
		kept := g.items[:0]
		for _, it := range g.items {
			it.y += fallRows
			if it.y >= shipRow {
				// Forgiving catch radius (+/-3) for friendly items; honest hull radius (+/-2) for hazards
				if !isHazardKind(it.kind) && it.x >= g.shipX-3 && it.x <= g.shipX+3 {
					switch it.kind {
					case itemFormula:
						g.combo++
						pts := 10 * g.mult()
						g.score += pts
						g.bursts = append(g.bursts, arcadeBurst{x: it.x, y: shipRow - 1, ttl: 14, text: fmt.Sprintf("+%d", pts), good: true})
					case itemCask:
						g.combo++
						pts := 25 * g.mult()
						g.score += pts
						g.bursts = append(g.bursts, arcadeBurst{x: it.x, y: shipRow - 1, ttl: 16, text: fmt.Sprintf("+%d", pts), good: true})
					case itemBoost:
						g.combo += 2
						pts := 50 * g.mult()
						g.score += pts
						g.overdrive = 135
						var clean []arcadeItem
						for _, rem := range kept {
							if !isHazardKind(rem.kind) {
								clean = append(clean, rem)
							}
						}
						kept = clean
						g.bursts = append(g.bursts, arcadeBurst{x: g.shipX, y: shipRow - 2, ttl: 22, text: "2x TWIN!", good: true})
					}
					if g.score > g.highScore {
						g.highScore = g.score
					}
				} else if isHazardKind(it.kind) && g.invulnTicks == 0 && it.x >= g.shipX-2 && it.x <= g.shipX+2 {
					g.combo = 0
					g.shields--
					g.invulnTicks = 28
					g.bursts = append(g.bursts, arcadeBurst{x: it.x, y: shipRow - 1, ttl: 16, text: "HIT!", good: false})
					if g.shields <= 0 {
						g.gameOver = true
						g.persistHighScore()
					}
				}
				continue
			}
			kept = append(kept, it)
		}
		g.items = kept
	}

	// 7. Spawn rate scales smoothly with wave & arena width
	spawnRate := 0.085 + float64(minInt(g.wave()-1, 6))*0.015
	if g.arenaW >= 78 {
		spawnRate *= 1.15
	}
	g.spawnAccum += spawnRate
	if g.spawnAccum >= 1.0 && !g.gameOver {
		g.spawnAccum -= 1.0
		x := 2 + g.rng.Intn(maxInt(1, g.arenaW-4))
		roll := g.rng.Intn(100)
		var kind arcadeItemKind
		switch {
		case roll < 36:
			kind = itemFormula
		case roll < 58:
			kind = itemCask
		case roll < 66:
			kind = itemBoost
		case roll < 85:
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
