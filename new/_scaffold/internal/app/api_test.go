package app

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/factorialhq/factor/auth"

	"github.com/google/uuid"
)

// a body that stops arriving is refused once its time is up; one that arrived leaves the request all the time it needs
func TestReadBodyTimeout(t *testing.T) {
	t.Parallel()
	const timeout = 200 * time.Millisecond
	a := &App{}
	handler := a.readBody(API_BODY_MAX, timeout)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
			t.Error("want a request whose body arrived to outlive the body's deadline")
		case <-time.After(2 * timeout):
		}
		_, _ = io.Copy(w, r.Body)
	}))
	scope := OrgScope{User: auth.User{Id: uuid.Must(uuid.NewV7())}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r.WithContext(WithScope(r.Context(), scope)))
	}))
	t.Cleanup(server.Close)

	resp, err := http.Post(server.URL, "application/json", strings.NewReader("[]"))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if body, err := io.ReadAll(resp.Body); err != nil || resp.StatusCode != http.StatusOK || string(body) != "[]" {
		t.Fatalf("want the body handed on, got %d %q, %v", resp.StatusCode, body, err)
	}

	conn, err := net.Dial("tcp", server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(conn, "POST / HTTP/1.1\r\nHost: app\r\nContent-Length: 10\r\n\r\n["); err != nil {
		t.Fatal(err)
	}
	if answer, err := io.ReadAll(conn); err != nil || !strings.HasPrefix(string(answer), "HTTP/1.1 408 ") {
		t.Fatalf("want 408 and the connection closed, got %q, %v", answer, err)
	}
}
