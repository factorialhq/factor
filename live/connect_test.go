package live

import (
	"strings"
	"testing"
	"time"
)

func TestConnect(t *testing.T) {
	t.Parallel()
	var b strings.Builder
	if err := Connect("/live/notes?org=a&write=true", time.UnixMilli(1700000000123)).Render(&b); err != nil {
		t.Fatal(err)
	}
	html := b.String()
	for _, want := range []string{
		`id="` + CONNECTION_ID + `"`, `data-ignore-morph`,
		// gomponents escapes the attribute: the script's quotes and the URL's &
		`@post(&#34;/live/notes?org=a\u0026write=true&#34;`, `retry: &#39;always&#39;`, `retryMaxCount: Infinity`, `openWhenHidden: true`,
		`&#39;` + RenderedHeader + `&#39;: &#34;1700000000123&#34;`, `&#39;` + TabHeader + `&#39;: window.presence?.tab`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("want %s in %s", want, html)
		}
	}

	b.Reset()
	if err := Connect("/live/x", time.Time{}).Render(&b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), `&#39;`+RenderedHeader+`&#39;: &#34;&#34;`) {
		t.Errorf("an unknown read time sends none: %s", b.String())
	}
}
