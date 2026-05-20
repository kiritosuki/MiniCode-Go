package history

import (
	"os"
	"testing"

	"github.com/kirito/minicode-go/internal/config"
)

func TestSaveLoadAndTrimHistory(t *testing.T) {
	t.Setenv("MINI_CODE_HOME", t.TempDir())
	var entries []string
	for i := 0; i < maxEntries+5; i++ {
		entries = append(entries, "entry-"+string(rune('a'+i%26))+string(rune('a'+i/26)))
	}
	if err := Save(entries, "/tmp/project", "sess"); err != nil {
		t.Fatal(err)
	}
	loaded := Load()
	if len(loaded) != maxEntries {
		t.Fatalf("expected trimmed history length %d, got %d", maxEntries, len(loaded))
	}
	if loaded[0] != entries[5] {
		t.Fatalf("expected oldest retained entry %q, got %q", entries[5], loaded[0])
	}
	if err := Save([]string{entries[len(entries)-1]}, "/tmp/project", "sess"); err != nil {
		t.Fatal(err)
	}
	loaded = Load()
	if len(loaded) != maxEntries {
		t.Fatalf("duplicate save should not append, got %d", len(loaded))
	}
	if _, err := os.Stat(config.HistoryPath()); err != nil {
		t.Fatal(err)
	}
}
