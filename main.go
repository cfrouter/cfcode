package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Version diisi dari VERSION lewat go:generate / ldflags.
var Version = "0.2.4"

const usageText = `cfcode - coding agent untuk CFrouter

Pemakaian:
  cfcode                      mulai sesi interaktif (REPL)
  cfcode "kerjakan X"         jalankan satu tugas lalu selesai (headless)
  cfcode run [flag] "kerjakan X"  sama seperti di atas (flag boleh setelah "run")
  cfcode web [--port 8717]    buka Web UI lokal (PWA, berjalan di perangkat Anda)
  cfcode desktop              buka cfcode sebagai aplikasi desktop (jendela app)
  cfcode models [filter]      daftar model dari CFrouter
  cfcode setup                simpan API key / base URL / model
  cfcode config               lihat konfigurasi (key disamarkan)
  cfcode config set k=v ...   ubah konfigurasi (base_url, model, api_key, auto_approve, full_access, context_limit, max_turns)
  cfcode doctor               periksa kesehatan config, workspace, sesi, plugin, backend
  cfcode version              versi

Flag:
  -y, --yes           auto-approve semua tool (hati-hati)
      --full          akses penuh: tool boleh menyentuh file di luar workspace
  -m, --model <id>    pakai model lain untuk sesi ini
      --base <url>    pakai base URL lain untuk sesi ini
      --port <p>      port Web UI (default 8717, loopback saja)
      --resume <nama> lanjutkan sesi tersimpan di ~/.cfcode/sessions (REPL)\n      -c                       lanjutkan sesi terakhir\n      -r                       pilih sesi dari daftar lalu lanjutkan

Env:
  CFROUTER_API_KEY, CFROUTER_BASE_URL, CFCODE_MODEL, CFCODE_AUTO_APPROVE=1,
  CFCODE_FULL_ACCESS=1, CFCODE_WEB_TOKEN, CFCODE_ALLOW_REMOTE=1 (lihat docs/config.md)

Config: ~/.cfcode/config.json  Sesi: ~/.cfcode/sessions/
`

func fatal(msg string) {
	fmt.Fprintln(os.Stderr, "error:", msg)
	os.Exit(1)
}

