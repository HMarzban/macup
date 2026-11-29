package ui

import (
	"fmt"
	"math"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// arcadeModalDims computes responsive card and playfield dimensions that fill
// available terminal height and width cleanly without clipping.
func arcadeModalDims(shellW, bodyH int) (modalW, arenaW, arenaH int) {
	switch {
	case shellW >= 106:
		modalW = minInt(98, shellW-8)
	case shellW >= 64:
		modalW = shellW - 4
	default:
		modalW = shellW
	}
	if modalW < 40 {
		modalW = shellW
	}
	arenaW = maxInt(36, modalW-6)
	if arenaW > 92 {
		arenaW = 92
		modalW = arenaW + 6
	}
	if bodyH <= 0 {
		arenaH = 22
	} else if bodyH >= 22 {
		arenaH = minInt(34, maxInt(14, bodyH-9))
	} else {
		arenaH = maxInt(8, bodyH-8)
	}
	return modalW, arenaW, arenaH
}

// RenderFooter builds the context-aware bottom shell footer consistently across
// Report, Settings, and Autopilot views.
func (g ArcadeGame) RenderFooter(theme Theme, backLabel string, w int) string {
	kh := func(k, l string) string { return theme.RenderKeyHint(k, l, false) }
	kha := func(k, l string) string { return theme.RenderKeyHint(k, l, true) }
	right := kh("Esc", backLabel)
	avail := maxInt(16, w-lipgloss.Width(right)-3)
	if g.gameOver {
		left := FitKeyHints([]string{kha("r", "play again")}, avail)
		return RenderShellFooter(theme, left, right, w)
	}
	pauseLbl := "pause"
	if g.paused {
		pauseLbl = "resume"
	}
	autoHint := kh("f", "auto-fire")
	if g.autoFire {
		autoHint = kha("f", "auto-fire on")
	}
	hints := []string{
		kh("←/→ a/d", "glide"),
		kh("↓", "brake"),
		kha("Space/↑", "fire"),
		autoHint,
		kh("p", pauseLbl),
		kh("r", "restart"),
	}
	left := FitKeyHints(hints, avail)
	return RenderShellFooter(theme, left, right, w)
}

// Render draws the NEON DAG mini-game card sized cleanly to w x bodyH.
func (g ArcadeGame) Render(w, bodyH int, theme Theme) string {
	ascii := theme.IsASCII()
	ic := theme.Icons

	modalW, _, _ := arcadeModalDims(w, bodyH)
	if g.arenaW+6 < modalW {
		modalW = maxInt(54, g.arenaW+6)
	}
	if modalW > w {
		modalW = w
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
	ah := g.arenaH
	if maxH := bodyH - CardChromeRows(theme) - 4; maxH >= 8 && ah > maxH {
		ah = maxH
	}
	if ah < 8 {
		ah = 8
	}

	grid := make([][]string, ah)
	for r := 0; r < ah; r++ {
		grid[r] = make([]string, aw)
		for c := 0; c < aw; c++ {
			grid[r][c] = " "
		}
	}

	// Multi-layer drifting dusk starfield
	starCh := "·"
	if ascii {
		starCh = "."
	}
	for r := 1; r < ah-3; r += 3 {
		col := (r*19 + g.tick/10) % aw
		grid[r][col] = theme.Hairline.Render(starCh)
		if aw >= 68 {
			col2 := (r*37 + aw/2 + g.tick/14) % aw
			grid[r][col2] = theme.Hairline.Render(starCh)
		}
	}

	// Animated warm-neon cyberpunk skyline silhouette along bottom row (ah-1)
	skyGlyphs := []rune("▁▂▄▃▆▂▅▃▁▄▂▇▃▅▁▂▃▆▂▄▁▅▃▂")
	if ascii {
		skyGlyphs = []rune("._^=-_#=_^.-=#_^-_.=^#_.")
	}
	skyRow := ah - 1
	shift := (g.tick / 7) % len(skyGlyphs)
	for c := 0; c < aw; c++ {
		ch := string(skyGlyphs[(c+shift)%len(skyGlyphs)])
		grid[skyRow][c] = theme.Hairline.Render(ch)
	}

	// Subtle pointer target marker along skyline when gliding toward a mouse click/drag
	if g.mouseTarget >= 0 {
		tx := minInt(maxInt(2, int(math.Round(g.mouseTarget))), aw-3)
		mark := "┴"
		if ascii {
			mark = "^"
		}
		grid[skyRow][tx] = theme.Cyan.Render(mark)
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

	// Ship on ah-2 + dynamic banking thruster pulse on skyline row
	sx := minInt(maxInt(2, g.shipX), aw-3)
	shipRow := ah - 2
	shipGlyph := ic.Brand
	if shipGlyph == "" || len([]rune(shipGlyph)) > 1 {
		shipGlyph = "*"
	}
	wingL, wingR := "╰", "╯"
	if ascii {
		wingL, wingR = "<", ">"
	}
	shipSty := theme.Title
	wingSty := theme.Magenta
	if g.overdrive > 0 {
		shipSty = theme.YellowB
	}
	if g.invulnTicks > 0 && (g.invulnTicks/3)%2 == 0 {
		shipSty = theme.Dim
		wingSty = theme.Dim
	}
	grid[shipRow][sx-2] = wingSty.Render(wingL)
	grid[shipRow][sx-1] = shipSty.Render("─")
	grid[shipRow][sx] = shipSty.Render(shipGlyph)
	grid[shipRow][sx+1] = shipSty.Render("─")
	grid[shipRow][sx+2] = wingSty.Render(wingR)
	if ascii {
		grid[shipRow][sx-1] = "="
		grid[shipRow][sx+1] = "="
	}
	thrustCh := "╽"
	if g.shipVel < -0.35 {
		thrustCh = "╲"
	} else if g.shipVel > 0.35 {
		thrustCh = "╱"
	} else if (g.tick/3)%2 == 0 {
		thrustCh = "∙"
	}
	if ascii {
		thrustCh = ":"
		if (g.tick/3)%2 == 0 {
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
	hudLeft := fmt.Sprintf("%s %s   %s %s   %s %s",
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
		barW := 20
		if iw < 60 {
			barW = 14
		}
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

	for r := 0; r < ah; r++ {
		rowStr := strings.Join(grid[r], "")
		if g.paused && r == ah/2 {
			msg := theme.RenderPill(SanitizeText("PAUSED — press [p] to resume", ascii), theme.PillInfo)
			rowStr = strings.Repeat(" ", maxInt(0, (aw-lipgloss.Width(msg))/2)) + msg
		} else if g.gameOver && r == ah/2-1 {
			msg := theme.RenderPill(SanitizeText("DAG OVERLOADED — GAME OVER", ascii), theme.PillFail)
			rowStr = strings.Repeat(" ", maxInt(0, (aw-lipgloss.Width(msg))/2)) + msg
		} else if g.gameOver && r == ah/2+1 {
			msg := theme.Bold.Render(SanitizeText(fmt.Sprintf("Score %d  ·  Best %d  ·  [r] replay  [Esc] return", g.score, g.highScore), ascii))
			rowStr = strings.Repeat(" ", maxInt(0, (aw-lipgloss.Width(msg))/2)) + msg
		}
		lines = append(lines, rowStr)
	}

	lines = append(lines, RenderHairline(theme, iw))

	// Spacious, breathable bottom legend bar (space between glyph & value, generous separators)
	sep := theme.Hairline.Render("   ·   ")
	if iw < 64 {
		sep = theme.Hairline.Render("  ·  ")
	}
	if ascii {
		sep = theme.Hairline.Render("  |  ")
	}
	boostCh := "\uF0E7"
	if theme.IconMode == IconUnicode {
		boostCh = "↯"
	} else if ascii {
		boostCh = "*"
	}
	failCh, warnCh := ic.StatusFail, ic.StatusWarn
	mulSym := "×"
	if ascii {
		failCh, warnCh, mulSym = "X", "!", "x"
	}
	legend := strings.Join([]string{
		theme.GreenBold.Render(fallbackStr(ic.KPIUpdates, "^")) + " " + theme.Dim.Render("+10"),
		theme.Cyan.Render(fallbackStr(ic.Package, "#")) + " " + theme.Dim.Render("+25"),
		theme.YellowB.Render(boostCh) + " " + theme.Dim.Render("2"+mulSym),
		theme.RedBold.Render(failCh) + theme.Hairline.Render(" / ") + theme.Yellow.Render(warnCh) + " " + theme.Dim.Render("blast"),
	}, sep)
	var rightHint string
	if g.autoFire {
		rightHint = theme.RenderPill(SanitizeText("AUTO-FIRE ON", ascii), theme.PillOK)
	} else if iw >= 76 {
		rightHint = theme.Dim.Render(SanitizeText("[f] auto-fire  ·  click/drag glide", ascii))
	} else {
		rightHint = theme.Dim.Render(SanitizeText("[f] auto-fire", ascii))
	}
	lines = append(lines, FitLineLeftRight(legend, rightHint, iw))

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
