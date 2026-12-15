package progress

import (
	"fmt"
	"strings"
	"time"

	"github.com/mattn/go-runewidth"
)

const (
	ansiReset  = "\x1b[0m"
	ansiGreen  = "\x1b[32m"
	ansiYellow = "\x1b[33m"
	ansiRed    = "\x1b[31m"
	ansiCyan   = "\x1b[36m"
	ansiDim    = "\x1b[2m"

	tickInterval = 100 * time.Millisecond
	barWidth     = 10
)

var (
	unicodeSpinner = []string{
		"\u280b", "\u2819", "\u2839", "\u2838", "\u283c",
		"\u2834", "\u2826", "\u2827", "\u2807", "\u280f",
	}
	asciiSpinner = []string{"-", "\\", "|", "/"}
)

type layoutOpts struct {
	width  int
	height int
	color  bool
	now    time.Time
}

type seg struct {
	text  string
	color string
}

type row struct {
	prefix  string
	glyph   seg
	id      string
	bar     string
	status  seg
	details string
	timer   string
}

func layoutFrame(t *taskTree, operation string, o layoutOpts) []string {
	if o.width <= 0 {
		o.width = 80
	}

	done, total := t.counts()
	header := fmt.Sprintf("[+] %s %d/%d", operation, done, total)
	lines := []string{renderSegs([]seg{{text: header}}, o.width, o.color)}

	rows := buildRows(t, o)
	var more int
	if o.height > 0 {
		maxRows := max(o.height-2, 1)
		if len(rows) > maxRows {
			more = len(rows) - (maxRows - 1)
			rows = rows[:maxRows-1]
		}
	}

	cols := computeColumns(rows, o.width)
	for i := range rows {
		lines = append(lines, renderSegs(rowSegs(&rows[i], cols, o.width), o.width, o.color))
	}
	if more > 0 {
		lines = append(lines, renderSegs([]seg{{text: fmt.Sprintf(" ... %d more", more), color: ansiDim}}, o.width, o.color))
	}
	if o.height > 0 && len(lines) > o.height {
		lines = lines[:o.height]
	}

	return lines
}

func buildRows(t *taskTree, o layoutOpts) []row {
	var rows []row
	for _, root := range t.roots {
		rows = append(rows, makeRow(root, "", o))
		children := visibleChildren(t, root)
		for i, ch := range children {
			prefix := childPrefix(i == len(children)-1, o.color)
			rows = append(rows, makeRow(ch, prefix, o))
		}
	}

	return rows
}

// visibleChildren shows all children while a parent is Working, and collapses
// completed children once the parent finishes (keeping warnings and errors).
func visibleChildren(t *taskTree, parent *node) []*node {
	all := t.children[parent.id]
	if len(all) == 0 {
		return nil
	}
	if parent.status == Working {
		return all
	}
	var out []*node
	for _, ch := range all {
		if ch.status == Error || ch.status == Warning {
			out = append(out, ch)
		}
	}

	return out
}

func childPrefix(last bool, unicode bool) string {
	if unicode {
		if last {
			return "  \u2514\u2500 "
		}
		return "  \u251c\u2500 "
	}
	if last {
		return "  `- "
	}
	return "  +- "
}

func makeRow(n *node, prefix string, o layoutOpts) row {
	end := o.now
	if n.completed() && !n.endedAt.IsZero() {
		end = n.endedAt
	}
	elapsed := max(end.Sub(n.startedAt), 0)

	var bar string
	if n.hasPercent && n.status == Working {
		bar = renderBar(n.percent, o.color)
	}

	return row{
		prefix:  prefix,
		glyph:   statusGlyph(n, o),
		id:      n.id,
		bar:     bar,
		status:  seg{text: n.text, color: statusColor(n.status)},
		details: n.details,
		timer:   fmt.Sprintf("%.1fs", elapsed.Seconds()),
	}
}

func statusGlyph(n *node, o layoutOpts) seg {
	switch n.status {
	case Working:
		frames := asciiSpinner
		if o.color {
			frames = unicodeSpinner
		}
		idx := int(max(o.now.Sub(n.startedAt), 0)/tickInterval) % len(frames)
		return seg{text: frames[idx], color: ansiCyan}
	case Done:
		if o.color {
			return seg{text: "\u2714", color: ansiGreen}
		}
		return seg{text: "+"}
	case Warning:
		if o.color {
			return seg{text: "\u26a0", color: ansiYellow}
		}
		return seg{text: "!"}
	case Error:
		if o.color {
			return seg{text: "\u2718", color: ansiRed}
		}
		return seg{text: "x"}
	default:
		return seg{text: "?"}
	}
}

