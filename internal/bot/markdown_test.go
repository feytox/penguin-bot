package bot

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestMarkdownToTelegramHTML(t *testing.T) {
	t.Parallel()

	md := "## Summary\nUse `fmt.Println(<x>)` and **bold** or *italic*.\nSee [Go](https://go.dev).\n```go\nif a < b && c > d {\n}\n```"
	got := markdownToTelegramHTML(md)

	checks := []string{
		"<b>Summary</b>",
		"<code>fmt.Println(&lt;x&gt;)</code>",
		"<b>bold</b>",
		"<i>italic</i>",
		`<a href="https://go.dev">Go</a>`,
		"<pre><code>if a &lt; b &amp;&amp; c &gt; d {\n}</code></pre>",
	}

	for _, want := range checks {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in rendered HTML:\n%s", want, got)
		}
	}
}

func TestFormatAIResponseTruncatesLongText(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("a", 5000)

	plain := formatAIResponsePlain("Gemini", long, "")
	if utf8.RuneCountInString(plain) > telegramMaxRunes {
		t.Fatalf("plain len = %d > %d", utf8.RuneCountInString(plain), telegramMaxRunes)
	}

	if !strings.HasSuffix(plain, "(обрезано)") {
		t.Fatalf("expected truncated suffix in plain output")
	}

	rendered := formatAIResponseHTML("Gemini", long, "warn")
	if !strings.Contains(rendered, "(обрезано)") || !strings.Contains(rendered, "<i>warn</i>") {
		t.Fatalf("unexpected rendered HTML: %s", rendered)
	}
}
