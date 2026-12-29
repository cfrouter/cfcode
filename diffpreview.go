package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	diffMaxFileBytes = 512 << 10
	diffMaxLines     = 400
	diffContextLines = 3
)

// approvalDiff membuat pratinjau unified diff untuk write_file/edit_file supaya
// user bisa meninjau perubahan sebelum memberi izin. String kosong = tidak ada
// pratinjau (tool lain, file terlalu besar, biner, atau argumen tidak valid).
func approvalDiff(name string, args map[string]any) string {
	var oldText, newText string
	switch name {
	case "write_file":
		p, err := resolvePath(argString(args, "path"))
		if err != nil {
			return ""
		}
		content, ok := args["content"].(string)
		if !ok {
			return ""
		}
		newText = content
		oldText = readTextForDiff(p)
	case "edit_file":
		p, err := resolvePath(argString(args, "path"))
		if err != nil {
			return ""
		}
		old := readTextForDiff(p)
		oldS := argString(args, "old_string")
		newS, ok := args["new_string"].(string)
		if oldS == "" || !ok {
			return ""
		}
		count := strings.Count(old, oldS)
		if count == 0 {
			return ""
		}
		if count > 1 && !argBool(args, "replace_all") {
			// Tool akan menolak (ambigu) — tak perlu pratinjau.
			return ""
		}
		if argBool(args, "replace_all") {
			newText = strings.ReplaceAll(old, oldS, newS)
		} else {
			newText = strings.Replace(old, oldS, newS, 1)
		}
		oldText = old
	default:
		return ""
	}

	name2 := displayPathForDiff(name, args)
	return unifiedDiff(oldText, newText, name2)
}

func displayPathForDiff(name string, args map[string]any) string {
	p, err := resolvePath(argString(args, "path"))
	if err != nil {
		return argString(args, "path")
	}
	if rel, err := filepath.Rel(workspaceRoot(), p); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(rel)
	}
	return p
}

// readTextForDiff membaca file apa adanya untuk keperluan pratinjau; "" bila
// tidak ada / bukan file biasa / terlalu besar / biner.
func readTextForDiff(p string) string {
	info, err := os.Stat(p)
	if err != nil || !info.Mode().IsRegular() || info.Size() > diffMaxFileBytes {
		return ""
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	if strings.IndexByte(string(b), 0) >= 0 {
		return ""
	}
	return string(b)
}

// unifiedDiff menghasilkan satu hunk (perubahan write_file/edit_file selalu
// berupa satu blok kontigu setelah baris sama di depan/belakang dipangkas).
func unifiedDiff(oldText, newText, label string) string {
	if oldText == newText {
		return ""
	}
	oldLines := splitDiffLines(oldText)
	newLines := splitDiffLines(newText)

	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(oldLines)-prefix && suffix < len(newLines)-prefix &&
		oldLines[len(oldLines)-1-suffix] == newLines[len(newLines)-1-suffix] {
		suffix++
	}

	ctxStart := prefix - diffContextLines
	if ctxStart < 0 {
		ctxStart = 0
	}
	oldEnd := len(oldLines) - suffix
	newEnd := len(newLines) - suffix
	oldStop := oldEnd + diffContextLines
	if oldStop > len(oldLines) {
		oldStop = len(oldLines)
	}
	newStop := newEnd + diffContextLines
	if newStop > len(newLines) {
		newStop = len(newLines)
	}

	var b strings.Builder
	if label != "" {
		fmt.Fprintf(&b, "--- %s\n+++ %s\n", label, label)
	}
	fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", ctxStart+1, oldStop-ctxStart, ctxStart+1, newStop-ctxStart)

	lines := 0
	truncated := false
	write := func(prefix string, s string) {
		if lines >= diffMaxLines {
			truncated = true
			return
		}
		b.WriteString(prefix)
		b.WriteString(s)
		b.WriteByte('\n')
		lines++
	}
	for i := ctxStart; i < prefix; i++ {
		write(" ", oldLines[i])
	}
	for i := prefix; i < oldEnd; i++ {
		write("-", oldLines[i])
	}
	for i := prefix; i < newEnd; i++ {
		write("+", newLines[i])
	}
	for i := oldEnd; i < oldStop; i++ {
		write(" ", oldLines[i])
	}
	if truncated {
		b.WriteString("… (pratinjau dipotong; perubahan lebih panjang)\n")
	}
	return b.String()
}

// splitDiffLines memecah teks jadi baris tanpa '\n' di ujung; teks kosong = 0
// baris, dan newline di akhir tidak menghasilkan baris kosong palsu.
func splitDiffLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.TrimSuffix(s, "\n")
	return strings.Split(s, "\n")
}