func main() {
	args := os.Args[1:]
	flags := struct {
		yes    bool
		full   bool
		model  string
		base   string
		addr   string
		resume string
		cont   bool
		pick   bool
	}{addr: "127.0.0.1:8717"}

	var rest []string
	setAddr := func(p string) error {
		if strings.Contains(p, ":") {
			flags.addr = p
		} else {
			flags.addr = "127.0.0.1:" + p
		}
		if !isLoopbackHostport(flags.addr) && os.Getenv("CFCODE_ALLOW_REMOTE") != "1" {
			return fmt.Errorf("alamat %s bukan loopback; gunakan 127.0.0.1:<port>", flags.addr)
		}
		return nil
	}
	positional := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if positional {
			rest = append(rest, a)
			continue
		}
		needValue := func(name string) (string, error) {
			if i+1 >= len(args) {
				return "", fmt.Errorf("flag %s butuh nilai", name)
			}
			i++
			return args[i], nil
		}
		switch {
		case a == "-y" || a == "--yes":
			flags.yes = true
		case a == "--full":
			flags.full = true
		case a == "-c" || a == "--continue":
			flags.cont = true
		case a == "-r" || a == "--resume-pick":
			flags.pick = true
		case a == "--resume":
			v, err := needValue(a)
			if err != nil {
				fatal(err.Error())
			}
			flags.resume = v
		case strings.HasPrefix(a, "--resume="):
			flags.resume = strings.TrimPrefix(a, "--resume=")
		case a == "-m" || a == "--model":
			v, err := needValue(a)
			if err != nil {
				fatal(err.Error())
			}
			flags.model = v
		case strings.HasPrefix(a, "--model="):
			flags.model = strings.TrimPrefix(a, "--model=")
		case a == "--base":
			v, err := needValue(a)
			if err != nil {
				fatal(err.Error())
			}
			flags.base = v
		case strings.HasPrefix(a, "--base="):
			flags.base = strings.TrimPrefix(a, "--base=")
		case a == "--port":
			v, err := needValue(a)
			if err != nil {
				fatal(err.Error())
			}
			if err := setAddr(v); err != nil {
				fatal(err.Error())
			}
		case strings.HasPrefix(a, "--port="):
			if err := setAddr(strings.TrimPrefix(a, "--port=")); err != nil {
				fatal(err.Error())
			}
		case a == "--addr":
			v, err := needValue(a)
			if err != nil {
				fatal(err.Error())
			}
			if err := setAddr(v); err != nil {
				fatal(err.Error())
			}
		case strings.HasPrefix(a, "--addr="):
			if err := setAddr(strings.TrimPrefix(a, "--addr=")); err != nil {
				fatal(err.Error())
			}
		case a == "-h" || a == "--help":
			fmt.Print(usageText)
			return
		case a == "-v" || a == "--version":
			fmt.Println("cfcode", Version)
			return
		case a == "--":
			rest = append(rest, args[i+1:]...)
			i = len(args)
		case strings.HasPrefix(a, "-") && a != "-":
			fmt.Fprintf(os.Stderr, "flag tidak dikenal: %s\n\n%s", a, usageText)
			os.Exit(2)
		default:
			rest = append(rest, a)
			// Setelah token non-flag pertama, sisa argumen adalah prompt (gaya POSIX)
			// supaya teks prompt yang mirip flag tidak mengubah perilaku.
			positional = true
		}
	}

	if len(rest) > 0 && rest[0] == "help" {
		if len(rest) == 1 {
			fmt.Print(usageText)
			return
		}
		switch rest[1] {
		case "web", "serve", "desktop", "app", "models", "setup", "config", "run", "doctor", "version":
			fmt.Printf("cfcode %s - lihat README atau `cfcode --help` untuk detail\n", rest[1])
		default:
			fatal("perintah tidak dikenal: " + rest[1])
		}
		return
	}

	// binary bernama cfcode-desktop / cfdesk → langsung mode desktop bila tanpa argumen
	exeName := strings.ToLower(filepath.Base(os.Args[0]))
	if len(rest) == 0 && (strings.Contains(exeName, "desktop") || strings.HasPrefix(exeName, "cfdesk")) {
		rest = []string{"desktop"}
	}

	cfg := loadConfig()
	if flags.model != "" {
		cfg.Model = flags.model
	}
	if flags.base != "" {
		if err := validateBaseURL(flags.base); err != nil {
			fatal(err.Error())
		}
		cfg.BaseURL = strings.TrimRight(flags.base, "/")
	}
	if flags.yes {
		cfg.AutoApprove = true
	}
	if flags.full {
		cfg.FullAccess = true
	}
	setFullAccess(cfg.FullAccess)
	removeLegacyBuiltinPlugins()
	if _, err := reloadPlugins(); err != nil {
		fmt.Fprintln(os.Stderr, "peringatan plugin:", err)
	}
	_ = sweepStalePiAgentDirs(piAgentBaseDir(), time.Now(), 24*time.Hour)

	if len(rest) > 0 {
		switch rest[0] {
		case "web", "serve", "desktop", "app", "run":
			// Setelah nama subcommand, flag umum (--port/--addr/--base/-m/--full)
			// tetap dikenali supaya `cfcode web --port 9000` / `cfcode desktop --port 9000` /
			// `cfcode run -m <id> "prompt"` bekerja seperti didokumentasikan.
			var runPrompt []string
			for i := 1; i < len(rest); i++ {
				extra := rest[i]
				switch {
				case extra == "--port" || extra == "--addr":
					if i+1 >= len(rest) {
						fatal("flag " + extra + " butuh nilai")
					}
					i++
					if err := setAddr(rest[i]); err != nil {
						fatal(err.Error())
					}
				case strings.HasPrefix(extra, "--port="):
					if err := setAddr(strings.TrimPrefix(extra, "--port=")); err != nil {
						fatal(err.Error())
					}
				case strings.HasPrefix(extra, "--addr="):
					if err := setAddr(strings.TrimPrefix(extra, "--addr=")); err != nil {
						fatal(err.Error())
					}
				case extra == "--base":
					if i+1 >= len(rest) {
						fatal("flag --base butuh nilai")
					}
					i++
					if err := validateBaseURL(rest[i]); err != nil {
						fatal(err.Error())
					}
					cfg.BaseURL = strings.TrimRight(rest[i], "/")
				case strings.HasPrefix(extra, "--base="):
					v := strings.TrimPrefix(extra, "--base=")
					if err := validateBaseURL(v); err != nil {
						fatal(err.Error())
					}
					cfg.BaseURL = strings.TrimRight(v, "/")
				case extra == "-m" || extra == "--model":
					if i+1 >= len(rest) {
						fatal("flag --model butuh nilai")
					}
					i++
					cfg.Model = rest[i]
				case strings.HasPrefix(extra, "--model="):
					cfg.Model = strings.TrimPrefix(extra, "--model=")
				case extra == "--full":
					cfg.FullAccess = true
					setFullAccess(true)
				case extra == "-y" || extra == "--yes":
					cfg.AutoApprove = true
				case extra == "-h" || extra == "--help":
					fmt.Print(usageText)
					fmt.Print("\nUntuk web: cfcode web [--port <p>] [--addr <host:port>] [--base <url>] [--base=<url>] [-m <model>] [--model=<id>] [--full] [-y]\n")
					return
				default:
					if rest[0] == "run" {
						// Sisa argumen (termasuk yang mirip flag) adalah prompt.
						runPrompt = append(runPrompt, rest[i:]...)
						i = len(rest)
						break
					}
					fatal("argumen tidak dikenal untuk " + rest[0] + ": " + extra)
				}
			}
			switch rest[0] {
			case "desktop", "app":
				if err := runDesktop(cfg, flags.addr); err != nil {
					fatal(err.Error())
				}
				return
			case "web", "serve":
				if err := serveWeb(cfg, flags.addr); err != nil {
					fatal(err.Error())
				}
				return
			}
			// "run": sisa argumen (tanpa flag yang sudah diproses) jadi prompt headless.
			rest = runPrompt
		case "models":
			filter := strings.ToLower(strings.Join(rest[1:], " "))
			ids, err := listModels(cfg)
			if err != nil {
				fatal(err.Error())
			}
			sort.Strings(ids)
			n := 0
			for _, id := range ids {
				if filter == "" || strings.Contains(strings.ToLower(id), filter) {
					fmt.Println(sanitizeTerm(id))
					n++
				}
			}
			fmt.Fprintf(os.Stderr, "%d model\n", n)
			return
		case "setup":
			if err := runSetup(cfg); err != nil {
				fatal(err.Error())
			}
			return
		case "config":
			if err := handleConfigCmd(cfg, rest[1:]); err != nil {
				fatal(err.Error())
			}
			return
		case "doctor":
			checks := collectDoctorChecks(cfg)
			if len(rest) > 1 && rest[1] == "--json" {
				out, ok := doctorJSONReport(checks)
				fmt.Print(out)
				if !ok {
					os.Exit(1)
				}
				return
			}
			report, ok := doctorReport(checks)
			fmt.Print(report)
			if !ok {
				os.Exit(1)
			}
			return
		case "version":
			if len(rest) > 1 {
				fatal("version tidak menerima argumen tambahan")
			}
			fmt.Println("cfcode", Version)
			return
		}
		// headless prompt
		prompt := strings.TrimSpace(strings.Join(rest, " "))
		if prompt == "" {
			fatal("prompt kosong; contoh: cfcode \"jelaskan struktur project ini\"")
		}
		if cfg.APIKey == "" {
			fatal("API key belum diset. Jalankan `cfcode setup` atau export CFROUTER_API_KEY=sk-...")
		}
		if err := runOneShot(cfg, prompt, cfg.AutoApprove); err != nil {
			fatal(err.Error())
		}
		return
	}

	if cfg.APIKey == "" {
		fmt.Println(yellow("API key belum diatur."))
		fmt.Println("Jalankan `cfcode setup`, atau export CFROUTER_API_KEY=sk-...")
		fmt.Println()
		if !isTTY(os.Stdin) {
			os.Exit(1)
		}
		if err := runSetup(cfg); err != nil {
			fatal(err.Error())
		}
		cfg = loadConfig()
		// Terapkan ulang flag sesi (runSetup memuat ulang config dari disk).
		if flags.model != "" {
			cfg.Model = flags.model
		}
		if flags.base != "" {
			cfg.BaseURL = strings.TrimRight(flags.base, "/")
		}
		if flags.yes {
			cfg.AutoApprove = true
		}
		if flags.full {
			cfg.FullAccess = true
		}
		setFullAccess(cfg.FullAccess)
	}

	if !isTTY(os.Stdin) {
		b, _ := io.ReadAll(os.Stdin)
		prompt := strings.TrimSpace(string(b))
		if prompt == "" {
			fatal("stdin kosong; tidak ada prompt")
		}
		if err := runOneShot(cfg, prompt, cfg.AutoApprove); err != nil {
			fatal(err.Error())
		}
		return
	}
	if flags.cont || flags.pick {
		mode := "c"
		if flags.pick {
			mode = "r"
		}
		name, rerr := resolveResumeFlag(mode)
		if rerr != nil {
			fatal(rerr.Error())
		}
		flags.resume = name
	}
	if err := runREPL(cfg, flags.resume); err != nil {
		fatal(err.Error())
	}
}

