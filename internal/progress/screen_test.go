package progress

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestScreenDiffShrinkAndClear(t *testing.T) {
	var buf bytes.Buffer
	scr := screen{out: &buf}

	// Initial paint wraps Hide/Show cursor.
	scr.paint([]string{"row 1", "row 2", "row 3"}, 80)
	first := buf.String()
	require.True(t, strings.HasPrefix(first, ansiHideCursor))
	require.True(t, strings.HasSuffix(first, ansiShowCursor))
	require.NotContains(t, first, "\x1b[3A")

	// Identical frame writes nothing at all.
	buf.Reset()
	scr.paint([]string{"row 1", "row 2", "row 3"}, 80)
	require.Empty(t, buf.String())

	// Only changed row is erased/rewritten; unchanged rows skip erase.
	buf.Reset()
	scr.paint([]string{"row 1", "row 2 changed", "row 3"}, 80)
	diff := buf.String()
	require.Contains(t, diff, ansiUp(3))
	require.Equal(t, 1, strings.Count(diff, ansiEraseLine))
	require.Contains(t, diff, "row 2 changed")

	// Fewer rows blanks the leftover row and moves cursor back up.
	buf.Reset()
	scr.paint([]string{"row 1"}, 80)
	shorter := buf.String()
	require.Contains(t, shorter, ansiUp(2))

	// Terminal width shrink resets instead of cursor-up over reflowed rows.
	buf.Reset()
	scr.paint([]string{"row 1"}, 40)
	shrunk := buf.String()
	require.NotContains(t, shrunk, "\x1b[1A")

	// Clear erases the active block and resets prev.
	buf.Reset()
	scr.clear()
	require.Contains(t, buf.String(), ansiEraseLine)
	require.Nil(t, scr.prev)
}
