package tools

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/kirito/minicode-go/internal/tool"
	"github.com/kirito/minicode-go/internal/workspace"
)

func ListFiles() tool.Definition {
	type input struct {
		Path string `json:"path"`
	}
	return tool.Definition{
		Name: "list_files", Description: "List files in a directory relative to the workspace root.",
		InputSchema: tool.ObjectSchema(map[string]any{"path": map[string]any{"type": "string"}}),
		Run: func(raw json.RawMessage, ctx tool.Context) tool.Result {
			var in input
			_ = json.Unmarshal(raw, &in)
			target, err := workspace.ResolveToolPath(ctx, valueOr(in.Path, "."), "list")
			if err != nil {
				return fail(err)
			}
			entries, err := os.ReadDir(target)
			if err != nil {
				return fail(err)
			}
			var lines []string
			for i, e := range entries {
				if i >= 200 {
					break
				}
				prefix := "file"
				if e.IsDir() {
					prefix = "dir "
				}
				lines = append(lines, fmt.Sprintf("%s %s", prefix, e.Name()))
			}
			if len(lines) == 0 {
				return ok("(empty)")
			}
			return ok(strings.Join(lines, "\n"))
		},
	}
}

func ReadFile() tool.Definition {
	type input struct {
		Path   string `json:"path"`
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
	}
	return tool.Definition{
		Name: "read_file", Description: "Read a UTF-8 text file relative to the workspace root. Large files can be read in chunks via offset and limit.",
		InputSchema: tool.ObjectSchema(map[string]any{"path": map[string]any{"type": "string"}, "offset": map[string]any{"type": "number"}, "limit": map[string]any{"type": "number"}}, "path"),
		Run: func(raw json.RawMessage, ctx tool.Context) tool.Result {
			var in input
			if err := json.Unmarshal(raw, &in); err != nil || in.Path == "" {
				return tool.Result{OK: false, Output: "path is required"}
			}
			target, err := workspace.ResolveToolPath(ctx, in.Path, "read")
			if err != nil {
				return fail(err)
			}
			data, err := os.ReadFile(target)
			if err != nil {
				return fail(err)
			}
			content := string(data)
			if in.Offset < 0 {
				in.Offset = 0
			}
			limit := in.Limit
			if limit <= 0 {
				limit = 8000
			}
			if limit > 20000 {
				limit = 20000
			}
			end := in.Offset + limit
			if end > len(content) {
				end = len(content)
			}
			if in.Offset > len(content) {
				in.Offset = len(content)
			}
			chunk := content[in.Offset:end]
			truncated := "TRUNCATED: no"
			if end < len(content) {
				truncated = fmt.Sprintf("TRUNCATED: yes - call read_file again with offset %d", end)
			}
			header := fmt.Sprintf("FILE: %s\nOFFSET: %d\nEND: %d\nTOTAL_CHARS: %d\n%s\n\n", in.Path, in.Offset, end, len(content), truncated)
			return ok(header + chunk)
		},
	}
}

func WriteFile() tool.Definition {
	return fileContentTool("write_file", "Write a UTF-8 text file relative to the workspace root.", func(in fileContentInput, ctx tool.Context) tool.Result {
		target, err := workspace.ResolveToolPath(ctx, in.Path, "write")
		if err != nil {
			return fail(err)
		}
		return applyReviewedFileChange(ctx, in.Path, target, in.Content)
	})
}

func ModifyFile() tool.Definition {
	return fileContentTool("modify_file", "Replace a file with reviewed content so the user can approve the diff first.", func(in fileContentInput, ctx tool.Context) tool.Result {
		target, err := workspace.ResolveToolPath(ctx, in.Path, "write")
		if err != nil {
			return fail(err)
		}
		return applyReviewedFileChange(ctx, in.Path, target, in.Content)
	})
}

type fileContentInput struct {
	Path    string
	Content string
}

func fileContentTool(name, description string, run func(fileContentInput, tool.Context) tool.Result) tool.Definition {
	return tool.Definition{
		Name: name, Description: description,
		InputSchema: tool.ObjectSchema(map[string]any{"path": map[string]any{"type": "string"}, "content": map[string]any{"type": "string"}}, "path", "content"),
		Run: func(raw json.RawMessage, ctx tool.Context) tool.Result {
			var obj map[string]any
			if err := json.Unmarshal(raw, &obj); err != nil {
				return fail(err)
			}
			in := fileContentInput{}
			in.Path, _ = obj["path"].(string)
			in.Content, _ = obj["content"].(string)
			if in.Path == "" {
				return tool.Result{OK: false, Output: "path is required"}
			}
			return run(in, ctx)
		},
	}
}

