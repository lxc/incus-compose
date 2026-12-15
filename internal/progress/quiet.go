package progress

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
)

// Quiet returns a processor that silences progress and info lines while preserving warnings and errors.
func Quiet(out io.Writer) Processor {
	p := &quietProcessor{out: out}
	p.writer = &lineWriter{
		emit: func(line string) {
			p.Print(LevelWarn, line)
		},
	}

	return p
}

type quietProcessor struct {
	mu     sync.Mutex
	out    io.Writer
	writer *lineWriter
}

func (p *quietProcessor) Start(_ context.Context, _ string) {}

func (p *quietProcessor) On(_ ...Event) {}

func (p *quietProcessor) Print(level Level, line string) {
	if level == LevelInfo {
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	_, _ = fmt.Fprintln(p.out, strings.TrimSuffix(line, "\n"))
}

func (p *quietProcessor) Writer() io.Writer {
	return p.writer
}

func (p *quietProcessor) Suspend() {}

func (p *quietProcessor) Unsuspend() {}

func (p *quietProcessor) Done(_ bool) {
	p.writer.Flush()
}
