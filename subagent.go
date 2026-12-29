package main

// Subagent: tool `subagent` yang menjalankan agent cfcode kedua dengan konteks
// terisolasi (percakapan baru, tanpa riwayat percakapan induk). Dipakai untuk
// memecah tugas: scout/planner/reviewer read-only, worker boleh mengubah file.
//
// Mode "Ultracode" (seperti Step-Code): saklar sesi yang menambahkan panduan
// orkestrasi multi-agent ke system prompt. Bisa dinyalakan lewat
// /ultracode on|off|status|help atau sekali pakai dengan awalan "ultracode: ".

import (
	"context"
	"strconv"
	"strings"
	"sync/atomic"
)

// ---- konteks run (cfg/approve/emit) untuk tool yang butuh menjalankan agent ----

type runCtxKey struct{}

type runCtx struct {
	cfg        Config
	approve    Approver
	emit       Emitter
	recordFile func(fileUndoSnapshot)
}

func withRunCtx(ctx context.Context, rc runCtx) context.Context {
	return context.WithValue(ctx, runCtxKey{}, rc)
}

func runCtxFrom(ctx context.Context) (runCtx, bool) {
	rc, ok := ctx.Value(runCtxKey{}).(runCtx)
	return rc, ok
}

// ---- kedalaman subagent ----

type subDepthKey struct{}

const maxSubagentDepth = 1

func withSubagentDepth(ctx context.Context, d int) context.Context {
	return context.WithValue(ctx, subDepthKey{}, d)
}

func subagentDepth(ctx context.Context) int {
	if v, ok := ctx.Value(subDepthKey{}).(int); ok {
		return v
	}
	return 0
}

// keepSystemPromptKey: subagent sudah menyiapkan system prompt sendiri; runAgent
// tidak boleh menimpanya dengan systemPrompt standar.
type keepSystemPromptKey struct{}

func withKeepSystemPrompt(ctx context.Context) context.Context {
	return context.WithValue(ctx, keepSystemPromptKey{}, true)
}

func keepSystemPrompt(ctx context.Context) bool {
	if v, ok := ctx.Value(keepSystemPromptKey{}).(bool); ok {
		return v
	}
	return false
}

// readOnlyOnlyKey: subagent scout/planner/reviewer hanya boleh memakai tool baca.
type readOnlyOnlyKey struct{}

func withReadOnlyOnly(ctx context.Context, v bool) context.Context {
	return context.WithValue(ctx, readOnlyOnlyKey{}, v)
}

func readOnlyOnly(ctx context.Context) bool {
	if v, ok := ctx.Value(readOnlyOnlyKey{}).(bool); ok {
		return v
	}
	return false
}

// subagentPosKey: posisi panggilan subagent dalam satu jawaban (untuk label
// unik ketika beberapa subagent dari jenis yang sama berjalan paralel).
type subagentPosKey struct{}

func withSubagentPos(ctx context.Context, pos int) context.Context {
	return context.WithValue(ctx, subagentPosKey{}, pos)
}

func subagentPos(ctx context.Context) int {
	if v, ok := ctx.Value(subagentPosKey{}).(int); ok {
		return v
	}
	return 0
}

// ---- mode Ultracode ----

var ultracodeMode atomic.Bool

func setUltracodeMode(v bool) { ultracodeMode.Store(v) }
func ultracodeEnabled() bool  { return ultracodeMode.Load() }

const ultracodePrompt = `## ULTRACODE AKTIF (orkestrasi multi-agent)
Kamu mengoordinasikan beberapa subagent dengan konteks terisolasi. Gunakan tool "subagent" untuk memecah tugas:
- Panggil beberapa tool "subagent" sekaligus dalam satu jawaban bila pekerjaannya bisa berjalan paralel (mis. satu scout per area kode, atau beberapa reviewer untuk sudut berbeda).
- Jenis subagent: "scout" (telusuri kode, read-only), "planner" (susun rencana, read-only), "worker" (boleh mengubah file), "reviewer" (periksa hasil, read-only).
- Tiap subagent TIDAK melihat percakapan ini: beri prompt lengkap dan mandiri (tujuan, path, batasan, format output yang diinginkan).
- Setelah subagent selesai, baca hasilnya, cek sendiri bila perlu, lalu gabungkan menjadi jawaban/aksi akhir.
- Jangan mendelegasikan hal sepele atau yang bisa kamu jawab langsung dari konteks yang sudah ada.`

// subagentKinds: jenis subagent yang dikenal + apakah read-only.
type subagentKind struct {
	Name        string
	ReadOnly    bool
	Description string
}

var subagentKinds = []subagentKind{
	{"scout", true, "Telusuri kode dan rangkum temuannya (read-only)."},
	{"planner", true, "Susun rencana langkah yang konkret (read-only)."},
	{"worker", false, "Kerjakan perubahan file sesuai instruksi."},
	{"reviewer", true, "Tinjau perubahan/kode, cari bug dan risiko (read-only)."},
}

