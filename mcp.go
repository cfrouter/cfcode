package main

// MCP (Model Context Protocol) client sederhana via stdio: daftar tool dari
// server MCP yang dikonfigurasi di Connectors, lalu tampil sebagai tool agent
// `mcp_<server>_<tool>` (butuh approval user, sama seperti tool mutating lain).

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

type mcpServerConfig struct {
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    []string `json:"args"`
	Enabled bool     `json:"enabled"`
}

type mcpToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type mcpToolEntry struct {
	Server      mcpServerConfig
	Tool        mcpToolDef
	ToolSpecRow toolSpec
}

var mcpCache struct {
	mu         sync.Mutex
	sig        string
	entries    []mcpToolEntry
	errors     map[string]string
	expires    time.Time
	refreshing bool
	gen        int // generasi refresh: hasil refresh lama tidak boleh menimpa cache baru
}

func mcpErrorsSnapshot() map[string]string {
	mcpCache.mu.Lock()
	defer mcpCache.mu.Unlock()
	if len(mcpCache.errors) == 0 {
		return nil
	}
	out := make(map[string]string, len(mcpCache.errors))
	for k, v := range mcpCache.errors {
		out[k] = v
	}
	return out
}

func resetMCPCache() {
	mcpCache.mu.Lock()
	mcpCache.sig = ""
	mcpCache.entries = nil
	mcpCache.expires = time.Time{}
	mcpCache.refreshing = false
	mcpCache.gen++
	mcpCache.mu.Unlock()
}

func mcpConfigSignature(servers []mcpServerConfig) string {
	b, _ := json.Marshal(servers)
	return string(b)
}

func enabledMCPServers() []mcpServerConfig {
	cc, err := loadConnectors()
	if err != nil {
		return nil
	}
	var out []mcpServerConfig
	for _, s := range cc.MCP.Servers {
		if s.Enabled && strings.TrimSpace(s.Name) != "" && strings.TrimSpace(s.Command) != "" {
			out = append(out, s)
		}
	}
	return out
}

// mcpToolSpecs mengembalikan tool MCP dari cache. Refresh dilakukan di
// background supaya polling /api/config (contextTokens → toolSchemas) tidak
// pernah menunggu proses MCP.
func mcpToolSpecs() []toolSpec {
	servers := enabledMCPServers()
	sig := mcpConfigSignature(servers)
	mcpCache.mu.Lock()
	stale := sig != mcpCache.sig || time.Now().After(mcpCache.expires)
	entries := mcpCache.entries
	refreshing := mcpCache.refreshing
	if stale && !refreshing {
		mcpCache.refreshing = true
		mcpCache.gen++
		gen := mcpCache.gen
		go refreshMCPTools(sig, servers, gen)
	}
	mcpCache.mu.Unlock()
	out := make([]toolSpec, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.ToolSpecRow)
	}
	return out
}

// refreshMCPTools memuat daftar tool semua server MCP enabled.
func refreshMCPTools(sig string, servers []mcpServerConfig, gen int) {
	var entries []mcpToolEntry
	errs := map[string]string{}
	for _, srv := range servers {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defs, err := mcpListTools(ctx, srv)
		cancel()
		if err != nil {
			errs[srv.Name] = err.Error()
			continue
		}
		for _, def := range defs {
			name := "mcp_" + sanitizeToolName(srv.Name) + "_" + sanitizeToolName(def.Name)
			schema := def.InputSchema
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			entries = append(entries, mcpToolEntry{
				Server: srv, Tool: def,
				ToolSpecRow: toolSpec{
					name:        name,
					description: "[MCP " + srv.Name + "] " + def.Description,
					readOnly:    false,
					params:      schema,
					mcpServer:   srv.Name,
					mcpTool:     def.Name,
				},
			})
		}
	}
	mcpCache.mu.Lock()
	if gen != mcpCache.gen {
		// Config berubah / cache direset saat refresh ini berjalan: hasil usang
		// tidak boleh menimpa cache yang lebih baru.
		mcpCache.mu.Unlock()
		return
	}
	mcpCache.sig = sig
	mcpCache.entries = entries
	mcpCache.errors = errs
	mcpCache.expires = time.Now().Add(60 * time.Second)
	mcpCache.refreshing = false
	mcpCache.mu.Unlock()
}

