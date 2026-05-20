package ui

import "testing"

func TestParseToolShortcut(t *testing.T) {
	tests := []struct {
		input string
		tool  string
	}{
		{"/ls internal", "list_files"},
		{"/grep foo::internal", "grep_files"},
		{"/read README.md", "read_file"},
		{"/write a.txt::hello", "write_file"},
		{"/modify a.txt::hello", "modify_file"},
		{"/edit a.txt::old::new", "edit_file"},
		{"/patch a.txt::old::new::x::y", "patch_file"},
		{"/cmd go test ./...", "run_command"},
	}
	for _, tt := range tests {
		tool, _, ok := parseToolShortcut(tt.input)
		if !ok || tool != tt.tool {
			t.Fatalf("parse %q = %q %v, want %q", tt.input, tool, ok, tt.tool)
		}
	}
}
