package progress

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
)

// JSON returns an NDJSON processor emitting Docker Compose compatible progress events.
func JSON(out io.Writer) Processor {
	p := &jsonProcessor{
		enc: json.NewEncoder(out),
	}
	p.writer = &lineWriter{
		emit: func(line string) {
			p.Print(LevelWarn, line)
		},
	}

	return p
}

type jsonProcessor struct {
	mu     sync.Mutex
	enc    *json.Encoder
	writer *lineWriter
}

// jsonMessage matches docker/compose cmd/display/json.go on the wire.
type jsonMessage struct {
	DryRun   bool   `json:"dry-run,omitempty"`
	Tail     bool   `json:"tail,omitempty"`
	ID       string `json:"id,omitempty"`
	ParentID string `json:"parent_id,omitempty"`
	Status   string `json:"status,omitempty"`
	Text     string `json:"text,omitempty"`
	Details  string `json:"details,omitempty"`
	Current  int64  `json:"current,omitempty"`
	Total    int64  `json:"total,omitempty"`
	Percent  int    `json:"percent,omitempty"`
}

type jsonLogRecord struct {
	Level   string `json:"level"`
	Message string `json:"message"`
}

func statusTitle(s Status) string {
	switch s {
	case Working:
		return "Working"
	case Done:
		return "Done"
	case Warning:
		return "Warning"
	case Error:
		return "Error"
	default:
		return "Working"
	}
}

func parseStatusTitle(s string) (Status, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "working":
		return Working, true
	case "done":
		return Done, true
	case "warning", "warn":
		return Warning, true
	case "error", "err":
		return Error, true
	default:
		return Working, false
	}
}

// ParseJSON decodes one Docker Compose --progress=json NDJSON line into an Event.
func ParseJSON(line string) (Event, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "{") {
		return Event{}, false
	}

	var msg jsonMessage
	err := json.Unmarshal([]byte(trimmed), &msg)
	if err != nil || msg.ID == "" {
		return Event{}, false
	}
	status, ok := parseStatusTitle(msg.Status)
	if !ok {
		return Event{}, false
	}

	return Event{
		ID:         msg.ID,
		ParentID:   msg.ParentID,
		Text:       msg.Text,
		Details:    msg.Details,
		Status:     status,
		Current:    msg.Current,
		Total:      msg.Total,
		Percent:    msg.Percent,
		HasPercent: msg.Percent > 0 || msg.Total > 0,
	}, true
}

// StreamJSON returns a line-buffered writer that decodes Docker Compose --progress=json lines into p.
func StreamJSON(p Processor, parentID string) io.Writer {
	return &lineWriter{
		emit: func(line string) {
			ev, ok := ParseJSON(line)
			if ok {
				if ev.ParentID == "" && parentID != "" {
					ev.ParentID = parentID
				}
				p.On(ev)
				return
			}
			trimmed := strings.TrimSpace(line)
			if trimmed != "" {
				p.Print(LevelWarn, trimmed)
			}
		},
	}
}

func (p *jsonProcessor) Start(_ context.Context, _ string) {}

func (p *jsonProcessor) On(events ...Event) {
	p.mu.Lock()
	defer p.mu.Unlock()

	for _, e := range events {
		pct := 0
		if e.Total > 0 {
			pct = int(min(e.Current*100/e.Total, 100))
		} else if e.HasPercent {
			pct = max(0, min(100, e.Percent))
		}
		rec := jsonMessage{
			ID:       e.ID,
			ParentID: e.ParentID,
			Status:   statusTitle(e.Status),
			Text:     e.Text,
			Details:  e.Details,
			Current:  e.Current,
			Total:    e.Total,
			Percent:  pct,
		}
		_ = p.enc.Encode(rec)
	}
}

func (p *jsonProcessor) Print(level Level, line string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	_ = p.enc.Encode(jsonLogRecord{
		Level:   level.String(),
		Message: strings.TrimSuffix(line, "\n"),
	})
}

func (p *jsonProcessor) Writer() io.Writer {
	return p.writer
}

func (p *jsonProcessor) Suspend() {}

func (p *jsonProcessor) Unsuspend() {}

func (p *jsonProcessor) Done(_ bool) {
	p.writer.Flush()
}