func findSubagentKind(name string) (subagentKind, bool) {
	for _, k := range subagentKinds {
		if k.Name == name {
			return k, true
		}
	}
	return subagentKind{}, false
}

// toolSubagent menjalankan satu subagent cfcode terisolasi dan mengembalikan
// jawaban akhirnya sebagai output tool. Event subagent mengalir ke UI sebagai
// blok "subagent:<jenis>" (field backend).
func toolSubagent(ctx context.Context, args map[string]any) string {
	rc, ok := runCtxFrom(ctx)
	if !ok {
		return "error: subagent hanya bisa dipanggil dari dalam agent run"
	}
	depth := subagentDepth(ctx)
	if depth >= maxSubagentDepth {
		return "error: batas kedalaman subagent tercapai — subagent tidak boleh memanggil subagent lagi"
	}
	prompt := strings.TrimSpace(argString(args, "prompt"))
	if prompt == "" {
		return "error: argumen prompt wajib diisi"
	}
	kindName := strings.ToLower(strings.TrimSpace(argString(args, "type")))
	if kindName == "" {
		kindName = "scout"
	}
	kind, ok := findSubagentKind(kindName)
	if !ok {
		return "error: jenis subagent tidak dikenal: " + kindName + " (pilih: scout, planner, worker, reviewer)"
	}
	cfg := rc.cfg
	if m := strings.TrimSpace(argString(args, "model")); m != "" {
		cfg.Model = m
	}
	label := "subagent:" + kind.Name
	if pos := subagentPos(ctx); pos > 0 {
		label += "#" + strconv.Itoa(pos+1)
	}

	subEmit := func(k string, data map[string]any) {
		if rc.emit == nil {
			return
		}
		if data == nil {
			data = map[string]any{}
		}
		data["backend"] = label
		rc.emit(k, data)
	}

	subApprove := func(name string, a map[string]any) (bool, string) {
		if kind.ReadOnly && !isReadOnlyTool(name) {
			return false, "subagent " + kind.Name + " hanya boleh memakai tool baca"
		}
		if rc.approve == nil {
			return false, "tidak ada approver untuk subagent"
		}
		return rc.approve(name, a)
	}

	subCtx := withKeepSystemPrompt(withSubagentDepth(ctx, depth+1))
	if kind.ReadOnly {
		subCtx = withReadOnlyOnly(subCtx, true)
	}
	msgs := []Message{
		{Role: "system", Content: subagentSystemPrompt(cfg, kind)},
		{Role: "user", Content: prompt},
	}
	subEmit("sub_start", map[string]any{"name": label, "kind": kind.Name, "backend": label})
	text, stats, err := runAgent(subCtx, cfg, &msgs, subApprove, subEmit)
	// File yang diubah subagent (worker) ikut masuk checkpoint induk supaya
	// /undo bisa memulihkannya.
	if rc.recordFile != nil {
		for _, snap := range stats.ChangedFiles {
			rc.recordFile(snap)
		}
	}
	if err != nil {
		msg := err.Error()
		if strings.TrimSpace(text) != "" {
			msg = strings.TrimSpace(text) + "\n\nerror: " + err.Error()
		}
		subEmit("sub_end", map[string]any{"name": label, "error": err.Error(), "chars": len(text), "backend": label})
		return "error: subagent " + kind.Name + " gagal: " + msg
	}
	subEmit("sub_end", map[string]any{"name": label, "chars": len(text), "backend": label})
	if strings.TrimSpace(text) == "" {
		return "(subagent " + kind.Name + " tidak mengembalikan jawaban)"
	}
	return text + "\n\n[subagent " + kind.Name + ": " + strconv.Itoa(stats.Turns) + " turn]"
}

func subagentSystemPrompt(cfg Config, kind subagentKind) string {
	var b strings.Builder
	b.WriteString("Kamu adalah subagent cfcode (jenis: " + kind.Name + ") yang dijalankan oleh agent utama.\n")
	b.WriteString("Tugas jenis ini: " + kind.Description + "\n")
	if kind.ReadOnly {
		b.WriteString("Kamu HANYA boleh memakai tool baca (read_file, list_dir, grep) — tool yang mengubah file atau menjalankan perintah ditolak.\n")
	}
	b.WriteString("Kamu tidak melihat percakapan induk. Kerjakan prompt yang diberikan lalu balas dengan hasil akhir yang ringkas dan lengkap (temuan, path file, nomor baris bila relevan).\n")
	b.WriteString("Bila ada path yang disebut, gunakan relatif terhadap workspace.\n")
	b.WriteString("\n")
	b.WriteString(systemPrompt(cfg, workspaceRoot()))
	return b.String()
}