// mcpCallByName mengeksekusi tool MCP berdasarkan nama toolSpec. Cache dipakai
// dulu (nama tool lengkap → server pastinya, jadi nama server yang berbagi
// prefix seperti "git" vs "git_labs" tidak tertukar); fallback ke prefix
// terpanjang bila cache belum terisi.
func mcpCallByName(ctx context.Context, toolName string, args map[string]any) (string, bool) {
	mcpCache.mu.Lock()
	var hit *mcpToolEntry
	for i := range mcpCache.entries {
		if mcpCache.entries[i].ToolSpecRow.name == toolName {
			e := mcpCache.entries[i]
			hit = &e
			break
		}
	}
	mcpCache.mu.Unlock()
	if hit != nil {
		cctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		defer cancel()
		out, err := mcpCallTool(cctx, hit.Server, hit.Tool.Name, args)
		if err != nil {
			return "error: MCP " + hit.Server.Name + ": " + err.Error(), true
		}
		return out, true
	}
	servers := enabledMCPServers()
	best := -1
	bestLen := 0
	for i := range servers {
		prefix := "mcp_" + sanitizeToolName(servers[i].Name) + "_"
		if strings.HasPrefix(toolName, prefix) && len(prefix) > bestLen {
			best, bestLen = i, len(prefix)
		}
	}
	if best < 0 {
		return "", false
	}
	srv := servers[best]
	tool := strings.TrimPrefix(toolName, "mcp_"+sanitizeToolName(srv.Name)+"_")
	cctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	out, err := mcpCallTool(cctx, srv, tool, args)
	if err != nil {
		return "error: MCP " + srv.Name + ": " + err.Error(), true
	}
	return out, true
}

type mcpClient struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	scan   *bufio.Scanner
	nextID int
}

func startMCPClient(ctx context.Context, srv mcpServerConfig) (*mcpClient, error) {
	cmd := exec.CommandContext(ctx, srv.Command, srv.Args...)
	cmd.Env = childEnv()
	cmd.Dir = workspaceRoot()
	prepareCommand(cmd)
	cmd.WaitDelay = 3 * time.Second
	cmd.Cancel = func() error {
		killProcessTree(cmd)
		return nil
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = &limitedBuffer{max: 64 << 10}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	return &mcpClient{cmd: cmd, stdin: stdin, scan: sc, nextID: 1}, nil
}

func (c *mcpClient) close() {
	if c == nil {
		return
	}
	_ = c.stdin.Close()
	if c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
	done := make(chan struct{})
	go func() { _ = c.cmd.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
}

func (c *mcpClient) sendRaw(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = c.stdin.Write(append(b, '\n'))
	return err
}

// call mengirim request JSON-RPC dan menunggu respons dengan id sama
// (notifikasi dari server dilewati).
func (c *mcpClient) call(method string, params any) (json.RawMessage, error) {
	id := c.nextID
	c.nextID++
	req := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		req["params"] = params
	}
	if err := c.sendRaw(req); err != nil {
		return nil, err
	}
	for c.scan.Scan() {
		line := strings.TrimSpace(c.scan.Text())
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var resp struct {
			ID     *int            `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(line), &resp); err != nil {
			continue
		}
		if resp.ID == nil || *resp.ID != id {
			continue // notifikasi / respons lain
		}
		if resp.Error != nil {
			return nil, fmt.Errorf("%s", resp.Error.Message)
		}
		return resp.Result, nil
	}
	if err := c.scan.Err(); err != nil {
		return nil, err
	}
	return nil, errors.New("server MCP menutup koneksi")
}

func (c *mcpClient) initialize() error {
	_, err := c.call("initialize", map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "cfcode", "version": Version},
	})
	if err != nil {
		return err
	}
	// notifikasi initialized (tanpa id, tanpa respons)
	_ = c.sendRaw(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	return nil
}

func mcpListTools(ctx context.Context, srv mcpServerConfig) ([]mcpToolDef, error) {
	c, err := startMCPClient(ctx, srv)
	if err != nil {
		return nil, err
	}
	defer c.close()
	if err := c.initialize(); err != nil {
		return nil, err
	}
	raw, err := c.call("tools/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var out struct {
		Tools []mcpToolDef `json:"tools"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out.Tools, nil
}

func mcpCallTool(ctx context.Context, srv mcpServerConfig, tool string, args map[string]any) (string, error) {
	c, err := startMCPClient(ctx, srv)
	if err != nil {
		return "", err
	}
	defer c.close()
	if err := c.initialize(); err != nil {
		return "", err
	}
	raw, err := c.call("tools/call", map[string]any{"name": tool, "arguments": args})
	if err != nil {
		return "", err
	}
	var out struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	var parts []string
	for _, c := range out.Content {
		if c.Text != "" {
			parts = append(parts, c.Text)
		}
	}
	text := strings.Join(parts, "\n")
	if text == "" {
		text = "(tidak ada output)"
	}
	if out.IsError {
		text = "error: " + text
	}
	return text, nil
}

// ensure os import used when build tags vary
var _ = os.Getenv
