package tools

import (
	"strings"
	"testing"
)

func TestBuildUnifiedDiffUsesContextHunks(t *testing.T) {
	before := strings.Join([]string{
		"one", "two", "three", "four", "five", "six", "seven", "eight", "nine",
	}, "\n") + "\n"
	after := strings.Join([]string{
		"one", "two", "THREE", "four", "five", "six", "seven", "eight", "nine",
	}, "\n") + "\n"
	diff := buildUnifiedDiff("a.txt", before, after)
	if !strings.Contains(diff, "--- a/a.txt\n+++ b/a.txt\n@@ -1,6 +1,6 @@") {
		t.Fatalf("unexpected diff header/hunk:\n%s", diff)
	}
	if strings.Contains(diff, " eight") || strings.Contains(diff, " nine") {
		t.Fatalf("diff should not include unchanged lines outside context:\n%s", diff)
	}
	if !strings.Contains(diff, "-three\n+THREE") {
		t.Fatalf("diff missing changed lines:\n%s", diff)
	}
}

func TestBuildUnifiedDiffAdditionAndDeletion(t *testing.T) {
	diff := buildUnifiedDiff("a.txt", "a\nb\n", "a\nc\nb\n")
	if !strings.Contains(diff, "+c") {
		t.Fatalf("missing added line:\n%s", diff)
	}
	diff = buildUnifiedDiff("a.txt", "a\nc\nb\n", "a\nb\n")
	if !strings.Contains(diff, "-c") {
		t.Fatalf("missing deleted line:\n%s", diff)
	}
}
