package enricher

import (
	"slices"
	"strings"
	"time"

	"github.com/lxc/incus-compose/ievent/iutil"
)

// The two ways a run can disagree with the state.
const (
	// correctionMissing is a name the run found and the state did not hold.
	correctionMissing = "missing"

	// correctionLeftover is a name the state held and Incus no longer lists.
	correctionLeftover = "leftover"
)

// suspectDelay is how long the event for a difference may still be on its way:
// a run can see an instance before the event that announces it arrives.
const suspectDelay = time.Minute

// suspect is one difference a run found, waiting for an event to explain it.
type suspect struct {
	kind    string
	project string
	name    string
	action  string

	at time.Time
}

// suspects is every difference not explained yet, oldest first. Owned by the
// goroutine Run owns.
type suspects struct {
	due []suspect

	// timer fires when the head of due falls due.
	timer *time.Timer
}

func newSuspects() *suspects {
	timer := time.NewTimer(suspectDelay)
	timer.Stop()

	return &suspects{timer: timer}
}

func (s *suspects) add(kind, project, name, action string) {
	s.due = append(s.due, suspect{
		kind: kind, project: project, name: name, action: action,
		at: time.Now().Add(suspectDelay),
	})

	if len(s.due) == 1 {
		s.timer.Reset(suspectDelay)
	}
}

// explain drops what a live event accounts for.
func (s *suspects) explain(ev *iutil.Event) {
	if len(s.due) == 0 {
		return
	}

	var kind string
	switch {
	case strings.HasPrefix(ev.Action(), instancePrefix):
		kind = kindInstance
	case strings.HasPrefix(ev.Action(), networkPrefix):
		kind = kindNetwork
	case strings.HasPrefix(ev.Action(), projectPrefix):
		kind = kindProject
	default:
		return
	}

	s.due = slices.DeleteFunc(s.due, func(d suspect) bool {
		if d.kind != kind || (d.name != ev.Name() && d.name != ev.OldName()) {
			return false
		}

		return kind == kindProject || d.project == ev.ProjectName()
	})
}

// take is everything nothing explained by now, and re-arms for the next.
func (s *suspects) take(now time.Time) []suspect {
	n := 0
	for n < len(s.due) && !s.due[n].at.After(now) {
		n++
	}

	out := slices.Clone(s.due[:n])
	s.due = slices.Delete(s.due, 0, n)

	if len(s.due) > 0 {
		s.timer.Reset(s.due[0].at.Sub(now))
	}

	return out
}

// suspect notes a difference the run found, where it can mean a missed event.
func (p *Plugin) suspect(kind, project, name, action string) {
	if !p.sweepTrusted {
		return
	}

	// The project was not served when the last run went round, so nothing read
	// what is in it and no event was missed.
	if kind != kindProject && project != iutil.DefaultProject && !slices.Contains(p.sweptBefore, project) {
		return
	}

	key := resourceKey(kind, project, name)
	if kind == kindProject {
		key = resourceKey(kindProject, name, "")
	}

	// An event did arrive, and its read is out or is being tried again.
	if p.reads.calls[key] != nil || p.retries.tries[key] > 0 {
		return
	}

	p.suspects.add(kind, project, name, action)
}

// countCorrections counts the differences no event explained and that still
// hold. An instance this binary does not serve is never in the state, and one
// that is not running may just have been created, which nobody asks for.
func (p *Plugin) countCorrections(now time.Time) {
	for _, s := range p.suspects.take(now) {
		var held bool
		switch s.kind {
		case kindInstance:
			inst := p.state.instance(s.project, s.name)
			held = inst != nil

			if s.action == correctionMissing && held && !inst.Running() {
				continue
			}
		case kindNetwork:
			held = p.state.holdsNetwork(s.project, s.name)
		case kindProject:
			held = p.state.projectConfig(s.name) != nil
		}

		if held != (s.action == correctionMissing) {
			continue
		}

		if p.opts.Metrics {
			sweepCorrectionsTotal.WithLabelValues(s.kind, s.action).Inc()
		}

		p.logger.Warn("a sweep corrected what no event had announced",
			"plugin", name, "kind", s.kind, "action", s.action, "project", s.project, "name", s.name)
	}
}
