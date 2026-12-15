package progress

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mattn/go-runewidth"
	"github.com/stretchr/testify/require"
)

var ansiRE = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)

func stripANSI(s string) string {
	return ansiRE.ReplaceAllString(s, "")
}

func TestLayoutColorUnicodeVsASCIIFallback(t *testing.T) {
	t0 := time.Date(2026, 12, 15, 6, 0, 0, 0, time.UTC)
	tree := newTaskTree()
	tree.apply(Event{ID: "app", Text: "Upgrading", Status: Working, Percent: 50, HasPercent: true}, t0)
	tree.apply(Event{ID: "step-1", ParentID: "app", Text: "Done", Status: Done}, t0)
	tree.apply(Event{ID: "db", Text: "Ready", Status: Done}, t0)
	tree.apply(Event{ID: "cache", Text: "Slow", Status: Warning}, t0)
	tree.apply(Event{ID: "worker", Text: "Crashed", Status: Error}, t0)

	colorLines := layoutFrame(&tree, "upgrade", layoutOpts{width: 80, height: 24, color: true, now: t0.Add(200 * time.Millisecond)})
	joinedColor := strings.Join(colorLines, "\n")
	require.Contains(t, joinedColor, "\x1b[")
	require.Contains(t, joinedColor, "\u2714")
	require.Contains(t, joinedColor, "\u26a0")
	require.Contains(t, joinedColor, "\u2718")
	require.Contains(t, joinedColor, "\u2588")
	require.Contains(t, joinedColor, "\u2514\u2500")

	plainLines := layoutFrame(&tree, "upgrade", layoutOpts{width: 80, height: 24, color: false, now: t0.Add(200 * time.Millisecond)})
	joinedPlain := strings.Join(plainLines, "\n")
	require.NotContains(t, joinedPlain, "\x1b[")
	for _, r := range joinedPlain {
		require.Less(t, r, rune(128), "no-color mode must emit pure ASCII, got %q", r)
	}
	require.Contains(t, joinedPlain, "[#####-----]  50%")
	require.Contains(t, joinedPlain, "`- ")
}

func TestLayoutWidthAndHeightClamping(t *testing.T) {
	t0 := time.Date(2026, 12, 15, 6, 0, 0, 0, time.UTC)
	tree := newTaskTree()
	for _, id := range []string{"alpha-very-long-service-name", "beta-\u65e5\u672c\u8a9e-service", "gamma", "delta", "epsilon"} {
		tree.apply(Event{ID: id, Text: "Working on something long", Details: "extra details here", Status: Working}, t0)
	}

	const maxW = 24
	lines := layoutFrame(&tree, "deploy", layoutOpts{width: maxW, height: 4, color: true, now: t0})
	require.Len(t, lines, 3)
	require.Contains(t, stripANSI(lines[2]), "... 4 more")
	for _, line := range lines {
		w := runewidth.StringWidth(stripANSI(line))
		require.LessOrEqual(t, w, maxW, "line exceeded width %d: %q (width=%d)", maxW, stripANSI(line), w)
	}

	// Degenerate height == 1 still never exceeds height.
	one := layoutFrame(&tree, "deploy", layoutOpts{width: 40, height: 1, color: false, now: t0})
	require.Len(t, one, 1)
}

func TestLayoutCollapsesCompletedChildrenOnParentDone(t *testing.T) {
	t0 := time.Date(2026, 12, 15, 6, 0, 0, 0, time.UTC)
	tree := newTaskTree()
	tree.apply(Event{ID: "chart", Text: "Upgrading", Status: Working}, t0)
	tree.apply(Event{ID: "ok-child", ParentID: "chart", Text: "Done", Status: Done}, t0)
	tree.apply(Event{ID: "warn-child", ParentID: "chart", Text: "Deprecated", Status: Warning}, t0)

	whileWorking := strings.Join(layoutFrame(&tree, "upgrade", layoutOpts{width: 80, height: 24, color: false, now: t0}), "\n")
	require.Contains(t, whileWorking, "ok-child")
	require.Contains(t, whileWorking, "warn-child")

	tree.apply(Event{ID: "chart", Text: "Upgraded", Status: Done}, t0.Add(time.Second))
	afterDone := strings.Join(layoutFrame(&tree, "upgrade", layoutOpts{width: 80, height: 24, color: false, now: t0.Add(time.Second)}), "\n")
	require.NotContains(t, afterDone, "ok-child")
	require.Contains(t, afterDone, "warn-child")
}
