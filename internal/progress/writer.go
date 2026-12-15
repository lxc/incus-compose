package progress

import (
	"bytes"
	"sync"
)

// lineWriter buffers partial writes until a newline so torn writes never split a progress block.
type lineWriter struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	emit func(line string)
}

func (w *lineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	_, _ = w.buf.Write(p)
	for {
		data := w.buf.Bytes()
		idx := bytes.IndexByte(data, '\n')
		if idx < 0 {
			break
		}
		line := string(data[:idx])
		w.buf.Next(idx + 1)
		w.emit(line)
	}

	return len(p), nil
}

// Flush emits any trailing partial line without a newline.
func (w *lineWriter) Flush() {
	w.mu.Lock()
	if w.buf.Len() == 0 {
		w.mu.Unlock()
		return
	}
	line := w.buf.String()
	w.buf.Reset()
	w.mu.Unlock()

	w.emit(line)
}
