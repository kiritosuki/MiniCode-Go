package history

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/kirito/minicode-go/internal/config"
)

const maxEntries = 500

type entry struct {
	Display   string `json:"display"`
	Timestamp int64  `json:"timestamp"`
	Project   string `json:"project"`
	SessionID string `json:"sessionId"`
}

func Load() []string {
	f, err := os.Open(config.HistoryPath())
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		var e entry
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.Display != "" {
			out = append(out, e.Display)
		}
	}
	return out
}

func Save(entries []string, cwd, sessionID string) error {
	if len(entries) == 0 {
		return nil
	}
	existing := Load()
	seen := map[string]bool{}
	for _, item := range existing {
		seen[item] = true
	}
	var newEntries []entry
	now := time.Now().UnixMilli()
	for _, item := range entries {
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		newEntries = append(newEntries, entry{Display: item, Timestamp: now, Project: cwd, SessionID: sessionID})
	}
	if len(newEntries) == 0 {
		return nil
	}
	if err := os.MkdirAll(config.HomeDir(), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(config.HistoryPath(), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	for _, e := range newEntries {
		line, _ := json.Marshal(e)
		if _, err := f.Write(append(line, '\n')); err != nil {
			_ = f.Close()
			return err
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	return trim()
}

func trim() error {
	f, err := os.Open(config.HistoryPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var lines []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		if sc.Text() != "" {
			lines = append(lines, sc.Text())
		}
	}
	_ = f.Close()
	if err := sc.Err(); err != nil {
		return err
	}
	if len(lines) <= maxEntries {
		return nil
	}
	lines = lines[len(lines)-maxEntries:]
	tmp := config.HistoryPath() + ".tmp"
	if err := os.WriteFile(tmp, []byte(joinLines(lines)), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, config.HistoryPath())
}

func joinLines(lines []string) string {
	if len(lines) == 0 {
		return ""
	}
	total := 0
	for _, line := range lines {
		total += len(line) + 1
	}
	buf := make([]byte, 0, total)
	for _, line := range lines {
		buf = append(buf, line...)
		buf = append(buf, '\n')
	}
	return string(buf)
}

func Path() string {
	return filepath.Clean(config.HistoryPath())
}
