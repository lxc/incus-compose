package progress

import (
	"fmt"
	"io"
	"slices"
	"strings"
)

const (
	ansiHideCursor = "\x1b[?25l"
	ansiShowCursor = "\x1b[?25h"
	ansiEraseLine  = "\x1b[2K"
	ansiColZero    = "\x1b[1G"
)

func ansiUp(n int) string {
	if n <= 0 {
		return ""
	}

	return fmt.Sprintf("\x1b[%dA", n)
}

// screen diffs and repaints the active progress block in a single Write per frame.
type screen struct {
	out       io.Writer
	prev      []string
	prevWidth int
}

func (s *screen) reset() {
	s.prev = nil
	s.prevWidth = 0
}

// clear erases the currently painted block and leaves the cursor at its first row.
func (s *screen) clear() {
	n := len(s.prev)
	if n == 0 {
		return
	}

	var b strings.Builder
	b.WriteString(ansiHideCursor)
	b.WriteString(ansiUp(n))
	b.WriteString(ansiColZero)
	for range n {
		b.WriteString(ansiEraseLine)
		b.WriteString("\n")
	}
	b.WriteString(ansiUp(n))
	b.WriteString(ansiColZero)
	b.WriteString(ansiShowCursor)
	_, _ = io.WriteString(s.out, b.String())
	s.reset()
}

func (s *screen) paint(rows []string, width int) {
	if width < s.prevWidth {
		s.reset()
	}
	redrawAll := width != s.prevWidth
	if !redrawAll && slices.Equal(rows, s.prev) {
		return
	}

	var b strings.Builder
	b.WriteString(ansiHideCursor)
	prevLen := len(s.prev)
	if prevLen > 0 {
		b.WriteString(ansiUp(prevLen))
	}
	b.WriteString(ansiColZero)
	for i, row := range rows {
		if !redrawAll && i < prevLen && s.prev[i] == row {
			b.WriteString("\n")
			continue
		}
		b.WriteString(ansiEraseLine)
		b.WriteString(row)
		b.WriteString("\n")
	}
	extra := prevLen - len(rows)
	if extra > 0 {
		for range extra {
			b.WriteString(ansiEraseLine)
			b.WriteString("\n")
		}
		b.WriteString(ansiUp(extra))
	}
	b.WriteString(ansiShowCursor)
	_, _ = io.WriteString(s.out, b.String())

	s.prev = rows
	s.prevWidth = width
}
