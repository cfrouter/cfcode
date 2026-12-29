package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
)

var stdin = bufio.NewReader(os.Stdin)

func isTTY(f *os.File) bool {
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

func useColor() bool {
	return os.Getenv("NO_COLOR") == "" && isTTY(os.Stdout)
}

func paint(code, s string) string {
	if !useColor() {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func cyan(s string) string   { return paint("36", s) }
func green(s string) string  { return paint("32", s) }
func yellow(s string) string { return paint("33", s) }
func dim(s string) string    { return paint("2", s) }
func bold(s string) string   { return paint("1", s) }

func readLine() (string, error) {
	line, err := stdin.ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

type lineResult struct {
	line string
	err  error
}

var (
	lineReaderOnce sync.Once
	lineReaderCh   = make(chan lineResult, 1)
	// lineReaderErr menyimpan error terminal (mis. io.EOF) dari pembaca stdin
	// supaya readLineCtx berikutnya tidak menggantung setelah goroutine berhenti.
	lineReaderMu  sync.Mutex
	lineReaderErr error
)

// startLineReader membaca stdin di goroutine terpisah supaya pembacaan bisa
// dibatalkan lewat ctx (Ctrl+C saat prompt approval) tanpa kehilangan baris
// yang nanti diketik (tetap dikirim ke pembaca berikutnya).
func startLineReader() {
	lineReaderOnce.Do(func() {
		go func() {
			for {
				line, err := readLine()
				if err != nil {
					lineReaderMu.Lock()
					lineReaderErr = err
					lineReaderMu.Unlock()
				}
				lineReaderCh <- lineResult{line, err}
				if err != nil {
					return
				}
			}
		}()
	})
}

func readLineCtx(ctx context.Context) (string, error) {
	startLineReader()
	lineReaderMu.Lock()
	doneErr := lineReaderErr
	lineReaderMu.Unlock()
	select {
	case r := <-lineReaderCh:
		return r.line, r.err
	default:
	}
	// Pembaca sudah berhenti (EOF/error): jangan blokir selamanya.
	if doneErr != nil {
		select {
		case r := <-lineReaderCh:
			return r.line, r.err
		default:
			return "", doneErr
		}
	}
	select {
	case r := <-lineReaderCh:
		return r.line, r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// makeApprover builds a CLI approver that asks the user for mutating tools.
// Prompt bisa diinterupsi ctx (Ctrl+C) → tool ditolak.
func makeApprover(ctx context.Context) Approver {
	return func(name string, args map[string]any) (bool, string) {
		fmt.Printf("\n%s %s\n%s\n", yellow("?"), bold(sanitizeTerm(name)), sanitizeTerm(describeArgs(name, args)))
		fmt.Print(yellow("  izinkan? [y]a / [n]o / [a]lways: "))
		ans, err := readLineCtx(ctx)
		if err != nil {
			if ctx.Err() != nil {
				fmt.Println()
				return false, "dibatalkan"
			}
			return false, "stdin habis"
		}
		switch strings.ToLower(strings.TrimSpace(ans)) {
		case "y", "ya", "yes":
			return true, ""
		case "a", "always", "selalu":
			return true, "always"
		default:
			return false, "user menolak lewat prompt"
		}
	}
}

func makeEmitterCLI(stdout io.Writer, stderr io.Writer, showUsage bool) Emitter {
	var mu sync.Mutex // subagent paralel bisa emit bersamaan
	return func(kind string, data map[string]any) {
		mu.Lock()
		defer mu.Unlock()
		switch kind {
		case "delta":
			fmt.Fprint(stdout, sanitizeTermKeepNewlines(fmt.Sprint(data["text"])))
		case "tool_start":
			fmt.Fprintf(stderr, "\n%s %s %s\n", dim("⚙"), bold(sanitizeTerm(fmt.Sprint(data["name"]))), dim(sanitizeTerm(fmt.Sprint(data["args"]))))
		case "tool_result":
			out := sanitizeTermKeepNewlines(fmt.Sprint(data["output"]))
			lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
			for _, l := range lines {
				fmt.Fprintf(stderr, "%s %s\n", dim(" │"), dim(l))
			}
		case "tool_denied":
			fmt.Fprintf(stderr, "%s %s\n", yellow("✗ ditolak:"), sanitizeTerm(fmt.Sprint(data["name"])))
		case "warn":
			fmt.Fprintf(stderr, "\n%s %s\n", yellow("peringatan:"), sanitizeTerm(fmt.Sprint(data["message"])))
		case "error":
			fmt.Fprintf(stderr, "\n%s %s\n", yellow("error:"), sanitizeTerm(fmt.Sprint(data["message"])))
		case "usage":
			if showUsage {
				line := fmt.Sprintf("token: %v in / %v out (%v total), %v turn",
					data["prompt"], data["completion"], data["total"], data["turns"])
				if cr, ok := data["cache_read"].(int); ok && cr > 0 {
					if pr, ok2 := data["prompt"].(int); ok2 && pr > 0 {
						line += fmt.Sprintf(" · cache hit %.0f%% (%d tok)", float64(cr)*100/float64(pr), cr)
					}
				}
				if dm, ok := data["decode_ms"].(int64); ok && dm > 0 {
					if dt, ok2 := data["decode_tokens"].(int); ok2 && dt > 0 {
						line += fmt.Sprintf(" · %.1f tok/s", float64(dt)/(float64(dm)/1000))
					}
				}
				fmt.Fprintf(stderr, "\n%s\n", dim(line))
			}
		case "done":
			fmt.Fprint(stdout, "\n")
		}
	}
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]|\x1b\][^\x07]*\x07|[\x00-\x08\x0b-\x1f\x7f]`)

// sanitizeTerm membuang escape ANSI/karakter kontrol (termasuk bidi/zero-width)
// dari teks yang berasal dari model atau isi file.
func sanitizeTerm(s string) string {
	s = ansiRe.ReplaceAllString(s, "")
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 0x200B && r <= 0x200F, r >= 0x202A && r <= 0x202E, r >= 0x2066 && r <= 0x2069, r == 0xFEFF:
			return -1
		}
		return r
	}, s)
}

// sanitizeTermKeepNewlines: buang escape tetapi pertahankan baris baru/tab.
func sanitizeTermKeepNewlines(s string) string {
	var b strings.Builder
	for _, line := range strings.Split(s, "\n") {
		b.WriteString(sanitizeTerm(line))
		b.WriteByte('\n')
	}
	out := b.String()
	return strings.TrimSuffix(out, "\n")
}

func replHelp() {
	fmt.Print(`Perintah:
  /help            tampilkan bantuan ini
  /new             mulai percakapan baru
  /model           lihat model aktif
  /model <id>      ganti model
  /models [filter] daftar model dari CFrouter
  /approve         lihat status auto-approve
  /approve on|off  aktif/matikan auto-approve tool yang mengubah file
  /compact         ringkas percakapan lama untuk hemat konteks
  /context         info pemakaian konteks (perkiraan token)
  /session         path sesi terakhir
  /ultracode on|off|status  orkestrasi multi-agent (subagent paralel)
  /checkpoints     daftar checkpoint sesi
  /undo [id] [files]  pulihkan percakapan (dan file) ke checkpoint
  /exit            keluar
Selain itu: tulis permintaan coding, Enter untuk kirim.
`)
}

// loadSessionByName membaca file sesi dari ~/.cfcode/sessions (nama atau prefix).
func loadSessionByName(name string) ([]Message, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, "", fmt.Errorf("nama sesi kosong")
	}
	dir, err := sessionDir()
	if err != nil {
		return nil, "", err
	}
	requested := name
	full := filepath.Join(dir, filepath.Base(requested))
	if !strings.HasSuffix(requested, ".json") {
		// Coba cocokkan awalan (mis. session-20261222-0312) tanpa
		// menambahkan .json sebelum pencocokan prefix.
		entries, rerr := os.ReadDir(dir)
		if rerr != nil {
			return nil, "", rerr
		}
		var matches []string
		for _, e := range entries {
			if !e.IsDir() && strings.HasPrefix(e.Name(), requested) && strings.HasSuffix(e.Name(), ".json") {
				matches = append(matches, e.Name())
			}
		}
		sort.Strings(matches)
		switch len(matches) {
		case 0:
			return nil, "", fmt.Errorf("sesi tidak ditemukan: %s", requested)
		case 1:
			full = filepath.Join(dir, matches[0])
		default:
			return nil, "", fmt.Errorf("prefix sesi ambigu %q (%d kandidat): %s", requested, len(matches), strings.Join(matches, ", "))
		}
	}
	info, err := os.Lstat(full)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 32<<20 {
		return nil, "", fmt.Errorf("sesi tidak valid: %s", full)
	}
	b, err := os.ReadFile(full)
	if err != nil {
		return nil, "", err
	}
	var msgs []Message
	if err := json.Unmarshal(b, &msgs); err != nil {
		return nil, "", fmt.Errorf("sesi rusak: %v", err)
	}
	return msgs, full, nil
}

func runREPL(cfg Config, resume string) error {
	fmt.Printf("%s %s  %s\n", bold(cyan("cfcode")), Version, dim("workspace: "+mustCwd()))
	fmt.Printf("%s\n", dim(fmt.Sprintf("model: %s  base: %s  auto-approve: %v", cfg.Model, cfg.BaseURL, cfg.AutoApprove)))
	fmt.Printf("%s\n\n", dim("ketik /help untuk bantuan, /exit untuk keluar"))
	var msgs []Message
	lastSession := ""
	if strings.TrimSpace(resume) != "" {
		loaded, p, err := loadSessionByName(resume)
		if err != nil {
			return err
		}
		msgs = loaded
		lastSession = p
		fmt.Printf("%s\n", dim(fmt.Sprintf("melanjutkan sesi %s (%d pesan)", filepath.Base(p), len(msgs))))
		for _, m := range msgs {
			if m.Role == "user" && strings.TrimSpace(m.Content) != "" {
				t := strings.TrimSpace(strings.ReplaceAll(m.Content, "\n", " "))
				if rs := []rune(t); len(rs) > 70 {
					t = string(rs[:70]) + "…"
				}
				fmt.Printf("%s\n", dim("  judul: "+t))
				break
			}
		}
	}
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt)
	defer signal.Stop(sigCh)
	drainSig := func() {
		for {
			select {
			case <-sigCh:
			default:
				return
			}
		}
	}
	for {
		fmt.Print(bold(cyan("› ")))
		line, err := readLineCtx(context.Background())
		if err == io.EOF {
			fmt.Println()
			return nil
		}
		if err != nil {
			return err
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "/") {
			parts := strings.Fields(line)
			switch parts[0] {
			case "/exit", "/quit":
				return nil
			case "/help":
				replHelp()
			case "/new":
				msgs = nil
				lastSession = ""
				fmt.Println(dim("percakapan baru."))
			case "/compact":
				if out, ok := compactMessages(msgs, 8); ok {
					msgs = out
					fmt.Println(dim("percakapan diringkas: " + formatContextNote(msgs, cfg)))
				} else {
					fmt.Println(dim("belum ada cukup pesan untuk diringkas."))
				}
			case "/context":
				fmt.Println(formatContextNote(msgs, cfg))
			case "/model":
				if len(parts) > 1 {
					cfg.Model = parts[1]
					if fileCfg, err := loadFileConfig(); err == nil {
						fileCfg.Model = cfg.Model
						if err := saveConfig(fileCfg); err != nil {
							fmt.Println(yellow("gagal menyimpan model: ") + sanitizeTerm(err.Error()))
							continue
						}
					} else {
						fmt.Println(yellow("gagal membaca konfigurasi: ") + sanitizeTerm(err.Error()))
						continue
					}
					fmt.Printf("%s %s\n", green("model →"), cfg.Model)
				} else {
					fmt.Println("model:", cfg.Model)
				}
			case "/models":
				filter := ""
				if len(parts) > 1 {
					filter = strings.ToLower(parts[1])
				}
				ids, err := listModels(cfg)
				if err != nil {
					fmt.Println(yellow("gagal mengambil daftar model: " + sanitizeTerm(err.Error())))
					continue
				}
				for _, id := range ids {
					if filter == "" || strings.Contains(strings.ToLower(id), filter) {
						fmt.Println(" ", sanitizeTerm(id))
					}
				}
			case "/approve":
				if len(parts) > 1 {
					switch strings.ToLower(parts[1]) {
					case "on", "1", "true", "ya":
						cfg.AutoApprove = true
					case "off", "0", "false", "tidak":
						cfg.AutoApprove = false
					}
					if fileCfg, err := loadFileConfig(); err == nil {
						fileCfg.AutoApprove = cfg.AutoApprove
						if err := saveConfig(fileCfg); err != nil {
							fmt.Println(yellow("gagal menyimpan auto-approve: ") + sanitizeTerm(err.Error()))
						}
					} else {
						fmt.Println(yellow("gagal membaca konfigurasi: ") + sanitizeTerm(err.Error()))
					}
				}
				fmt.Println("auto-approve:", cfg.AutoApprove)
			case "/session":
				if lastSession == "" {
					fmt.Println(dim("belum ada sesi tersimpan"))
				} else {
					fmt.Println("sesi:", lastSession)
				}
			case "/ultracode", "/ultraloop":
				arg := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(line, parts[0])))
				switch arg {
				case "on", "1":
					setUltracodeMode(true)
					fmt.Println(green("ultracode aktif") + dim(" — agent boleh memakai subagent paralel (scout/planner/worker/reviewer)"))
				case "off", "0":
					setUltracodeMode(false)
					fmt.Println(dim("ultracode nonaktif"))
				default:
					st := "nonaktif"
					if ultracodeEnabled() {
						st = "aktif"
					}
					fmt.Printf("ultracode: %s\n%s\n", st, dim("pakai: /ultracode on | off | status"))
				}
			case "/checkpoints":
				if lastSession == "" {
					fmt.Println(dim("belum ada checkpoint (belum ada sesi)"))
					continue
				}
				list := loadCheckpoints(filepath.Base(lastSession))
				if len(list) == 0 {
					fmt.Println(dim("belum ada checkpoint untuk sesi ini"))
					continue
				}
				for i, c := range list {
					fmt.Printf("  %d) %s  %s  %s\n", i+1, c.ID, c.At, sanitizeTerm(c.Label))
				}
				fmt.Println(dim("pakai: /undo [id]  atau  /undo [id] files"))
			case "/undo":
				if lastSession == "" {
					fmt.Println(dim("belum ada checkpoint (belum ada sesi)"))
					continue
				}
				id := ""
				withFiles := false
				for _, a := range parts[1:] {
					if a == "files" || a == "--files" {
						withFiles = true
					} else if id == "" {
						id = a
					}
				}
				cp, files, failed, remaining, uerr := applyCheckpointRestore(filepath.Base(lastSession), id, withFiles)
				if uerr != nil {
					fmt.Println(yellow("undo gagal: ") + sanitizeTerm(uerr.Error()))
					continue
				}
				msgs = cp.Msgs
				_ = remaining
				fmt.Println(green("dipulihkan ke checkpoint ") + cp.ID + dim(" · "+cp.Label))
				if len(files) > 0 {
					fmt.Println(dim("file dipulihkan: " + strings.Join(files, ", ")))
				}
				for _, f := range failed {
					fmt.Println(yellow("file gagal dipulihkan: ") + sanitizeTerm(f))
				}
			default:
				if pc, ok := pluginCommands()[strings.TrimPrefix(parts[0], "/")]; ok {
					prompt := pc.Prompt
					if extra := strings.TrimSpace(strings.TrimPrefix(line, parts[0])); extra != "" {
						prompt += "\n\nTambahan dari user: " + extra
					}
					preMsgs := append([]Message(nil), msgs...)
					msgs = append(msgs, Message{Role: "user", Content: prompt})
					emit := makeEmitterCLI(os.Stdout, os.Stderr, true)
					fmt.Println()
					drainSig()
					ctx, cancel := context.WithCancel(context.Background())
					go func() {
						select {
						case <-sigCh:
							cancel()
						case <-ctx.Done():
						}
					}()
					_, st, err := runAgent(ctx, cfg, &msgs, makeApprover(ctx), emit)
					cancel()
					if st.AlwaysChosen && !cfg.AutoApprove {
						cfg.AutoApprove = true
						fmt.Println(dim("auto-approve aktif untuk sisa sesi ini."))
					}
					if err != nil {
						fmt.Println(yellow("\nerror: ") + sanitizeTerm(err.Error()))
					}
					if p, serr := saveSession(lastSession, msgs); serr == nil {
						lastSession = p
						saveTurnCheckpoint(p, preMsgs, prompt, st.ChangedFiles)
					}
					continue
				}
				fmt.Println(dim("perintah tidak dikenal, ketik /help"))
			}
			continue
		}
		preMsgs := append([]Message(nil), msgs...)
		msgs = append(msgs, Message{Role: "user", Content: line})
		emit := makeEmitterCLI(os.Stdout, os.Stderr, true)
		fmt.Println()
		drainSig() // buang Ctrl+C yang tertinggal saat idle di prompt
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			select {
			case <-sigCh:
				fmt.Fprintln(os.Stderr, yellow("\n^C — membatalkan..."))
				cancel()
			case <-ctx.Done():
			}
		}()
		_, st, err := runAgent(ctx, cfg, &msgs, makeApprover(ctx), emit)
		cancel()
		if st.AlwaysChosen && !cfg.AutoApprove {
			cfg.AutoApprove = true
			fmt.Println(dim("auto-approve aktif untuk sisa sesi ini."))
		}
		if err != nil {
			fmt.Println(yellow("\nerror: ") + sanitizeTerm(err.Error()))
			if p, serr := saveSession(lastSession, msgs); serr == nil {
				lastSession = p
				saveTurnCheckpoint(p, preMsgs, line, st.ChangedFiles)
			}
			continue
		}
		if p, err := saveSession(lastSession, msgs); err == nil {
			lastSession = p
			saveTurnCheckpoint(p, preMsgs, line, st.ChangedFiles)
		}
		fmt.Println()
	}
}

func mustCwd() string {
	wd, err := os.Getwd()
	if err != nil {
		return "."
	}
	return wd
}

// runOneShot handles `cfcode "prompt"` (headless, non-interactive).
func runOneShot(cfg Config, prompt string, autoApprove bool) error {
	if autoApprove {
		cfg.AutoApprove = true
	}
	msgs := []Message{{Role: "user", Content: prompt}}
	emit := makeEmitterCLI(os.Stdout, os.Stderr, false)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	_, stats, err := runAgent(ctx, cfg, &msgs, func(name string, args map[string]any) (bool, string) {
		return false, "headless tanpa --yes"
	}, emit)
	if err != nil {
		// Simpan sesi parsial supaya jejak percakapan tidak hilang saat error
		// (sama seperti Web UI & REPL).
		if p, serr := saveSession("", msgs); serr == nil {
			fmt.Fprintf(os.Stderr, "%s\n", dim("sesi parsial: "+p))
		}
		return err
	}
	fmt.Fprintf(os.Stderr, "\n%s\n", dim(fmt.Sprintf("token: %d in / %d out (%d total), %d turn",
		stats.PromptTokens, stats.CompletionTokens, stats.TotalTokens, stats.Turns)))
	if stats.CacheReadTokens > 0 && stats.PromptTokens > 0 {
		fmt.Fprintf(os.Stderr, "%s\n", dim(fmt.Sprintf("cache hit: %.0f%% (%d tok)", float64(stats.CacheReadTokens)*100/float64(stats.PromptTokens), stats.CacheReadTokens)))
	}
	if p, err := saveSession("", msgs); err == nil {
		fmt.Fprintf(os.Stderr, "%s\n", dim("sesi: "+p))
	}
	return nil
}
