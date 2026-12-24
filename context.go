package main

import (
	"encoding/json"
	"fmt"
	"strings"
)

// estimateTokens: perkiraan kasar jumlah token (1 token ≈ 4 byte teks).
func estimateTokens(msgs []Message) int {
	n := 0
	for _, m := range msgs {
		n += len(m.Content) + len(m.Name) + len(m.ToolCallID)
		for _, tc := range m.ToolCalls {
			n += len(tc.Function.Name) + len(tc.Function.Arguments)
		}
	}
	return n / 4
}

// toolSchemaTokens memperkirakan token skema tool yang ikut dikirim ke model
// (nama + deskripsi + parameter). Dihitung dari JSON skema sebenarnya supaya
// tidak mengarang angka tetap dan tidak memotong jatah token percakapan.
func toolSchemaTokens() int {
	b, err := json.Marshal(toolSchemas())
	if err != nil {
		return 0
	}
	return len(b) / 4
}

// contextTokens = total perkiraan token konteks yang dikirim ke model
// (pesan + system prompt + skema tool). Dipakai meter konteks & ambang compaction.
func contextTokens(msgs []Message) int {
	return estimateTokens(msgs) + toolSchemaTokens()
}

// defaultContextLimit: perkiraan batas token konteks (dapat ditimpa context_limit di config).
const defaultContextLimit = 100000

func configContextLimit(cfg Config) int {
	if cfg.ContextLimit > 0 {
		return cfg.ContextLimit
	}
	// Keep a conservative explicit default; model metadata is resolved by the
	// gateway and may differ per request, so never silently assume its window.
	return defaultContextLimit
}

// compactMessages meringkas pesan lama menjadi satu ringkasan, lalu
// mempertahankan N pesan terakhir supaya percakapan tetap nyambung.
// System prompt tidak pernah ikut diringkas.
func compactMessages(msgs []Message, keepLast int) ([]Message, bool) {
	if len(msgs) == 0 {
		return msgs, false
	}
	var sys []Message
	rest := msgs
	if msgs[0].Role == "system" {
		sys = []Message{msgs[0]}
		rest = msgs[1:]
	}
	if keepLast < 2 {
		keepLast = 2
	}
	if len(rest) <= keepLast {
		return msgs, false
	}
	cut := len(rest) - keepLast
	// Jangan memotong di tengah rangkaian tool call.
	for cut > 0 && rest[cut].Role == "tool" {
		cut--
	}
	if cut <= 0 {
		return msgs, false
	}
	old := rest[:cut]
	// Ringkasan dibangun dari pesan terbaru ke terlama supaya konteks terdekat
	// diutamakan, dan totalnya dibatasi agar compaction tidak pernah memperbesar
	// konteks.
	const maxSummaryBytes = 4000
	var lines []string
	used := 0
	skipped := 0
	header := "[Ringkasan percakapan sebelumnya — diringkas otomatis untuk menghemat konteks]"
	used += len(header) + 1
	addLine := func(s string) bool {
		if used+len(s)+1 > maxSummaryBytes {
			return false
		}
		lines = append(lines, s)
		used += len(s) + 1
		return true
	}
	for i := len(old) - 1; i >= 0; i-- {
		m := old[i]
		t := strings.TrimSpace(strings.ReplaceAll(m.Content, "\n", " "))
		if rs := []rune(t); len(rs) > 240 {
			t = string(rs[:240]) + "…"
		}
		switch m.Role {
		case "user":
			if !addLine("- User: " + t) {
				skipped++
			}
		case "assistant":
			if t != "" {
				if !addLine("- cfcode: " + t) {
					skipped++
				}
			}
			for _, tc := range m.ToolCalls {
				if !addLine("- cfcode memanggil tool " + tc.Function.Name) {
					skipped++
				}
			}
		case "tool":
			if t != "" {
				if !addLine("- hasil tool " + m.Name + ": " + t) {
					skipped++
				}
			}
		}
	}
	// Balik urutan agar tetap kronologis.
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	summaryText := header
	if len(lines) > 0 {
		summaryText += "\n" + strings.Join(lines, "\n")
	}
	if skipped > 0 {
		summaryText += fmt.Sprintf("\n- … (%d baris lama lainnya tidak ditampilkan agar ringkasan lebih pendek)", skipped)
	}
	summary := Message{Role: "user", Content: summaryText}
	out := make([]Message, 0, len(sys)+1+keepLast)
	out = append(out, sys...)
	out = append(out, summary)
	out = append(out, rest[cut:]...)
	return out, true
}

// maybeCompact otomatis meringkas saat perkiraan token (termasuk skema tool)
// >= 80% batas konteks.
func maybeCompact(msgs *[]Message, cfg Config) bool {
	limit := configContextLimit(cfg)
	if contextTokens(*msgs) < limit/10*8 {
		return false
	}
	out, ok := compactMessages(*msgs, 8)
	if !ok {
		return false
	}
	// Jangan pernah mengganti dengan hasil yang lebih besar daripada aslinya.
	if contextTokens(out) >= contextTokens(*msgs) {
		return false
	}
	*msgs = out
	return true
}

func formatContextNote(msgs []Message, cfg Config) string {
	return fmt.Sprintf("%d pesan · ~%d/%d token", len(msgs), contextTokens(msgs), configContextLimit(cfg))
}

// summaryPrefix = awal pesan ringkasan hasil auto-compaction (bukan pesan user asli).
const summaryPrefix = "[Ringkasan percakapan sebelumnya"

// isCompactionSummary: apakah pesan ini hasil ringkasan otomatis, bukan pesan user.
func isCompactionSummary(s string) bool {
	return strings.HasPrefix(strings.TrimSpace(s), summaryPrefix)
}

// sessionTitleFrom membuat judul sesi dari pesan user (maks 70 rune), melewati
// pesan ringkasan hasil compaction.
func sessionTitleFrom(s string) string {
	if isCompactionSummary(s) {
		return ""
	}
	t := strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if rs := []rune(t); len(rs) > 70 {
		t = string(rs[:70]) + "…"
	}
	return t
}

// contextBreakdown: perkiraan pembagian token konteks (system / tools / pesan),
// ditampilkan di dialog konteks. system + tools + chat == contextTokens.
func contextBreakdown(msgs []Message) (systemTokens, toolsTokens, messageTokens int) {
	toolsTokens = toolSchemaTokens()
	sysBytes := 0
	for _, m := range msgs {
		if m.Role == "system" {
			sysBytes += len(m.Content)
		}
	}
	systemTokens = sysBytes / 4
	// Dihitung dari sisa supaya invariant system + chat == estimateTokens selalu
	// terpenuhi (estimateTokens membagi total byte sekaligus, bukan per pesan).
	messageTokens = estimateTokens(msgs) - systemTokens
	if messageTokens < 0 {
		messageTokens = 0
	}
	return
}

// contextEvent membentuk payload event `context` (dipakai UI meter konteks).
func contextEvent(msgs []Message, cfg Config) map[string]any {
	sys, toolsT, msgT := contextBreakdown(msgs)
	return map[string]any{
		"tokens":   contextTokens(msgs),
		"limit":    configContextLimit(cfg),
		"messages": len(msgs),
		"system":   sys,
		"tools":    toolsT,
		"chat":     msgT,
	}
}
