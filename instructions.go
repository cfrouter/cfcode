package main

import (
	"os"
	"path/filepath"
	"strings"
)

// maxProjectInstructionBytes membatasi ukuran tiap file aturan proyek supaya
// system prompt tidak membengkak (AGENTS.md raksasa dipotong, bukan diabaikan).
const maxProjectInstructionBytes = 16 << 10

// projectInstructions membaca aturan proyek dari root workspace: AGENTS.md
// (standar industri) lalu CFCODE.md (nama khusus cfcode). Keduanya opsional.
// File di luar root workspace tidak pernah dibaca (symlink keluar ditolak).
func projectInstructions(workspace string) string {
	workspace = strings.TrimSpace(workspace)
	if workspace == "" {
		return ""
	}
	root, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		root = workspace
	}
	var blocks []string
	for _, name := range []string{"AGENTS.md", "CFCODE.md"} {
		p := filepath.Join(root, name)
		if !withinRoot(root, p) {
			continue
		}
		info, err := os.Stat(p)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			continue
		}
		if info.Size() > maxProjectInstructionBytes {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		// File aturan biasanya teks; tolak yang mengandung NUL (biner).
		if strings.IndexByte(string(b), 0) >= 0 {
			continue
		}
		block := strings.TrimRight(string(b), "\r\n")
		if strings.TrimSpace(block) == "" {
			continue
		}
		blocks = append(blocks, "### "+name+"\n"+block)
	}
	if len(blocks) == 0 {
		return ""
	}
	return strings.Join(blocks, "\n\n")
}
