package core

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// ErrStreamIdle ends a stream whose connection went silent. A caller treats it
// like any dropped stream: reconnect, and resynchronise.
var ErrStreamIdle = errors.New("stream went silent")

// NewIdleReader wraps r so every read that returns bytes resets timer to limit.
func NewIdleReader(r io.Reader, timer *time.Timer, limit time.Duration) *IdleReader {
	return &IdleReader{r: r, timer: timer, limit: limit}
}

// IdleReader resets its timer on every read that returns bytes, so a stream
// that goes silent is cancelled by the timer instead of hanging.
type IdleReader struct {
	r     io.Reader
	timer *time.Timer
	limit time.Duration
}

// Read implements io.Reader. It returns the wrapped reader's error unwrapped,
// since a caller compares it with io.EOF.
func (i *IdleReader) Read(p []byte) (int, error) {
	n, err := i.r.Read(p)
	if n > 0 {
		i.timer.Reset(i.limit)
	}
	return n, err //nolint:wrapcheck // io.Reader's contract is the bare error, io.EOF included
}

// SSEFrame is one dispatched server-sent event: the fields of one or more
// `field: value` lines, grouped by the blank line that ends them.
type SSEFrame struct {
	Event string
	ID    string
	Data  []byte
}

// ScanSSE reads the text/event-stream format the manager's
// /state/.../stream endpoints write (httpapi.writeSSEFrame): `event:`,
// `id:` and `data:` lines terminated by a blank line, calling fn once per
// dispatched event. A line starting with `:` is a comment — the server's
// keep-alive (design D-5's Feed) — and carries no field. Returns when the
// stream ends cleanly, when fn errors, or when ctx ends.
func ScanSSE(ctx context.Context, body io.Reader, fn func(SSEFrame) error) error {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, sseBufferInitial), sseBufferMax)
	var b frameBuilder
	for scanner.Scan() {
		line := scanner.Text()
		if line != "" {
			b.field(line)
			continue
		}
		if f, ok := b.flush(); ok {
			if err := fn(f); err != nil {
				return err
			}
		}
	}
	return scanEnd(ctx, scanner.Err())
}

// Scanner buffer bounds: one frame may carry a whole object.
const (
	sseBufferInitial = 64 * 1024
	sseBufferMax     = 1 << 20
)

// scanEnd names why a scan stopped: the context's end, a read failure, or
// nothing at all when the server closed the stream cleanly (the caller
// re-watches).
func scanEnd(ctx context.Context, scanErr error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("SSE stream ended with its context: %w", ctx.Err())
	}
	if scanErr != nil {
		return fmt.Errorf("reading SSE stream: %w", scanErr)
	}
	return nil
}

// frameBuilder accumulates the lines of one frame until the blank line that
// ends it.
type frameBuilder struct {
	cur  SSEFrame
	data []string
}

// field applies one non-blank line. A line starting with `:` is a keep-alive
// comment and carries no field.
func (b *frameBuilder) field(line string) {
	switch {
	case strings.HasPrefix(line, "event:"):
		b.cur.Event = sseField(line, "event:")
	case strings.HasPrefix(line, "id:"):
		b.cur.ID = sseField(line, "id:")
	case strings.HasPrefix(line, "data:"):
		b.data = append(b.data, sseField(line, "data:"))
	}
}

// flush ends the frame. A bare blank line, or only a comment, dispatches
// nothing.
func (b *frameBuilder) flush() (SSEFrame, bool) {
	f, data := b.cur, b.data
	b.cur, b.data = SSEFrame{}, nil
	if f.Event == "" && len(data) == 0 {
		return SSEFrame{}, false
	}
	f.Data = []byte(strings.Join(data, "\n"))
	return f, true
}

// sseField strips an SSE field's prefix and the one optional leading space
// the wire format (and the manager's own writer) uses after the colon.
func sseField(line, prefix string) string {
	return strings.TrimPrefix(strings.TrimPrefix(line, prefix), " ")
}
