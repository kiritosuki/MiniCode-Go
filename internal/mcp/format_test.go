package mcp

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestFormatResourceList(t *testing.T) {
	raw := json.RawMessage(`{"resources":[{"uri":"file://a","name":"A","description":"desc","mimeType":"text/plain"}]}`)
	got := formatResourceList("srv", raw)
	if !strings.Contains(got, "srv: file://a (A) - desc [text/plain]") {
		t.Fatalf("unexpected resource list: %s", got)
	}
}

func TestFormatReadResourceResult(t *testing.T) {
	raw := json.RawMessage(`{"contents":[{"uri":"file://a","mimeType":"text/plain","text":"hello"}]}`)
	got := formatReadResourceResult(raw)
	if !got.OK || !strings.Contains(got.Output, "URI: file://a") || !strings.Contains(got.Output, "hello") {
		t.Fatalf("unexpected resource result: %+v", got)
	}
}

func TestFormatPromptListAndResult(t *testing.T) {
	list := formatPromptList("srv", json.RawMessage(`{"prompts":[{"name":"review","description":"Review code","arguments":[{"name":"path","required":true}]}]}`))
	if !strings.Contains(list, "srv: review args=[path*] - Review code") {
		t.Fatalf("unexpected prompt list: %s", list)
	}
	result := formatPromptResult(json.RawMessage(`{"description":"desc","messages":[{"role":"user","content":[{"type":"text","text":"hello"}]}]}`))
	if !result.OK || !strings.Contains(result.Output, "DESCRIPTION: desc") || !strings.Contains(result.Output, "[user]\nhello") {
		t.Fatalf("unexpected prompt result: %+v", result)
	}
}

func TestExtractSSEDataUsesLastEventAndMultilineData(t *testing.T) {
	payload := strings.Join([]string{
		"event: ping",
		"data: {\"ignored\":true}",
		"",
		"event: message",
		"data: {\"jsonrpc\":\"2.0\",",
		"data: \"result\":{\"ok\":true}}",
		"",
		"data: [DONE]",
	}, "\n")
	got := string(extractSSEData([]byte(payload)))
	want := "{\"jsonrpc\":\"2.0\",\n\"result\":{\"ok\":true}}"
	if got != want {
		t.Fatalf("unexpected SSE extraction:\n%s", got)
	}
}