func EditFile() tool.Definition {
	type input struct {
		Path       string `json:"path"`
		Search     string `json:"search"`
		Replace    string `json:"replace"`
		ReplaceAll bool   `json:"replaceAll"`
	}
	return tool.Definition{
		Name: "edit_file", Description: "Edit a text file by replacing exact text.",
		InputSchema: tool.ObjectSchema(map[string]any{"path": map[string]any{"type": "string"}, "search": map[string]any{"type": "string"}, "replace": map[string]any{"type": "string"}, "replaceAll": map[string]any{"type": "boolean"}}, "path", "search", "replace"),
		Run: func(raw json.RawMessage, ctx tool.Context) tool.Result {
			var in input
			if err := json.Unmarshal(raw, &in); err != nil {
				return fail(err)
			}
			target, err := workspace.ResolveToolPath(ctx, in.Path, "write")
			if err != nil {
				return fail(err)
			}
			data, err := os.ReadFile(target)
			if err != nil {
				return fail(err)
			}
			original := string(data)
			if !strings.Contains(original, in.Search) {
				return tool.Result{OK: false, Output: "Text not found in " + in.Path}
			}
			next := strings.Replace(original, in.Search, in.Replace, 1)
			if in.ReplaceAll {
				next = strings.ReplaceAll(original, in.Search, in.Replace)
			}
			return applyReviewedFileChange(ctx, in.Path, target, next)
		},
	}
}

func PatchFile() tool.Definition {
	type replacement struct {
		Search     string `json:"search"`
		Replace    string `json:"replace"`
		ReplaceAll bool   `json:"replaceAll"`
	}
	type input struct {
		Path         string        `json:"path"`
		Replacements []replacement `json:"replacements"`
	}
	return tool.Definition{
		Name: "patch_file", Description: "Apply multiple exact-text replacements to one file in a single operation.",
		InputSchema: tool.ObjectSchema(map[string]any{"path": map[string]any{"type": "string"}, "replacements": map[string]any{"type": "array"}}, "path", "replacements"),
		Run: func(raw json.RawMessage, ctx tool.Context) tool.Result {
			var in input
			if err := json.Unmarshal(raw, &in); err != nil {
				return fail(err)
			}
			target, err := workspace.ResolveToolPath(ctx, in.Path, "write")
			if err != nil {
				return fail(err)
			}
			data, err := os.ReadFile(target)
			if err != nil {
				return fail(err)
			}
			content := string(data)
			for i, r := range in.Replacements {
				if !strings.Contains(content, r.Search) {
					return tool.Result{OK: false, Output: fmt.Sprintf("Replacement %d not found in %s", i+1, in.Path)}
				}
				if r.ReplaceAll {
					content = strings.ReplaceAll(content, r.Search, r.Replace)
				} else {
					content = strings.Replace(content, r.Search, r.Replace, 1)
				}
			}
			res := applyReviewedFileChange(ctx, in.Path, target, content)
			if !res.OK {
				return res
			}
			res.Output = fmt.Sprintf("Patched %s with %d replacement(s)", in.Path, len(in.Replacements))
			return res
		},
	}
}

func GrepFiles() tool.Definition {
	type input struct{ Pattern, Path string }
	return tool.Definition{
		Name: "grep_files", Description: "Search for text in files using ripgrep.",
		InputSchema: tool.ObjectSchema(map[string]any{"pattern": map[string]any{"type": "string"}, "path": map[string]any{"type": "string"}}, "pattern"),
		Run: func(raw json.RawMessage, ctx tool.Context) tool.Result {
			var obj map[string]any
			if err := json.Unmarshal(raw, &obj); err != nil {
				return fail(err)
			}
			pattern, _ := obj["pattern"].(string)
			pathArg, _ := obj["path"].(string)
			if pattern == "" {
				return tool.Result{OK: false, Output: "pattern is required"}
			}
			target := "."
			if pathArg != "" {
				var err error
				target, err = workspace.ResolveToolPath(ctx, pathArg, "search")
				if err != nil {
					return fail(err)
				}
			}
			cmd := exec.Command("rg", "-n", "--no-heading", pattern, target)
			cmd.Dir = ctx.CWD
			out, err := cmd.CombinedOutput()
			text := strings.TrimSpace(string(out))
			if err != nil && text == "" {
				return ok("(no matches)")
			}
			if text == "" {
				text = "(no matches)"
			}
			return ok(text)
		},
	}
}

func valueOr(v, fallback string) string {
	if strings.TrimSpace(v) == "" {
		return fallback
	}
	return v
}

func fail(err error) tool.Result   { return tool.Result{OK: false, Output: err.Error()} }
func ok(output string) tool.Result { return tool.Result{OK: true, Output: output} }

func relOrBase(path string) string {
	if base := filepath.Base(path); base != "." {
		return base
	}
	return path
}
