package mcp

import (
	"os"
	"testing"
)

func TestProtocolCacheRoundTrip(t *testing.T) {
	home := t.TempDir()
	t.Setenv("MINI_CODE_HOME", home)
	cache := map[string]string{"server::cmd": "newline-json"}
	if err := writeProtocolCache(cache); err != nil {
		t.Fatal(err)
	}
	got := readProtocolCache()
	if got["server::cmd"] != "newline-json" {
		t.Fatalf("unexpected cache: %#v", got)
	}
	if _, err := os.Stat(protocolCachePath()); err != nil {
		t.Fatal(err)
	}
}

func TestPreferProtocolMovesCachedProtocolFirst(t *testing.T) {
	got := preferProtocol([]string{"content-length", "newline-json"}, "newline-json")
	if len(got) != 2 || got[0] != "newline-json" || got[1] != "content-length" {
		t.Fatalf("unexpected order: %#v", got)
	}
}
