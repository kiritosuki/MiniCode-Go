package tools

import (
	"strings"
	"testing"
	"time"

	"github.com/kirito/minicode-go/internal/tool"
)

func TestParseSearchHTMLNormalizesDuckDuckGoLinks(t *testing.T) {
	html := `<html><body>
<a class="result-link" rel="nofollow" href="/l/?kh=-1&amp;uddg=https%3A%2F%2Fexample.com%2Fdoc%3Fa%3D1">Example <b>Doc</b></a>
<td class="result-snippet">A useful result</td><span class="link-text">example.com</span>
<a href="https://blocked.example.com/x">Blocked</a>
</body></html>`
	results := parseSearchHTML(html)
	if len(results) == 0 {
		t.Fatal("expected parsed results")
	}
	if results[0].title != "Example Doc" {
		t.Fatalf("unexpected title: %q", results[0].title)
	}
	if results[0].link != "https://example.com/doc?a=1" {
		t.Fatalf("unexpected normalized link: %q", results[0].link)
	}
	if results[0].snippet != "A useful result" || results[0].display != "example.com" {
		t.Fatalf("unexpected metadata: %#v", results[0])
	}
}

func TestFilterDomainsAllowsSubdomainsAndBlocks(t *testing.T) {
	results := []webResult{
		{title: "a", link: "https://docs.example.com/a"},
		{title: "b", link: "https://bad.example.com/b"},
		{title: "c", link: "https://other.test/c"},
	}
	filtered := filterDomains(results, []string{"example.com"}, []string{"bad.example.com"})
	if len(filtered) != 1 {
		t.Fatalf("expected one filtered result, got %#v", filtered)
	}
	if filtered[0].link != "https://docs.example.com/a" {
		t.Fatalf("unexpected filtered result: %#v", filtered[0])
	}
}

func TestLimitedBufferTruncatesWithoutWriteError(t *testing.T) {
	var b limitedBuffer
	b.limit = 5
	n, err := b.Write([]byte("abcdef"))
	if err != nil || n != 6 {
		t.Fatalf("unexpected write n=%d err=%v", n, err)
	}
	if b.String() != "abcde" || !b.Truncated() {
		t.Fatalf("expected truncated buffer, got %q truncated=%v", b.String(), b.Truncated())
	}
}

func TestCommandTimeoutEnv(t *testing.T) {
	t.Setenv("MINI_CODE_COMMAND_TIMEOUT_MS", "10")
	if got := commandTimeout(); got != 10*time.Millisecond {
		t.Fatalf("unexpected timeout: %v", got)
	}
	t.Setenv("MINI_CODE_COMMAND_TIMEOUT_MS", "0")
	if got := commandTimeout(); got != 0 {
		t.Fatalf("expected disabled timeout, got %v", got)
	}
}

func TestRunCommandTimeout(t *testing.T) {
	t.Setenv("MINI_CODE_COMMAND_TIMEOUT_MS", "20")
	def := RunCommand()
	result := def.Run([]byte(`{"command":"sh","args":["-c","sleep 1"]}`), testToolContext(t))
	if result.OK || !strings.Contains(result.Output, "timed out") {
		t.Fatalf("expected timeout failure, got ok=%v output=%q", result.OK, result.Output)
	}
}

func TestExtractHTMLRedirectAndReadableText(t *testing.T) {
	target := extractHTMLRedirectURL(`<meta http-equiv="refresh" content="0; url=/next">`, "https://example.com/start")
	if target != "https://example.com/next" {
		t.Fatalf("unexpected redirect: %q", target)
	}
	text := extractReadableText(`<html><head><title>T</title><style>x</style></head><body>Hello <script>x</script><b>World</b></body></html>`)
	if !strings.Contains(text, "Hello World") || strings.Contains(text, "script") || strings.Contains(text, "style") {
		t.Fatalf("unexpected readable text: %q", text)
	}
}

func testToolContext(t *testing.T) tool.Context {
	t.Helper()
	return tool.Context{CWD: t.TempDir()}
}
