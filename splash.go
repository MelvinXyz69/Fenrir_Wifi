package main

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// splashFont is a 5-row block font for the letters on the welcome screen.
// Every glyph is 5 cells wide so the block stays aligned.
var splashFont = map[rune][5]string{
	'W': {"█   █", "█   █", "█ █ █", "██ ██", " █ █ "},
	'E': {"█████", "█    ", "████ ", "█    ", "█████"},
	'L': {"█    ", "█    ", "█    ", "█    ", "█████"},
	'C': {" ████", "█    ", "█    ", "█    ", " ████"},
	'O': {" ███ ", "█   █", "█   █", "█   █", " ███ "},
	'M': {"█   █", "██ ██", "█ █ █", "█   █", "█   █"},
	'T': {"█████", "  █  ", "  █  ", "  █  ", "  █  "},
	'F': {"█████", "█    ", "████ ", "█    ", "█    "},
	'N': {"█   █", "██  █", "█ █ █", "█  ██", "█   █"},
	'R': {"████ ", "█   █", "████ ", "█  █ ", "█   █"},
	'I': {"█████", "  █  ", "  █  ", "  █  ", "█████"},
	' ': {"   ", "   ", "   ", "   ", "   "},
}

// splashOrange is a light-to-dark orange gradient, one color per font row.
var splashOrange = [5]lipgloss.Color{
	lipgloss.Color("220"),
	lipgloss.Color("214"),
	lipgloss.Color("209"),
	lipgloss.Color("202"),
	lipgloss.Color("166"),
}

// bigText turns a short label into 5 rows of block letters.
func bigText(s string) []string {
	rows := make([]string, 5)
	first := true
	for _, ch := range strings.ToUpper(s) {
		g, ok := splashFont[ch]
		if !ok {
			g = splashFont[' ']
		}
		for r := 0; r < 5; r++ {
			if !first {
				rows[r] += " "
			}
			rows[r] += g[r]
		}
		first = false
	}
	return rows
}

// centerPad puts s in the middle of w cells. It works on styled text too.
func centerPad(s string, w int) string {
	sw := lipgloss.Width(s)
	if sw >= w {
		return s
	}
	left := (w - sw) / 2
	right := w - sw - left
	return strings.Repeat(" ", left) + s + strings.Repeat(" ", right)
}

// splashView is the orange welcome page shown when the app starts.
func (m model) splashView() string {
	orange := lipgloss.Color("208")
	deep := lipgloss.NewStyle().Foreground(lipgloss.Color("166"))
	bright := lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("214"))
	peach := lipgloss.NewStyle().Foreground(lipgloss.Color("223"))

	innerW := 70
	big := m.width == 0 || m.width >= 84

	var lines []string
	lines = append(lines, "")
	if big {
		for r, row := range bigText("WELCOME") {
			style := lipgloss.NewStyle().Bold(true).Foreground(splashOrange[r])
			lines = append(lines, style.Render(centerPad(row, innerW)))
		}
		lines = append(lines, deep.Render(centerPad("·  ─────  t o  ─────  ·", innerW)))
		for r, row := range bigText("FENRIR WIFI") {
			style := lipgloss.NewStyle().Bold(true).Foreground(splashOrange[r])
			lines = append(lines, style.Render(centerPad(row, innerW)))
		}
	} else {
		// Small terminal: keep the orange card, skip the block letters.
		innerW = clamp(m.width-12, 34, 70)
		lines = append(lines, lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("220")).Render(centerPad("WELCOME", innerW)))
		lines = append(lines, deep.Render(centerPad("·  ─────  t o  ─────  ·", innerW)))
		lines = append(lines, lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("208")).Render(centerPad("FENRIR WIFI", innerW)))
	}
	lines = append(lines, "")
	lines = append(lines, bright.Render(centerPad("✦  ✦  ✦", innerW)))
	lines = append(lines, peach.Render(centerPad("Wi-Fi detector · passwords · audit · connector", innerW)))
	lines = append(lines, "")

	pill := lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("232")).
		Background(orange).
		Padding(0, 2).
		Render("▸ press any key to enter ◂")
	lines = append(lines, centerPad(pill, innerW))

	scanLine := bright.Render(centerPad("✓ nearby scan ready", innerW))
	if m.lastScan.IsZero() {
		scanLine = deep.Render(centerPad("↻ scanning nearby networks…", innerW))
	}
	lines = append(lines, "", scanLine, "", deep.Render(centerPad("FENRIR WIFI · prototype", innerW)))

	card := lipgloss.NewStyle().
		Border(lipgloss.DoubleBorder()).
		BorderForeground(orange).
		Padding(1, 3).
		Render(strings.Join(lines, "\n"))
	return card + "\n"
}
