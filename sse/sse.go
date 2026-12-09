/*
Package sse writes Server-Sent Events for Datastar without copying.

The datastar SDK copies every event it sends. A live page re-sends the same rendered frame to every subscriber, so
this package frames an event once into bytes (PatchElements, PatchElementsHTML) and Writer sends those bytes as they
are, keeping one copy of each frame instead of one per connected client.
*/
package sse

import (
	"bytes"
	"errors"
	"net/http"
	"time"

	"maragu.dev/gomponents"
)

type Writer struct {
	w       http.ResponseWriter
	flusher http.Flusher
}

// NewWriter sets the event stream headers on w. It fails if w can't flush, since an unflushed stream never arrives.
func NewWriter(w http.ResponseWriter) (*Writer, error) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return nil, errors.New("response writer does not support streaming")
	}

	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache, no-transform")
	h.Set("X-Accel-Buffering", "no")

	return &Writer{
		w:       w,
		flusher: flusher,
	}, nil
}

// Write sends one or more already-framed events. It doesn't flush, so a caller can batch several then Flush once.
func (s *Writer) Write(event []byte) error {
	if len(event) == 0 {
		return nil
	}
	_, err := s.w.Write(event)
	return err
}

func (s *Writer) Flush() {
	s.flusher.Flush()
}

/*
heartbeatFrame is an SSE comment line, ignored by the client's event parser.
Written periodically so a stream with no updates never sits idle:
idle streams get reaped by everything in the path (cloudflared, the
browser's QUIC connection), and a write is the only thing that tells us
a client is gone.
*/
var heartbeatFrame = []byte(": ping\n\n")

// HeartbeatInterval is how often to call Heartbeat, kept well under the idle timeouts of
// the proxies we sit behind (60s is the common default)
const HeartbeatInterval = 20 * time.Second

// Heartbeat writes and flushes a comment frame. Its error is how a server learns the client is gone.
func (s *Writer) Heartbeat() error {
	if err := s.Write(heartbeatFrame); err != nil {
		return err
	}
	s.Flush()
	return nil
}

var (
	patchElementsEvent      = []byte("event: datastar-patch-elements\n")
	patchElementsLinePrefix = []byte("data: elements ")
)

/*
PatchElements renders node into one datastar-patch-elements event, patched by id (Datastar's default morph).

Newlines in the HTML would end the SSE data line, so each line of output gets its own "data: elements " prefix,
which Datastar joins back together. That bloats output with many newlines a little, but stripping them is too risky
when scripts or <pre> rely on them.
*/
func PatchElements(node gomponents.Node) ([]byte, error) {
	var b bytes.Buffer
	b.Write(patchElementsEvent)
	data := newDataWriter(&b, patchElementsLinePrefix)
	if err := node.Render(data); err != nil {
		return nil, err
	}
	if err := data.Close(); err != nil {
		return nil, err
	}
	b.WriteByte('\n')
	return b.Bytes(), nil
}

/*
PatchElementsHTML frames html into one datastar-patch-elements event patching the element selector finds, as mode
says (outer, inner, append, prepend, before, after, replace, remove). selector and mode must not contain newlines.
*/
func PatchElementsHTML(selector string, mode string, html string) []byte {
	var b bytes.Buffer
	b.Write(patchElementsEvent)
	b.WriteString("data: selector " + selector + "\n")
	b.WriteString("data: mode " + mode + "\n")
	data := newDataWriter(&b, patchElementsLinePrefix)
	_, _ = data.Write([]byte(html)) // writes to a bytes.Buffer don't fail
	_ = data.Close()
	b.WriteByte('\n')
	return b.Bytes()
}

// dataWriter prefixes every line written to it with field, so a multi-line value becomes one SSE data line each
type dataWriter struct {
	buf       *bytes.Buffer
	field     []byte
	lineStart bool
}

func newDataWriter(buf *bytes.Buffer, fieldPrefix []byte) *dataWriter {
	return &dataWriter{
		buf:       buf,
		field:     fieldPrefix,
		lineStart: true,
	}
}

func (w *dataWriter) Write(p []byte) (int, error) {
	start := 0
	for i, b := range p {
		if b != '\n' {
			continue
		}
		if err := w.writeLine(p[start:i]); err != nil {
			return 0, err
		}
		start = i + 1
	}
	if start < len(p) {
		if w.lineStart {
			if _, err := w.buf.Write(w.field); err != nil {
				return 0, err
			}
			w.lineStart = false
		}
		if _, err := w.buf.Write(p[start:]); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

func (w *dataWriter) writeLine(line []byte) error {
	if w.lineStart {
		if _, err := w.buf.Write(w.field); err != nil {
			return err
		}
	}
	if _, err := w.buf.Write(line); err != nil {
		return err
	}
	if err := w.buf.WriteByte('\n'); err != nil {
		return err
	}
	w.lineStart = true
	return nil
}

func (w *dataWriter) Close() error {
	return w.writeLine(nil)
}
