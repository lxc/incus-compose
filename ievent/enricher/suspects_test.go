package enricher

import (
	"testing"
	"time"

	incusapi "github.com/lxc/incus/v7/shared/api"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/lxc/incus-compose/ievent/iutil"
	"github.com/lxc/incus-compose/internal/testlib"
)

// TestSweepCorrections pins what counts as a missed event. Not parallel, the
// counter is the process's own.
func TestSweepCorrections(t *testing.T) {
	const project = "p"

	hold := func(p *Plugin, name string) {
		inst := testlib.NewInstance(project, 0, 0)
		inst.Name = name
		held, _ := p.state.setInstance(&inst, testlib.NewInstanceState(0, 0))
		require.NotNil(t, held)
	}
	list := func(p *Plugin, names ...string) {
		p.acceptSweep(t.Context(), sweepMsg{action: sweepActionInstances, project: project, names: names})
	}
	live := func(p *Plugin, action, name string) {
		p.accept(t.Context(), iutil.NewEvent(time.Now(), action, project, name, "").WithChainState(iutil.ChainWarm))
	}

	for _, tt := range []struct {
		name     string
		run      func(p *Plugin)
		kind     string
		missing  float64
		leftover float64
	}{
		{name: "missing", kind: kindInstance, missing: 1, run: func(p *Plugin) {
			list(p, "kept", "new")
			hold(p, "new")
		}},
		{name: "created but not started", kind: kindInstance, run: func(p *Plugin) {
			list(p, "kept", "new")
			inst := testlib.NewInstance(project, 0, 0)
			inst.Name = "new"
			inst.StatusCode = incusapi.Stopped
			inst.Status = incusapi.Stopped.String()
			held, _ := p.state.setInstance(&inst, nil)
			require.NotNil(t, held)
		}},
		{name: "leftover", kind: kindInstance, leftover: 1, run: func(p *Plugin) { list(p) }},
		{name: "nothing changed", kind: kindInstance, run: func(p *Plugin) { list(p, "kept") }},
		{name: "not served", kind: kindInstance, run: func(p *Plugin) { list(p, "kept", "other") }},
		{name: "event before the run", kind: kindInstance, run: func(p *Plugin) {
			p.args.Wanted = wanted
			live(p, incusapi.EventLifecycleInstanceStarted, "new")
			list(p, "kept", "new")
			hold(p, "new")
		}},
		{name: "event after the run", kind: kindInstance, run: func(p *Plugin) {
			list(p, "kept", "new")
			live(p, incusapi.EventLifecycleInstanceStarted, "new")
			hold(p, "new")
		}},
		{name: "delete after the run", kind: kindInstance, run: func(p *Plugin) {
			list(p)
			live(p, incusapi.EventLifecycleInstanceDeleted, "kept")
		}},
		{name: "first run", kind: kindInstance, run: func(p *Plugin) {
			p.sweepTrusted = false
			list(p)
		}},
		{name: "after a failed run", kind: kindInstance, run: func(p *Plugin) {
			p.acceptSweep(t.Context(), sweepMsg{action: sweepActionFailed})
			list(p)
		}},
		{name: "project served only now", kind: kindInstance, run: func(p *Plugin) {
			p.sweptBefore = nil
			list(p, "kept", "new")
			hold(p, "new")
		}},
		{name: "network missing", kind: kindNetwork, missing: 1, run: func(p *Plugin) {
			n := testlib.NewNetwork(project, 1)
			n.Managed = true
			p.acceptSweep(t.Context(), sweepMsg{action: sweepActionNetwork, network: &n})
		}},
		{name: "network unmanaged", kind: kindNetwork, run: func(p *Plugin) {
			n := testlib.NewNetwork(project, 1)
			n.Managed = false
			p.acceptSweep(t.Context(), sweepMsg{action: sweepActionNetwork, network: &n})
		}},
		{name: "network leftover", kind: kindNetwork, leftover: 1, run: func(p *Plugin) {
			p.acceptSweep(t.Context(), sweepMsg{action: sweepActionNetworks, project: project})
		}},
		{name: "project leftover", kind: kindProject, leftover: 1, run: func(p *Plugin) {
			p.acceptSweep(t.Context(), sweepMsg{action: sweepActionProjects})
		}},
		{name: "project no longer served", kind: kindProject, run: func(p *Plugin) {
			p.acceptSweep(t.Context(), sweepMsg{action: sweepActionProjects, listed: []string{project}})
		}},
		{name: "project new", kind: kindProject, run: func(p *Plugin) {
			p.acceptSweep(t.Context(), sweepMsg{
				action: sweepActionProjects, names: []string{project, "q"}, listed: []string{project, "q"},
			})
			p.state.setProject("q", map[string]string{})
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			sweepCorrectionsTotal.Reset()

			p := bare(t)
			p.opts.Metrics = true
			p.sweepTrusted = true
			p.swept, p.sweptBefore = []string{project}, []string{project}
			p.state.setProject(project, map[string]string{})
			n := testlib.NewNetwork(project, 0)
			n.Managed = true
			p.state.setNetwork(n)
			hold(p, "kept")

			tt.run(p)

			// Nothing counts while its event may still be on its way.
			p.countCorrections(time.Now())
			require.Zero(t, testutil.CollectAndCount(sweepCorrectionsTotal))

			p.countCorrections(time.Now().Add(2 * suspectDelay))
			assert.InDelta(t, tt.missing, testutil.ToFloat64(sweepCorrectionsTotal.WithLabelValues(tt.kind, correctionMissing)), 0)
			assert.InDelta(t, tt.leftover, testutil.ToFloat64(sweepCorrectionsTotal.WithLabelValues(tt.kind, correctionLeftover)), 0)
		})
	}
}

// TestSweepIsTrustedAfterAWholeRun: only a run that read everything, with the
// stream up since, makes the next one's differences mean something.
func TestSweepIsTrustedAfterAWholeRun(t *testing.T) {
	t.Parallel()

	h := seeded(t, 1, 1)
	h.stop()
	assert.True(t, h.p.sweepTrusted)

	p := bare(t)
	p.args.CommandOut = make(chan iutil.Command, 2)
	p.acceptSweep(t.Context(), sweepMsg{action: sweepActionProjects})
	p.acceptSweep(t.Context(), sweepMsg{action: sweepActionFailed})
	p.acceptSweep(t.Context(), sweepMsg{action: sweepActionDone})
	assert.False(t, p.sweepTrusted, "a run that could not read everything")

	p.acceptSweep(t.Context(), sweepMsg{action: sweepActionProjects})
	p.acceptSweep(t.Context(), sweepMsg{action: sweepActionDone})
	assert.True(t, p.sweepTrusted)
}
