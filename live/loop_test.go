package live

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Parts whose Read fails for a chunk holding a key starting with "bad", and panics for one starting with "panic"
type chunkParts struct{ testParts }

func (chunkParts) Read(_ context.Context, _ pgx.Tx, keys []string) (PartsRead, error) {
	gens := map[string]any{}
	for _, key := range keys {
		if strings.HasPrefix(key, "bad") {
			return PartsRead{}, errors.New("statement timeout")
		}
		if strings.HasPrefix(key, "panic") {
			panic("nil table")
		}
		gens[key] = gen{version: 1}
	}
	return PartsRead{Content: "rows", Gens: gens}, nil
}

// a render showing a chunk's worth of parts named prefix, so each render is read in its own chunk
func chunkRender(prefix string) tickRender[string, testViewer] {
	keys := make([]string, PARTS_READ_CHUNK)
	for i := range keys {
		keys[i] = fmt.Sprintf("%s%02d", prefix, i)
	}
	return tickRender[string, testViewer]{data: prefix, partsOf: keys}
}

// A chunk failing to read (an error or a panic) leaves only its own pages unread: the other chunks' pages get their parts
func TestReadPartsIsolatesAFailingChunk(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("DATABASE_URL isn't set")
	}
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	srv := &Server[testViewer]{cfg: Config[testViewer]{Pool: pool, Parts: chunkParts{}}}
	page := Page[string, string, testViewer]{WithParts: func(data string, read PartsRead) string {
		return fmt.Sprintf("%s with %d parts of %v", data, len(read.Gens), read.Content)
	}}
	renders := []tickRender[string, testViewer]{chunkRender("good"), chunkRender("bad"), chunkRender("panic"), {data: "partless"}, chunkRender("fine")}

	_, err = readParts(ctx, srv, page, renders)
	if err == nil || !strings.Contains(err.Error(), "statement timeout") {
		t.Fatalf("expected the first failing chunk's error, got %v", err)
	}
	want := map[string]string{
		"good":     "good with 50 parts of rows",
		"fine":     "fine with 50 parts of rows",
		"partless": "partless",
	}
	for _, r := range renders {
		if expected, ok := want[strings.SplitN(r.data, " ", 2)[0]]; ok {
			if r.err != nil || r.data != expected {
				t.Fatalf("expected %q read, got %q, %v", expected, r.data, r.err)
			}
			continue
		}
		if r.err != errPartsUnread {
			t.Fatalf("expected %q unread, got %v", r.data, r.err)
		}
	}
}