// resolveResumeFlag: -c = lanjutkan sesi tersimpan terbaru, -r = pilih dari daftar.
func resolveResumeFlag(mode string) (string, error) {
	dir, err := sessionDir()
	if err != nil {
		return "", err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", err
	}
	type item struct {
		name string
		mod  time.Time
	}
	var list []item
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "session-") || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		if fi, ierr := e.Info(); ierr == nil {
			list = append(list, item{e.Name(), fi.ModTime()})
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].mod.After(list[j].mod) })
	if len(list) == 0 {
		return "", fmt.Errorf("belum ada sesi tersimpan")
	}
	if mode == "c" {
		return list[0].name, nil
	}
	n := len(list)
	if n > 10 {
		n = 10
	}
	fmt.Println("Sesi terakhir:")
	for i := 0; i < n; i++ {
		fmt.Printf("  %2d) %s  (%s)\n", i+1, list[i].name, list[i].mod.Format("02 Jan 15:04"))
	}
	fmt.Print("Pilih nomor sesi (kosong = batal): ")
	line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	line = strings.TrimSpace(line)
	if line == "" {
		return "", nil
	}
	idx, aerr := strconv.Atoi(line)
	if aerr != nil || idx < 1 || idx > n {
		return "", fmt.Errorf("pilihan tidak valid")
	}
	return list[idx-1].name, nil
}

