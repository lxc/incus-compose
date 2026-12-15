package progress

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
)

// Plain returns a line-oriented processor with no ANSI cursor control.
func Plain(out io.Writer) Processor {
	p := &plainProcessor{
		out:  out,
		last: make(map[string]string),
	}
	p.writer = &lineWriter{
		emit: func(line string) {
			p.Print(LevelWarn, line)
		},
	}

	return p
}

type plainProcessor struct {
	mu     sync.Mutex
	out    io.Writer
	last   map[string]string
	writer *lineWriter
}

func (p *plainProcessor) Start(_ context.Context, _ string) {}

func (p *plainProcessor) On(events ...Event) {
	p.mu.Lock()
	defer p.mu.Unlock()

	for _, e := range events {
		sig := fmt.Sprintf("%d|%s|%s", e.Status, e.Text, e.Details)
		if p.last[e.ID] == sig {
			continue
		}
		p.last[e.ID] = sig

		var parts []string
		if e.ID != "" {
			parts = append(parts, e.ID)
		}
		if e.Text != "" {
			parts = append(parts, e.Text)
		} else {
			parts = append(parts, e.Status.String())
		}
		if e.Details != "" {
			parts = append(parts, e.Details)
		}
		_, _ = fmt.Fprintln(p.out, strings.Join(parts, " "))
	}
}

func (p *plainProcessor) Print(_ Level, line string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	_, _ = fmt.Fprintln(p.out, strings.TrimSuffix(line, "\n"))
}

func (p *plainProcessor) Writer() io.Writer {
	return p.writer
}

func (p *plainProcessor) Suspend() {}

func (p *plainProcessor) Unsuspend() {}

func (p *plainProcessor) Done(_ bool) {
	p.writer.Flush()
}
