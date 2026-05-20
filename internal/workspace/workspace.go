package workspace

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/kirito/minicode-go/internal/tool"
)

// ResolveToolPath 把模型传入的相对路径解析到工作区内，并在越界时进入权限审批。
func ResolveToolPath(ctx tool.Context, targetPath string, intent string) (string, error) {
	if strings.TrimSpace(targetPath) == "" {
		targetPath = "."
	}
	resolved, err := filepath.Abs(filepath.Join(ctx.CWD, targetPath))
	if err != nil {
		return "", err
	}
	if ctx.Permission != nil {
		if err := ctx.Permission.EnsurePath(resolved, intent); err != nil {
			return "", err
		}
		return resolved, nil
	}
	root, _ := filepath.Abs(ctx.CWD)
	rel, err := filepath.Rel(root, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("Path escapes workspace: %s", targetPath)
	}
	return resolved, nil
}
