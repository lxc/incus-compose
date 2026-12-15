package progress

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"
)

type ttyProcessor struct {
	mu           sync.Mutex
	out          io.Writer
	color        bool
	tree         taskTree
	scr          screen
	operation    string
	suspendCount int
	stopTicks    context.CancelFunc
	ticksExited  chan struct{}
	writer       *lineWriter

	size func() (width, height int)
	now  func() time.Time
}

func newTTY(out io.Writer, f *os.File, color bool) *ttyProcessor {
	p := &ttyProcessor{
		out:   out,
		color: color,
		tree:  newTaskTree(),
		scr:   screen{out: out},
		size: func() (int, int) {
			if f == nil {
				return 80, 24
			}
			w, h, err := term.GetSize(int(f.Fd()))
			if err != nil || w <= 0 || h <= 0 {
				return 80, 24
			}
			return w, h
		},
		now: time.Now,
	}
	p.writer = &lineWriter{
		emit: func(line string) {
			p.Print(LevelWarn, line)
		},
	}

	return p
}

func (p *ttyProcessor) Start(ctx context.Context, operation string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.stopTicks != nil {
		p.stopTicks()
		p.stopTicks = nil
	}
	if p.suspendCount > 0 {
		p.suspendCount = 0
		p.scr.reset()
	}
	p.operation = operation

	tickCtx, cancel := context.WithCancel(ctx)
	exited := make(chan struct{})
	p.stopTicks = cancel
	p.ticksExited = exited
	go p.refresh(tickCtx, exited)
}

func (p *ttyProcessor) refresh(ctx context.Context, exited chan<- struct{}) {
	defer close(exited)
	ticker := time.NewTicker(tickInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			p.mu.Lock()
			p.repaintLocked()
			p.mu.Unlock()
		}
	}
}

func (p *ttyProcessor) On(events ...Event) {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := p.now()
	for _, ev := range events {
		p.tree.apply(ev, now)
	}
}

func (p *ttyProcessor) Print(_ Level, line string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	trimmed := strings.TrimSuffix(line, "\n")
	if p.suspendCount > 0 {
		_, _ = fmt.Fprintln(p.out, trimmed)
		return
	}

	p.scr.clear()
	_, _ = fmt.Fprintln(p.out, trimmed)
	p.repaintLocked()
}

func (p *ttyProcessor) Writer() io.Writer {
	return p.writer
}

func (p *ttyProcessor) Suspend() {
	p.mu.Lock()
	defer p.mu.Unlock()

	p.suspendCount++
}

func (p *ttyProcessor) Unsuspend() {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.suspendCount == 0 {
		return
	}
	p.suspendCount--
	if p.suspendCount == 0 {
		p.scr.reset()
		p.repaintLocked()
	}
}

func (p *ttyProcessor) Done(ok bool) {
	p.writer.Flush()

	p.mu.Lock()
	if p.stopTicks != nil {
		p.stopTicks()
		p.stopTicks = nil
	}
	exited := p.ticksExited
	p.ticksExited = nil

	if p.operation != "" {
		if ok {
			p.tree.markAllDone(p.now())
		}
		p.repaintLocked()
		p.operation = ""
		p.scr.reset()
	}
	p.mu.Unlock()

	if exited != nil {
		<-exited
	}
}

func (p *ttyProcessor) repaintLocked() {
	if p.suspendCount > 0 || p.operation == "" || len(p.tree.nodes) == 0 {
		return
	}
	width, height := p.size()
	lines := layoutFrame(&p.tree, p.operation, layoutOpts{
		width:  width,
		height: height,
		color:  p.color,
		now:    p.now(),
	})
	p.scr.paint(lines, width)
}