func statusColor(s Status) string {
	switch s {
	case Done:
		return ansiGreen
	case Warning:
		return ansiYellow
	case Error:
		return ansiRed
	case Working:
		return ""
	default:
		return ""
	}
}

func renderBar(pct int, unicode bool) string {
	filled := (pct * barWidth) / 100
	if filled > barWidth {
		filled = barWidth
	}
	empty := barWidth - filled
	fillChar := "#"
	emptyChar := "-"
	if unicode {
		fillChar = "\u2588"
		emptyChar = "\u2591"
	}

	return fmt.Sprintf("[%s%s] %3d%%", strings.Repeat(fillChar, filled), strings.Repeat(emptyChar, empty), pct)
}

type columns struct {
	left  int
	timer int
}

const (
	minIDCells            = 10
	maxStatusReserveCells = 20
)

func rowLeftWidth(r *row) int {
	w := runewidth.StringWidth(r.prefix)
	if r.prefix == "" {
		w = 1 // leading space
	}
	w += runewidth.StringWidth(r.glyph.text) + 1 + runewidth.StringWidth(r.id)
	if r.bar != "" {
		w += 1 + runewidth.StringWidth(r.bar)
	}

	return w
}

func computeColumns(rows []row, width int) columns {
	var c columns
	maxStatus := 0
	for i := range rows {
		r := &rows[i]
		c.timer = max(c.timer, runewidth.StringWidth(r.timer))
		c.left = max(c.left, rowLeftWidth(r))
		maxStatus = max(maxStatus, runewidth.StringWidth(r.status.text))
	}
	reserve := min(maxStatus, maxStatusReserveCells) + 2
	c.left = min(c.left, max(width-reserve-c.timer, minIDCells))

	return c
}

func rowSegs(r *row, c columns, width int) []seg {
	var segs []seg
	used := 0
	add := func(text string, color string) {
		if text == "" {
			return
		}
		segs = append(segs, seg{text: text, color: color})
		used += runewidth.StringWidth(text)
	}

	if r.prefix != "" {
		add(r.prefix, ansiDim)
	} else {
		add(" ", "")
	}
	add(r.glyph.text, r.glyph.color)
	add(" ", "")

	barCost := 0
	if r.bar != "" {
		barCost = 1 + runewidth.StringWidth(r.bar)
	}
	idBudget := c.left - used - barCost
	idText := r.id
	if idBudget > 0 && runewidth.StringWidth(idText) > idBudget {
		idText = truncateCells(idText, idBudget)
	}
	add(idText, "")
	if r.bar != "" {
		add(" "+r.bar, "")
	}

	pad := c.left - used
	if pad > 0 {
		add(strings.Repeat(" ", pad), "")
	}

	statusBudget := width - used - c.timer - 2
	if r.status.text != "" && statusBudget > 0 {
		add(" ", "")
		add(truncateCells(r.status.text, statusBudget), r.status.color)
	}
	detailsBudget := width - used - c.timer - 2
	if r.details != "" && detailsBudget >= 5 {
		add(" ", "")
		add(truncateCells(r.details, detailsBudget-1), ansiDim)
	}

	fill := width - used - c.timer
	if fill > 0 {
		add(strings.Repeat(" ", fill), "")
	}
	timerPad := max(c.timer-runewidth.StringWidth(r.timer), 0)
	if timerPad > 0 {
		add(strings.Repeat(" ", timerPad), "")
	}
	add(r.timer, ansiDim)

	return segs
}

func truncateCells(s string, cells int) string {
	if cells <= 0 {
		return ""
	}
	if runewidth.StringWidth(s) <= cells {
		return s
	}
	if cells <= 3 {
		return runewidth.Truncate(s, cells, "")
	}

	return runewidth.Truncate(s, cells, "...")
}

// renderSegs truncates plain text to maxWidth display cells before applying ANSI colors.
func renderSegs(segs []seg, maxWidth int, color bool) string {
	var b strings.Builder
	remaining := maxWidth
	for _, s := range segs {
		if remaining <= 0 {
			break
		}
		text := s.text
		w := runewidth.StringWidth(text)
		if w > remaining {
			text = runewidth.Truncate(text, remaining, "")
			w = runewidth.StringWidth(text)
		}
		if text == "" {
			continue
		}
		if color && s.color != "" {
			b.WriteString(s.color)
			b.WriteString(text)
			b.WriteString(ansiReset)
		} else {
			b.WriteString(text)
		}
		remaining -= w
	}

	return b.String()
}
