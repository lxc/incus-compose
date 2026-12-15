package progress

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAutoFallsBackToPlainOnBuffer(t *testing.T) {
	var buf bytes.Buffer
	p := Auto(&buf)
	_, ok := p.(*plainProcessor)
	require.True(t, ok)
}

func TestPlainDeduplicatesAndPrints(t *testing.T) {
	var buf bytes.Buffer
	p := Plain(&buf)
	p.Start(context.Background(), "pull")

	// Noisy mid-operation percentage updates with identical status/text emit once.
	p.On(Event{ID: "nginx", Text: "Pulling", Status: Working, Percent: 10, HasPercent: true})
	p.On(Event{ID: "nginx", Text: "Pulling", Status: Working, Percent: 50, HasPercent: true})
	p.On(Event{ID: "nginx", Text: "Pulling", Status: Working, Percent: 90, HasPercent: true})
	p.On(Event{ID: "nginx", Text: "Pulled", Status: Done})
	p.Print(LevelWarn, "warning: tag deprecated")

	_, err := p.Writer().Write([]byte("partial "))
	require.NoError(t, err)
	_, err = p.Writer().Write([]byte("line\n"))
	require.NoError(t, err)

	p.Done(true)

	require.Equal(t, strings.Join([]string{
		"nginx Pulling",
		"nginx Pulled",
		"warning: tag deprecated",
		"partial line",
		"",
	}, "\n"), buf.String())
}

func TestJSONEmitsDockerComposeSchemaAndStreams(t *testing.T) {
	var buf bytes.Buffer
	p := JSON(&buf)
	p.Start(context.Background(), "upgrade")
	p.On(Event{ID: "pdns", ParentID: "stack", Text: "Rendering", Status: Working, Current: 1, Total: 4})
	p.Print(LevelWarn, "check admin settings")
	p.Done(true)

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	require.Len(t, lines, 2)

	var ev jsonMessage
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &ev))
	require.Equal(t, "pdns", ev.ID)
	require.Equal(t, "stack", ev.ParentID)
	require.Equal(t, "Working", ev.Status)
	require.Equal(t, 25, ev.Percent)

	var lg jsonLogRecord
	require.NoError(t, json.Unmarshal([]byte(lines[1]), &lg))
	require.Equal(t, "warn", lg.Level)
	require.Equal(t, "check admin settings", lg.Message)

	// Round-trip via StreamJSON with fallback parentID and non-JSON warning line.
	var dst bytes.Buffer
	plain := Plain(&dst)
	sw := StreamJSON(plain, "upgrade/step")
	_, err := sw.Write([]byte(`{"id":"Container web","status":"Working","text":"Starting"}` + "\nplain warning line\n"))
	require.NoError(t, err)
	require.Equal(t, "Container web Starting\nplain warning line\n", dst.String())
}

func TestQuietSilencesProgressAndInfoPreservesWarnings(t *testing.T) {
	var buf bytes.Buffer
	p := Quiet(&buf)
	p.Start(context.Background(), "upgrade")
	p.On(Event{ID: "pdns", Text: "Upgrading", Status: Working})
	p.Print(LevelInfo, "info line should be dropped")
	p.Print(LevelWarn, "warning: keep me")
	p.Print(LevelError, "error: keep me too")
	_, err := p.Writer().Write([]byte("slog warn line\n"))
	require.NoError(t, err)
	p.Done(true)

	require.Equal(t, "warning: keep me\nerror: keep me too\nslog warn line\n", buf.String())
}

func TestTTYSuspendPrintAndConcurrentRace(t *testing.T) {
	var buf bytes.Buffer
	p := newTTY(&buf, nil, false)
	t0 := time.Date(2026, 12, 15, 6, 0, 0, 0, time.UTC)
	p.size = func() (int, int) { return 80, 24 }
	p.now = func() time.Time { return t0 }

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	p.Start(ctx, "upgrade")
	p.On(Event{ID: "chart-a", Text: "Preflight", Status: Working})
	p.Print(LevelWarn, "warning: review config")

	// Nested refcounted Suspend/Unsuspend: stays silent until count hits 0.
	p.Suspend()
	p.Suspend()
	beforeSuspend := buf.Len()
	p.On(Event{ID: "chart-a", Text: "Deploying", Status: Working})
	p.mu.Lock()
	p.repaintLocked()
	p.mu.Unlock()
	require.Equal(t, beforeSuspend, buf.Len(), "suspended processor must not paint")

	// Print while suspended writes raw without cursor-up sequences.
	p.Print(LevelWarn, "foreign-warning")
	afterRaw := buf.String()[beforeSuspend:]
	require.Equal(t, "foreign-warning\n", afterRaw)

	p.Unsuspend()
	require.Equal(t, 1, p.suspendCount)
	p.Unsuspend()
	require.Equal(t, 0, p.suspendCount)

	// Concurrent writers + events + context cancel + idempotent Done under -race.
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			p.On(Event{ID: "task", Text: "Running", Status: Working, Percent: idx * 25, HasPercent: true})
			_, _ = p.Writer().Write([]byte("from goroutine\n"))
		}(i)
	}
	wg.Wait()

	cancel()
	p.Done(true)
	p.Done(true) // idempotent

	require.Contains(t, buf.String(), "warning: review config")
	require.Contains(t, buf.String(), "from goroutine")
}
