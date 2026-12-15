// Package progress renders live multi-task terminal progress with plain, JSON, and quiet fallbacks.
package progress

import (
	"context"
	"io"
	"os"

	"golang.org/x/term"
)

// Status describes the lifecycle state of a task.
type Status int

const (
	// Working indicates a task is currently in progress.
	Working Status = iota
	// Done indicates a task completed successfully.
	Done
	// Warning indicates a task completed with a warning.
	Warning
	// Error indicates a task failed.
	Error
)

// String returns the lowercase name of s.
func (s Status) String() string {
	switch s {
	case Working:
		return "working"
	case Done:
		return "done"
	case Warning:
		return "warning"
	case Error:
		return "error"
	default:
		return "unknown"
	}
}

// Level classifies explicit lines printed alongside progress output.
type Level int

const (
	// LevelInfo is informational output, silenced in Quiet mode.
	LevelInfo Level = iota
	// LevelWarn is warning output, preserved in Quiet mode.
	LevelWarn
	// LevelError is error output, preserved in Quiet mode.
	LevelError
)

// String returns the lowercase name of l.
func (l Level) String() string {
	switch l {
	case LevelInfo:
		return "info"
	case LevelWarn:
		return "warn"
	case LevelError:
		return "error"
	default:
		return "info"
	}
}

// Event reports a state or progress update for a single task.
type Event struct {
	ID         string
	ParentID   string
	Text       string
	Details    string
	Status     Status
	Current    int64
	Total      int64
	Percent    int
	HasPercent bool
}

// Processor receives task events and renders them to an output stream.
type Processor interface {
	Start(ctx context.Context, operation string)
	On(events ...Event)
	Print(level Level, line string)
	Writer() io.Writer
	Suspend()
	Unsuspend()
	Done(ok bool)
}

// Option customizes a TTY or Auto Processor.
type Option func(*ttyConfig)

type ttyConfig struct {
	colorSet bool
	color    bool
}

// WithNoColor disables ANSI colors and forces pure ASCII glyphs.
func WithNoColor(noColor bool) Option {
	return func(c *ttyConfig) {
		c.colorSet = true
		c.color = !noColor
	}
}

// Auto returns a TTY processor when out is an interactive terminal (not CI or dumb), else Plain.
func Auto(out io.Writer, opts ...Option) Processor {
	f, ok := out.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) {
		return Plain(out)
	}
	if os.Getenv("TERM") == "dumb" || os.Getenv("CI") != "" {
		return Plain(out)
	}

	cfg := ttyConfig{
		color: os.Getenv("NO_COLOR") == "",
	}
	for _, opt := range opts {
		opt(&cfg)
	}

	return newTTY(out, f, cfg.color)
}

// TTY returns a live animated terminal processor regardless of whether out is a terminal.
func TTY(out io.Writer, opts ...Option) Processor {
	cfg := ttyConfig{
		color: os.Getenv("NO_COLOR") == "",
	}
	for _, opt := range opts {
		opt(&cfg)
	}

	f, _ := out.(*os.File)

	return newTTY(out, f, cfg.color)
}

// IsTTY reports whether p renders a live animated terminal block.
func IsTTY(p Processor) bool {
	_, ok := p.(*ttyProcessor)

	return ok
}
