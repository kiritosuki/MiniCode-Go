package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/kirito/minicode-go/internal/tool"
)

func loadExistingFile(targetPath string) (string, error) {
	data, err := os.ReadFile(targetPath)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func buildUnifiedDiff(filePath, before, after string) string {
	if before == after {
		return "(no changes for " + filePath + ")"
	}
	beforeLines := splitPatchLines(before)
	afterLines := splitPatchLines(after)
	ops := diffLines(beforeLines, afterLines)
	hunks := unifiedHunks(ops, 3)
	var b strings.Builder
	fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n", filePath, filePath)
	for _, h := range hunks {
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", h.oldStart, h.oldCount, h.newStart, h.newCount)
		for _, op := range h.ops {
			b.WriteByte(op.kind)
			b.WriteString(op.text)
			b.WriteByte('\n')
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

type diffOp struct {
	kind       byte
	text       string
	oldLine    int
	newLine    int
	oldAdvance int
	newAdvance int
}

type diffHunk struct {
	oldStart int
	oldCount int
	newStart int
	newCount int
	ops      []diffOp
}

func splitPatchLines(s string) []string {
	if s == "" {
		return nil
	}
	lines := strings.Split(s, "\n")
	if strings.HasSuffix(s, "\n") {
		lines = lines[:len(lines)-1]
	}
	return lines
}

func diffLines(a, b []string) []diffOp {
	lcs := make([][]int, len(a)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else if lcs[i+1][j] >= lcs[i][j+1] {
				lcs[i][j] = lcs[i+1][j]
			} else {
				lcs[i][j] = lcs[i][j+1]
			}
		}
	}
	var ops []diffOp
	i, j := 0, 0
	oldLine, newLine := 1, 1
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			ops = append(ops, diffOp{kind: ' ', text: a[i], oldLine: oldLine, newLine: newLine, oldAdvance: 1, newAdvance: 1})
			i++
			j++
			oldLine++
			newLine++
		case j < len(b) && (i == len(a) || lcs[i][j+1] > lcs[i+1][j]):
			ops = append(ops, diffOp{kind: '+', text: b[j], oldLine: oldLine, newLine: newLine, newAdvance: 1})
			j++
			newLine++
		default:
			ops = append(ops, diffOp{kind: '-', text: a[i], oldLine: oldLine, newLine: newLine, oldAdvance: 1})
			i++
			oldLine++
		}
	}
	return ops
}

func unifiedHunks(ops []diffOp, context int) []diffHunk {
	var changeIdx []int
	for i, op := range ops {
		if op.kind != ' ' {
			changeIdx = append(changeIdx, i)
		}
	}
	if len(changeIdx) == 0 {
		return nil
	}
	type span struct{ start, end int }
	var spans []span
	for _, idx := range changeIdx {
		start := max(0, idx-context)
		end := min(len(ops), idx+context+1)
		if len(spans) > 0 && start <= spans[len(spans)-1].end {
			if end > spans[len(spans)-1].end {
				spans[len(spans)-1].end = end
			}
			continue
		}
		spans = append(spans, span{start: start, end: end})
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].start < spans[j].start })
	hunks := make([]diffHunk, 0, len(spans))
	for _, sp := range spans {
		hops := ops[sp.start:sp.end]
		oldStart, newStart := hunkStarts(hops)
		oldCount, newCount := 0, 0
		for _, op := range hops {
			oldCount += op.oldAdvance
			newCount += op.newAdvance
		}
		hunks = append(hunks, diffHunk{oldStart: oldStart, oldCount: oldCount, newStart: newStart, newCount: newCount, ops: hops})
	}
	return hunks
}

func hunkStarts(ops []diffOp) (int, int) {
	for _, op := range ops {
		if op.oldAdvance > 0 || op.newAdvance > 0 {
			oldStart := op.oldLine
			newStart := op.newLine
			if op.oldAdvance == 0 {
				oldStart = max(1, op.oldLine-1)
			}
			if op.newAdvance == 0 {
				newStart = max(1, op.newLine-1)
			}
			return oldStart, newStart
		}
	}
	return 1, 1
}

func applyReviewedFileChange(ctx tool.Context, logicalPath, targetPath, nextContent string) tool.Result {
	prev, err := loadExistingFile(targetPath)
	if err != nil {
		return tool.Result{OK: false, Output: err.Error()}
	}
	if prev == nextContent {
		return tool.Result{OK: true, Output: "No changes needed for " + logicalPath}
	}
	diff := buildUnifiedDiff(logicalPath, prev, nextContent)
	if ctx.Permission != nil {
		if err := ctx.Permission.EnsureEdit(targetPath, diff); err != nil {
			return tool.Result{OK: false, Output: err.Error()}
		}
	}
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return tool.Result{OK: false, Output: err.Error()}
	}
	if err := os.WriteFile(targetPath, []byte(nextContent), 0o644); err != nil {
		return tool.Result{OK: false, Output: err.Error()}
	}
	return tool.Result{OK: true, Output: "Applied reviewed changes to " + logicalPath}
}
