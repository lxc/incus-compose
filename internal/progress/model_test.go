package progress

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTaskTreeOrderAndHierarchy(t *testing.T) {
	t0 := time.Date(2026, 12, 15, 6, 0, 0, 0, time.UTC)
	tree := newTaskTree()

	tree.apply(Event{ID: "parent-a", Text: "Pulling", Status: Working}, t0)
	tree.apply(Event{ID: "parent-b", Text: "Pulling", Status: Working}, t0.Add(time.Second))
	tree.apply(Event{ID: "shared-layer", ParentID: "parent-a", Text: "Downloading", Current: 50, Total: 100}, t0.Add(2*time.Second))
	// Second parent links the same child; its updates must not overwrite anchor's state.
	tree.apply(Event{ID: "shared-layer", ParentID: "parent-b", Text: "Waiting", Current: 10, Total: 100}, t0.Add(3*time.Second))

	require.Len(t, tree.roots, 2)
	require.Equal(t, "parent-a", tree.roots[0].id)
	require.Equal(t, "parent-b", tree.roots[1].id)
	require.Len(t, tree.children["parent-a"], 1)
	require.Len(t, tree.children["parent-b"], 1)

	layer := tree.nodes["shared-layer"]
	require.Equal(t, "Downloading", layer.text)
	require.Equal(t, int64(50), layer.current)
	require.Equal(t, 50, layer.percent)
	require.True(t, layer.hasPercent)

	// Monotonic progress never moves backwards.
	tree.apply(Event{ID: "shared-layer", ParentID: "parent-a", Text: "Downloading", Current: 20, Total: 100}, t0.Add(4*time.Second))
	require.Equal(t, int64(50), layer.current)
	require.Equal(t, 50, layer.percent)

	// Zero-value Event stays indeterminate (spinner, not 0% bar).
	require.False(t, tree.nodes["parent-a"].hasPercent)

	// Explicit HasPercent without Total works, including 0%.
	tree.apply(Event{ID: "parent-b", Text: "Syncing", Percent: 0, HasPercent: true}, t0.Add(5*time.Second))
	require.True(t, tree.nodes["parent-b"].hasPercent)
	require.Equal(t, 0, tree.nodes["parent-b"].percent)

	done, total := tree.counts()
	require.Equal(t, 0, done)
	require.Equal(t, 3, total)

	tree.markAllDone(t0.Add(6 * time.Second))
	done, total = tree.counts()
	require.Equal(t, 3, done)
	require.Equal(t, 3, total)
}

func TestTaskTreeReparentsExistingRoot(t *testing.T) {
	t0 := time.Date(2026, 12, 15, 6, 0, 0, 0, time.UTC)
	tree := newTaskTree()

	tree.apply(Event{ID: "step-1", Text: "Starting"}, t0)
	require.Len(t, tree.roots, 1)

	tree.apply(Event{ID: "chart", Text: "Upgrading"}, t0)
	tree.apply(Event{ID: "step-1", ParentID: "chart", Text: "Running"}, t0)
	require.Len(t, tree.roots, 1)
	require.Equal(t, "chart", tree.roots[0].id)
	require.Len(t, tree.children["chart"], 1)
}