func runSetup(_ Config) error {
	// Mulai dari config file (bukan overlay env) supaya rahasia dari env tidak
	// ikut tersimpan permanen.
	fileCfg, err := loadFileConfig()
	if err != nil {
		return err
	}
	cfg := fileCfg
	fmt.Println(bold("cfcode setup"))
	fmt.Printf("Base URL [%s] (https://api.cfrouter.com/v1 atau https://api.cfrouter.my.id/v1): ", cfg.BaseURL)
	in := bufio.NewReader(os.Stdin)
	line, _ := in.ReadString('\n')
	line = strings.TrimSpace(line)
	if line != "" {
		if err := validateBaseURL(line); err != nil {
			return err
		}
		cfg.BaseURL = strings.TrimRight(line, "/")
	}
	fmt.Print("API key (CFrouter sk-...): ")
	line, _ = in.ReadString('\n')
	line = strings.TrimSpace(line)
	if line != "" {
		cfg.APIKey = line
	}
	if cfg.APIKey == "" {
		return fmt.Errorf("API key wajib diisi")
	}
	fmt.Printf("Model [%s]: ", cfg.Model)
	line, _ = in.ReadString('\n')
	line = strings.TrimSpace(line)
	if line != "" {
		cfg.Model = line
	}
	if err := saveConfig(cfg); err != nil {
		return err
	}
	p, _ := configPath()
	fmt.Println(green("tersimpan → ") + p)
	if ids, err := listModels(cfg); err == nil {
		fmt.Printf("%s %d model tersedia di %s\n", green("ok:"), len(ids), cfg.BaseURL)
	} else {
		fmt.Println(yellow("peringatan: gagal mengambil daftar model: ") + err.Error())
		fmt.Println("periksa base URL / key lalu jalankan `cfcode models`")
	}
	return nil
}

