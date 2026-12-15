package progress

import "time"

type node struct {
	id         string
	anchor     string
	parents    map[string]struct{}
	text       string
	details    string
	status     Status
	current    int64
	total      int64
	percent    int
	hasPercent bool
	startedAt  time.Time
	endedAt    time.Time
}

func (n *node) completed() bool {
	switch n.status {
	case Done, Warning, Error:
		return true
	case Working:
		return false
	default:
		return false
	}
}

// taskTree stores tasks in arrival order and resolves parent/child links.
type taskTree struct {
	nodes    map[string]*node
	roots    []*node
	children map[string][]*node
	done     int
}

func newTaskTree() taskTree {
	return taskTree{
		nodes:    make(map[string]*node),
		children: make(map[string][]*node),
	}
}

func (t *taskTree) apply(e Event, now time.Time) {
	n, ok := t.nodes[e.ID]
	if !ok {
		n = &node{
			id:        e.ID,
			anchor:    e.ParentID,
			parents:   make(map[string]struct{}),
			startedAt: now,
		}
		t.nodes[e.ID] = n
		if e.ParentID == "" {
			t.roots = append(t.roots, n)
		}
	}

	if e.ParentID != "" {
		_, linked := n.parents[e.ParentID]
		if !linked {
			n.parents[e.ParentID] = struct{}{}
			t.children[e.ParentID] = append(t.children[e.ParentID], n)
			if len(n.parents) == 1 {
				t.removeRoot(n)
			}
		}
		// Shared children accept updates only from the first declared parent.
		if n.anchor != e.ParentID {
			return
		}
	}

	wasCompleted := n.completed()
	n.status = e.Status
	n.text = e.Text
	n.details = e.Details

	n.total = max(n.total, e.Total)
	n.current = max(n.current, e.Current)
	if n.total > 0 {
		pct := int(min(n.current*100/n.total, 100))
		n.percent = max(n.percent, max(0, pct))
		n.hasPercent = true
	} else if e.HasPercent {
		pct := max(0, min(100, e.Percent))
		n.percent = max(n.percent, pct)
		n.hasPercent = true
	}

	switch {
	case n.completed() && !wasCompleted:
		n.endedAt = now
		t.done++
	case !n.completed() && wasCompleted:
		t.done--
	}
}

func (t *taskTree) markAllDone(now time.Time) {
	for _, n := range t.nodes {
		if n.status == Working {
			n.status = Done
			n.endedAt = now
			t.done++
		}
	}
}

func (t *taskTree) removeRoot(n *node) {
	for i, root := range t.roots {
		if root == n {
			t.roots = append(t.roots[:i], t.roots[i+1:]...)
			return
		}
	}
}

func (t *taskTree) counts() (done, total int) {
	return t.done, len(t.nodes)
}
