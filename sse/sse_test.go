package sse

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"maragu.dev/gomponents"
)

type failingFlushWriter struct {
	header  http.Header
	writes  int
	flushes int
}

func (f *failingFlushWriter) Header() http.Header {
	if f.header == nil {
		f.header = http.Header{}
	}
	return f.header
}

func (f *failingFlushWriter) Write([]byte) (int, error) {
	f.writes++
	return 0, errors.New("client gone")
}

func (f *failingFlushWriter) WriteHeader(int) {}

func (f *failingFlushWriter) Flush() { f.flushes++ }

func TestHeartbeatWritesCommentFrame(t *testing.T) {
	rec := httptest.NewRecorder()
	stream, err := NewWriter(rec)
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}

	if err := stream.Heartbeat(); err != nil {
		t.Fatalf("Heartbeat: %v", err)
	}

	// a comment line, so the client's event parser ignores it
	if got := rec.Body.String(); got != ": ping\n\n" {
		t.Fatalf("expected a comment frame, got %q", got)
	}
	if !rec.Flushed {
		t.Fatal("expected heartbeat to flush")
	}
}

func TestHeartbeatReportsDisconnectedClient(t *testing.T) {
	w := &failingFlushWriter{}
	stream, err := NewWriter(w)
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}

	if err := stream.Heartbeat(); err == nil {
		t.Fatal("expected a write error so the subscription loop can unsubscribe")
	}
	if w.flushes != 0 {
		t.Fatalf("expected no flush after a failed write, got %d", w.flushes)
	}
}

func TestHeartbeatIntervalStaysUnderProxyIdleTimeouts(t *testing.T) {
	if HeartbeatInterval <= 0 || HeartbeatInterval >= 60*time.Second {
		t.Fatalf("heartbeat interval %s must stay under the 60s idle timeout proxies commonly default to", HeartbeatInterval)
	}
}

// a newline in the HTML would end the SSE data line, so every line gets its own data: prefix
func TestPatchElementsPrefixesEveryLine(t *testing.T) {
	frame, err := PatchElements(gomponents.Raw("<div id=\"a\">one\ntwo</div>"))
	if err != nil {
		t.Fatal(err)
	}
	want := "event: datastar-patch-elements\n" +
		"data: elements <div id=\"a\">one\n" +
		"data: elements two</div>\n\n"
	if string(frame) != want {
		t.Fatalf("frame:\n%q\nwant:\n%q", frame, want)
	}
}

func TestPatchElementsHTMLNamesSelectorAndMode(t *testing.T) {
	frame := PatchElementsHTML("#inbox", "append", "<li>x</li>")
	want := "event: datastar-patch-elements\n" +
		"data: selector #inbox\n" +
		"data: mode append\n" +
		"data: elements <li>x</li>\n\n"
	if string(frame) != want {
		t.Fatalf("frame:\n%q\nwant:\n%q", frame, want)
	}
}