func maskKey(k string) string {
	if len(k) <= 16 {
		return "****"
	}
	return k[:4] + "..." + k[len(k)-3:]
}

func handleConfigCmd(override Config, args []string) error {
	fileCfg, err := loadFileConfig()
	if err != nil {
		return err
	}
	cfg := fileCfg
	if len(args) >= 1 && args[0] == "set" {
		if len(args) < 2 {
			return fmt.Errorf("pakai: cfcode config set key=value (base_url, model, api_key, auto_approve, full_access, context_limit, max_turns)")
		}
		for _, kv := range args[1:] {
			parts := strings.SplitN(kv, "=", 2)
			if len(parts) != 2 {
				return fmt.Errorf("format salah: %s (pakai key=value)", kv)
			}
			k, v := parts[0], parts[1]
			switch k {
			case "base_url":
				if err := validateBaseURL(v); err != nil {
					return err
				}
				cfg.BaseURL = strings.TrimRight(v, "/")
			case "model":
				cfg.Model = strings.TrimSpace(v)
			case "api_key":
				v = strings.TrimSpace(v)
				if strings.ContainsAny(v, "\r\n\x00") {
					return fmt.Errorf("API key mengandung karakter tidak valid")
				}
				cfg.APIKey = v
			case "auto_approve":
				cfg.AutoApprove = v == "1" || strings.EqualFold(v, "true") || strings.EqualFold(v, "on")
			case "full_access":
				cfg.FullAccess = v == "1" || strings.EqualFold(v, "true") || strings.EqualFold(v, "on")
			case "context_limit":
				n, nerr := strconv.Atoi(v)
				if nerr != nil || n < minContextLimit || n > maxContextLimit {
					return fmt.Errorf("context_limit harus angka %d..%d (contoh: 100000)", minContextLimit, maxContextLimit)
				}
				cfg.ContextLimit = n
			case "max_turns":
				n, nerr := strconv.Atoi(v)
				if nerr != nil || n < minMaxTurns || n > maxTurnsLimit {
					return fmt.Errorf("max_turns harus angka %d..%d (contoh: 500)", minMaxTurns, maxTurnsLimit)
				}
				cfg.MaxTurns = n
			default:
				return fmt.Errorf("key tidak dikenal: %s", k)
			}
		}
		if err := saveConfig(cfg); err != nil {
			return err
		}
		p, _ := configPath()
		fmt.Println(green("tersimpan → ") + p)
		return nil
	}
	p, err := configPath()
	if err != nil {
		fmt.Println("config : (tidak tersedia:", err, ")")
	} else {
		fmt.Println("config :", p)
	}
	fmt.Println("base   :", override.BaseURL)
	fmt.Println("model  :", override.Model)
	fmt.Println("key    :", maskKey(override.APIKey))
	fmt.Println("approve:", override.AutoApprove)
	fmt.Println("akses  :", map[bool]string{true: "penuh (seluruh komputer)", false: "workspace saja"}[override.FullAccess])
	fmt.Println("konteks:", configContextLimit(override), "token")
	fmt.Println("turn   :", override.MaxTurns)
	return nil
}
