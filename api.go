package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Name       string     `json:"name,omitempty"`
	// Subs = hasil fan-out backend eksternal per backend. Disimpan di sesi
	// supaya UI bisa menggambar ulang blok sub (bukan penanda mentah) dan
	// TIDAK pernah dikirim ke upstream (lihat chatMessage).
	Subs []SubResult `json:"subs,omitempty"`
	// Images = lampiran gambar untuk pesan user (nama file di
	// ~/.cfcode/uploads). Disimpan di sesi dan dikirim ke upstream sebagai
	// content multi-part (lihat toChatMessages).
	Images []Upload `json:"images,omitempty"`
}

// SubResult = output satu backend eksternal dalam satu turn fan-out.
type SubResult struct {
	Name  string `json:"name"`
	Text  string `json:"text"`
	Error string `json:"error,omitempty"`
	Chars int    `json:"chars,omitempty"`
}

// chatMessage = bentuk Message yang dikirim ke endpoint chat completions
// (tanpa field lokal seperti Subs). Content berupa string biasa, kecuali
// pesan user yang punya lampiran gambar → array multi-part (text + image_url).
type chatMessage struct {
	Role       string     `json:"role"`
	Content    any        `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Name       string     `json:"name,omitempty"`
}

// messageContent membentuk field content untuk satu pesan: string biasa bila
// tidak ada gambar (atau gambar sudah tidak ada di disk), atau array
// [{type:text,text},{type:image_url,...}] bila ada.
func messageContent(m Message, includeImages bool) any {
	if !includeImages || len(m.Images) == 0 {
		return m.Content
	}
	parts := imageParts(m.Images)
	if len(parts) == 0 {
		return m.Content
	}
	out := make([]map[string]any, 0, len(parts)+1)
	if m.Content != "" {
		out = append(out, map[string]any{"type": "text", "text": m.Content})
	}
	out = append(out, parts...)
	return out
}

func toChatMessages(msgs []Message) []chatMessage {
	return toChatMessagesWith(msgs, true)
}

func toChatMessagesWith(msgs []Message, includeImages bool) []chatMessage {
	out := make([]chatMessage, len(msgs))
	for i, m := range msgs {
		// `name` pada pesan role "tool" ditolak validator ketat
		// (400 invalid_request: messages.N.name) — jangan pernah dikirim.
		name := m.Name
		if m.Role == "tool" {
			name = ""
		}
		out[i] = chatMessage{Role: m.Role, Content: messageContent(m, includeImages), ToolCalls: m.ToolCalls, ToolCallID: m.ToolCallID, Name: name}
	}
	return out
}

// altBaseURLs mengembalikan kandidat base URL: apa adanya, lalu varian dengan
// atau tanpa akhiran /v1 — sebagian gateway hanya menerima salah satunya.
func altBaseURLs(base string) []string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		return nil
	}
	out := []string{base}
	if strings.HasSuffix(strings.ToLower(base), "/v1") {
		out = append(out, base[:len(base)-3])
	} else {
		out = append(out, base+"/v1")
	}
	return out
}

// hasImages: ada pesan dengan lampiran gambar (kandidat content multi-part).
func hasImages(msgs []Message) bool {
	for _, m := range msgs {
		if len(m.Images) > 0 {
			return true
		}
	}
	return false
}

type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function ToolFunction `json:"function"`
}

type ToolFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
	// Field alternatif yang dipakai sebagian gateway/provider:
	InputTokens         int `json:"input_tokens"`
	OutputTokens        int `json:"output_tokens"`
	PromptTokensDetails *struct {
		CachedTokens     int `json:"cached_tokens"`
		CacheWriteTokens int `json:"cache_write_tokens"`
	} `json:"prompt_tokens_details"`
	InputTokensDetails *struct {
		CachedTokens     int `json:"cached_tokens"`
		CacheWriteTokens int `json:"cache_write_tokens"`
	} `json:"input_tokens_details"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	PromptCacheHitTokens     int `json:"prompt_cache_hit_tokens"`
	PromptCacheMissTokens    int `json:"prompt_cache_miss_tokens"`
	CachedTokens             int `json:"cached_tokens"`
}

// Prompt = jumlah token input (prompt_tokens atau input_tokens).
func (u *Usage) Prompt() int {
	if u == nil {
		return 0
	}
	if u.PromptTokens > 0 {
		return u.PromptTokens
	}
	if u.InputTokens > 0 {
		// Format usage alternatif: input_tokens tidak termasuk cache-read/write.
		if u.CacheReadInputTokens > 0 || u.CacheCreationInputTokens > 0 {
			return u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
		}
		return u.InputTokens
	}
	return u.CacheRead() + u.CacheWrite()
}

// Output = jumlah token output (completion_tokens atau output_tokens).
func (u *Usage) Output() int {
	if u == nil {
		return 0
	}
	if u.CompletionTokens > 0 {
		return u.CompletionTokens
	}
	return u.OutputTokens
}

// Total = total token; fallback hitung sendiri bila provider tidak mengirimnya.
func (u *Usage) Total() int {
	if u == nil {
		return 0
	}
	if u.TotalTokens > 0 {
		return u.TotalTokens
	}
	return u.Prompt() + u.Output()
}

// CacheRead = token input yang dilayani dari cache (prompt caching).
func (u *Usage) CacheRead() int {
	if u == nil {
		return 0
	}
	if u.PromptTokensDetails != nil && u.PromptTokensDetails.CachedTokens > 0 {
		return u.PromptTokensDetails.CachedTokens
	}
	if u.InputTokensDetails != nil && u.InputTokensDetails.CachedTokens > 0 {
		return u.InputTokensDetails.CachedTokens
	}
	if u.CachedTokens > 0 {
		return u.CachedTokens
	}
	if u.CacheReadInputTokens > 0 {
		return u.CacheReadInputTokens
	}
	if u.PromptCacheHitTokens > 0 {
		return u.PromptCacheHitTokens
	}
	return u.InputTokensDetailsCached()
}

func (u *Usage) InputTokensDetailsCached() int {
	if u != nil && u.InputTokensDetails != nil {
		return u.InputTokensDetails.CachedTokens
	}
	return 0
}

// CacheWrite = token input yang ditulis ke cache.
func (u *Usage) CacheWrite() int {
	if u == nil {
		return 0
	}
	if u.CacheCreationInputTokens > 0 {
		return u.CacheCreationInputTokens
	}
	if u.PromptTokensDetails != nil && u.PromptTokensDetails.CacheWriteTokens > 0 {
		return u.PromptTokensDetails.CacheWriteTokens
	}
	if u.InputTokensDetails != nil {
		return u.InputTokensDetails.CacheWriteTokens
	}
	return 0
}

type chatRequest struct {
	Model         string           `json:"model"`
	Messages      []chatMessage    `json:"messages"`
	Tools         []map[string]any `json:"tools,omitempty"`
	Stream        bool             `json:"stream"`
	StreamOptions *struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options,omitempty"`
}

type chatResult struct {
	Content   string
	ToolCalls []ToolCall
	Finish    string
	ErrText   string
	Usage     *Usage
	// Usage from Responses-style stream where input_tokens excludes cached tokens.
	CacheTokens int
	// Truncated: stream berakhir tanpa finish_reason/[DONE] — kemungkinan terputus.
	Truncated bool
	// ImagesDropped = upstream menolak content multi-part (400) sehingga
	// permintaan diulang tanpa lampiran gambar.
	ImagesDropped bool
	// sseIdx memetakan index tool_calls dari provider → index internal. Sebagian
	// provider memakai ulang index yang sama (mis. selalu 0) untuk tool call
	// berbeda; chunk lanjutan tanpa ID harus tetap masuk ke call yang benar.
	sseIdx map[int]int
	// contentBuf akumulator linear untuk delta content (hindari += O(n²)).
	contentBuf strings.Builder
}

// httpClient tanpa total timeout (streaming SSE bisa lama) tetapi dengan
// timeout per fase koneksi/header supaya upstream yang menggantung tidak
// memblokir selamanya.
var httpClient = &http.Client{
	Transport: &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
		IdleConnTimeout:       90 * time.Second,
	},
	// Never follow redirects: Authorization must not be forwarded to another
	// origin (including another port on the same hostname).
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// Hanya cocokkan awalan 'sk-' huruf kecil + minimal 16 karakter dan Bearer token:
// pola case-insensitive lama cocok dengan kata biasa seperti 'task-manager'
// ('sk-manager') sehingga teks/sesi ikut tersensor.
var secretPattern = regexp.MustCompile(`\bsk-[A-Za-z0-9_\-]{16,}|\bBearer\s+[A-Za-z0-9._\-]{6,}`)

// redactedError mempertahankan error asal untuk errors.Is/As sambil
// menampilkan pesan yang sudah diredaksi.
type redactedError struct {
	msg string
	err error
}

func (e *redactedError) Error() string { return e.msg }
func (e *redactedError) Unwrap() error { return e.err }

// extraSecrets menyimpan rahasia runtime (API key dari config, token Web UI)
// yang tidak selalu ada di environment. Dilindungi mutex: dua goroutine
// (chatStream vs POST /api/config) bisa memanggil setActiveSecrets serentak.
var (
	secretsMu    sync.Mutex
	extraSecrets []string
)

func setActiveSecrets(vals ...string) {
	secretsMu.Lock()
	defer secretsMu.Unlock()
	have := extraSecrets
	for _, v := range vals {
		if len(v) < 8 {
			continue
		}
		dup := false
		for _, h := range have {
			if h == v {
				dup = true
				break
			}
		}
		if !dup {
			have = append(have, v)
		}
	}
	extraSecrets = have
}

// secretValues: nilai rahasia aktif (API key, token Web UI) yang harus
// diredaksi walau tidak berpola sk-/Bearer.
func secretValues() []string {
	secretsMu.Lock()
	vals := append([]string(nil), extraSecrets...)
	secretsMu.Unlock()
	if v := os.Getenv("CFROUTER_API_KEY"); len(v) >= 8 {
		vals = append(vals, v)
	}
	if v := os.Getenv("CFCODE_WEB_TOKEN"); len(v) >= 8 {
		vals = append(vals, v)
	}
	if v := os.Getenv("CFCODE_ONCE_NONCE"); len(v) >= 8 {
		vals = append(vals, v)
	}
	return vals
}

func redactSecrets(s string) string {
	out := secretPattern.ReplaceAllString(s, "***")
	for _, v := range secretValues() {
		if len(v) >= 8 {
			out = strings.ReplaceAll(out, v, "***")
		}
	}
	return out
}

// retryableStatus: hanya status transient yang aman diulang sebelum delta terkirim.
func retryableStatus(code int) bool {
	switch code {
	case http.StatusRequestTimeout, http.StatusTooManyRequests, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout, 520, 522, 524:
		return true
	}
	return false
}

// idleBody menutup body bila tidak ada data selama timeout (upstream macet
// tanpa menutup koneksi).
type idleBody struct {
	rc      io.ReadCloser
	timer   *time.Timer
	timeout time.Duration
}

func newIdleBody(rc io.ReadCloser, timeout time.Duration) *idleBody {
	ib := &idleBody{rc: rc, timeout: timeout}
	ib.timer = time.AfterFunc(timeout, func() { _ = rc.Close() })
	return ib
}

func (i *idleBody) Read(p []byte) (int, error) {
	n, err := i.rc.Read(p)
	if n > 0 {
		i.timer.Reset(i.timeout)
	}
	return n, err
}

func (i *idleBody) Close() error {
	i.timer.Stop()
	return i.rc.Close()
}

// chatStream memanggil endpoint chat completions dan mengalirkan delta ke
// onDelta. ctx membatalkan request saat user Ctrl+C / menutup jendela.
func chatStream(ctx context.Context, cfg Config, messages []Message, tools []map[string]any, onDelta func(string)) (chatResult, error) {
	if cfg.APIKey == "" {
		return chatResult{}, errors.New("API key belum diatur — jalankan `cfcode setup` atau export CFROUTER_API_KEY=sk-<key>")
	}
	if err := validateBaseURL(cfg.BaseURL); err != nil {
		return chatResult{}, err
	}
	setActiveSecrets(cfg.APIKey)
	includeImages := hasImages(messages)
	buildBody := func(imgs, dropNames bool) []byte {
		chat := toChatMessagesWith(messages, imgs)
		if dropNames {
			for i := range chat {
				chat[i].Name = ""
			}
		}
		reqBody := chatRequest{
			Model:    cfg.Model,
			Messages: chat,
			Tools:    tools,
			Stream:   true,
			StreamOptions: &struct {
				IncludeUsage bool `json:"include_usage"`
			}{IncludeUsage: true},
		}
		b, _ := json.Marshal(reqBody)
		return b
	}
	bases := altBaseURLs(cfg.BaseURL)
	if len(bases) == 0 {
		return chatResult{}, errors.New("base URL kosong")
	}
	baseIdx := 0
	b := buildBody(includeImages, false)
	imagesDropped := false
	namesDropped := false

	var resp *http.Response
	var lastErr error
	skipBackoff := false
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 && !skipBackoff {
			wait := time.Duration(500*(1<<attempt)) * time.Millisecond
			wait += time.Duration(rand.Intn(250)) * time.Millisecond
			select {
			case <-ctx.Done():
				return chatResult{}, ctx.Err()
			case <-time.After(wait):
			}
		}
		skipBackoff = false
		req, err := http.NewRequestWithContext(ctx, "POST", bases[baseIdx]+"/chat/completions", bytes.NewReader(b))
		if err != nil {
			return chatResult{}, fmt.Errorf("request tidak valid: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
		req.Header.Set("User-Agent", "cfcode/"+Version)
		req.Header.Set("Accept", "text/event-stream")
		resp, lastErr = httpClient.Do(req)
		if lastErr != nil {
			if ctx.Err() != nil {
				return chatResult{}, ctx.Err()
			}
			continue // error network: coba lagi
		}
		if resp.StatusCode < 400 {
			break
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4000))
		_ = resp.Body.Close()
		lastErr = fmt.Errorf("HTTP %d: %s", resp.StatusCode, redactSecrets(strings.TrimSpace(string(body))))
		// Validator ketat menolak field `name` (mis. messages.3.name) → ulangi
		// sekali tanpa field itu.
		if resp.StatusCode == http.StatusBadRequest && !namesDropped {
			low := strings.ToLower(string(body))
			if strings.Contains(low, "name") && strings.Contains(low, "field") {
				namesDropped = true
				b = buildBody(includeImages, true)
				attempt--
				resp = nil
				continue
			}
		}
		// Base URL tanpa /v1 (atau sebaliknya) → coba varian lain sekali.
		if resp.StatusCode == http.StatusNotFound && baseIdx+1 < len(bases) {
			baseIdx++
			attempt--
			resp = nil
			continue
		}
		// Gateway yang tidak mendukung content multi-part menolak 400, atau
		// menolak body besar (413, mis. batas 2 MiB gateway) — coba sekali lagi
		// tanpa gambar daripada menggagalkan turn.
		if (resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusRequestEntityTooLarge) && includeImages && !imagesDropped {
			imagesDropped = true
			includeImages = false
			b = buildBody(false, namesDropped)
			attempt--
			resp = nil
			continue
		}
		if !retryableStatus(resp.StatusCode) {
			return chatResult{}, lastErr
		}
		if ra := resp.Header.Get("Retry-After"); ra != "" {
			const maxRetryAfter = 60
			if secs, err := strconv.Atoi(strings.TrimSpace(ra)); err == nil && secs > 0 {
				if secs > maxRetryAfter {
					secs = maxRetryAfter
				}
				select {
				case <-ctx.Done():
					return chatResult{}, ctx.Err()
				case <-time.After(time.Duration(secs) * time.Second):
				}
				skipBackoff = true // sudah menunggu sesuai Retry-After
			}
		}
		resp = nil
	}
	if resp == nil {
		if lastErr != nil {
			return chatResult{}, &redactedError{msg: "request gagal setelah retry: " + redactSecrets(lastErr.Error()), err: lastErr}
		}
		return chatResult{}, errors.New("permintaan gagal")
	}
	defer resp.Body.Close()
	body := newIdleBody(resp.Body, 3*time.Minute)
	defer body.Close()

	ctype := resp.Header.Get("Content-Type")
	if !strings.Contains(ctype, "event-stream") {
		// Fallback non-streaming, dibatasi 8 MB.
		raw, err := io.ReadAll(io.LimitReader(body, 8<<20))
		if err != nil {
			return chatResult{}, fmt.Errorf("gagal baca respons: %s", redactSecrets(err.Error()))
		}
		var full struct {
			Choices []struct {
				Message      Message `json:"message"`
				FinishReason string  `json:"finish_reason"`
			} `json:"choices"`
			Usage *Usage `json:"usage"`
		}
		if err := json.Unmarshal(raw, &full); err != nil {
			return chatResult{}, fmt.Errorf("respons tidak valid: %.200s", redactSecrets(string(raw)))
		}
		if len(full.Choices) == 0 {
			return chatResult{}, fmt.Errorf("respons kosong: %.200s", redactSecrets(string(raw)))
		}
		msg := full.Choices[0].Message
		if onDelta != nil && msg.Content != "" {
			onDelta(msg.Content)
		}
		cacheTokens := 0
		if full.Usage != nil {
			cacheTokens = full.Usage.CacheRead() + full.Usage.CacheWrite()
		}
		fillToolCallDefaults(msg.ToolCalls)
		return chatResult{Content: msg.Content, ToolCalls: msg.ToolCalls, Finish: full.Choices[0].FinishReason, Usage: full.Usage, CacheTokens: cacheTokens, ImagesDropped: imagesDropped}, nil
	}

	res := chatResult{ImagesDropped: imagesDropped}
	calls := map[int]*ToolCall{}
	order := []int{}
	lastIdx := -1
	sawDone := false
	// Scanner dengan batas 8 MB: baris SSE raksasa tanpa newline tidak bisa
	// menghabiskan memori.
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 0, 64*1024), 8<<20)
	badPayload := ""
	var dataLines []string
	flushEvent := func() {
		if len(dataLines) == 0 {
			return
		}
		payload := strings.TrimSpace(strings.Join(dataLines, "\n"))
		dataLines = nil
		if payload == "" {
			return
		}
		if payload == "[DONE]" {
			sawDone = true
			return
		}
		if !handleSSEPayload(payload, &res, calls, &order, &lastIdx, onDelta) && badPayload == "" {
			badPayload = payload
		}
	}
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimPrefix(line, "data:"))
			continue
		}
		// Baris kosong = akhir satu event SSE (spec: multi-baris data digabung).
		if strings.TrimSpace(line) == "" {
			flushEvent()
		}
	}
	flushEvent()
	// Isi Content walau stream error di tengah jalan: pemanggil (agent) butuh
	// jawaban parsial yang sudah tampil di UI untuk menjaga konteks.
	res.Content = res.contentBuf.String()
	if err := sc.Err(); err != nil {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		return res, fmt.Errorf("stream terputus: %s", redactSecrets(err.Error()))
	}
	if res.ErrText != "" {
		return res, fmt.Errorf("upstream error: %s", redactSecrets(res.ErrText))
	}
	if res.Content == "" && len(calls) == 0 && res.Finish == "" && badPayload != "" {
		// Payload SSE rusak/tidak dikenali dan tidak ada konten lain: jangan
		// laporkan sukses kosong.
		if len(badPayload) > 200 {
			badPayload = badPayload[:200]
		}
		return res, fmt.Errorf("payload SSE tidak valid: %s", redactSecrets(badPayload))
	}
	if res.Usage != nil {
		res.CacheTokens = res.Usage.CacheRead() + res.Usage.CacheWrite()
	}
	for _, i := range order {
		res.ToolCalls = append(res.ToolCalls, *calls[i])
	}
	fillToolCallDefaults(res.ToolCalls)
	res.Content = res.contentBuf.String()
	if res.Finish == "" && res.Content == "" && len(res.ToolCalls) == 0 {
		// Stream ditutup tanpa jawaban (termasuk yang hanya berisi usage atau
		// [DONE] tanpa delta/finish). Jangan dilaporkan sebagai sukses kosong.
		return res, errors.New("stream berakhir tanpa jawaban dari model (koneksi ditutup sebelum selesai)")
	}
	if res.Finish == "" && !sawDone && (res.Content != "" || len(res.ToolCalls) > 0) {
		res.Truncated = true
	}
	return res, nil
}

// fillToolCallDefaults mengisi ID dan Type tool call yang tidak dikirim
// provider (berlaku sama untuk jalur SSE maupun non-streaming).
func fillToolCallDefaults(calls []ToolCall) {
	for i := range calls {
		if calls[i].ID == "" {
			calls[i].ID = fmt.Sprintf("call_%d_%d", time.Now().UnixNano()%100000, i)
		}
		if calls[i].Type == "" {
			calls[i].Type = "function"
		}
	}
}

// sseArgumentsString mengubah raw `arguments` dari SSE menjadi string JSON.
// Provider normal mengirim string; sebagian gateway mengirim object JSON.
func sseArgumentsString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	t := strings.TrimSpace(string(raw))
	if t == "" || t == "null" {
		return ""
	}
	if strings.HasPrefix(t, "\"") {
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			return s
		}
	}
	return t
}

func handleSSEPayload(payload string, res *chatResult, calls map[int]*ToolCall, order *[]int, lastIdx *int, onDelta func(string)) bool {
	var chunk struct {
		Choices []struct {
			Delta struct {
				Content   string `json:"content"`
				ToolCalls []struct {
					Index    *int   `json:"index"`
					ID       string `json:"id"`
					Type     string `json:"type"`
					Function struct {
						Name      string          `json:"name"`
						Arguments json.RawMessage `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"delta"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage *Usage          `json:"usage"`
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
		return false
	}
	if len(chunk.Error) > 0 && string(chunk.Error) != "null" {
		msg := ""
		var errObj struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(chunk.Error, &errObj) == nil && errObj.Message != "" {
			msg = errObj.Message
		} else {
			var errStr string
			if json.Unmarshal(chunk.Error, &errStr) == nil && errStr != "" {
				msg = errStr
			} else {
				msg = strings.TrimSpace(string(chunk.Error))
			}
		}
		if msg != "" {
			res.Finish = "error"
			res.ErrText = msg
			return true
		}
	}
	if chunk.Usage != nil {
		res.Usage = chunk.Usage
	}
	for _, ch := range chunk.Choices {
		if ch.FinishReason != "" {
			res.Finish = ch.FinishReason
		}
		if ch.Delta.Content != "" {
			res.contentBuf.WriteString(ch.Delta.Content)
			if onDelta != nil {
				onDelta(ch.Delta.Content)
			}
		}
		for _, tc := range ch.Delta.ToolCalls {
			var idx int
			switch {
			case tc.Index != nil:
				pidx := *tc.Index
				if res.sseIdx == nil {
					res.sseIdx = map[int]int{}
				}
				cur, mapped := res.sseIdx[pidx]
				if !mapped {
					cur = nextFreeIdx(calls, pidx)
					res.sseIdx[pidx] = cur
				} else if tc.ID != "" {
					// Provider memakai ulang index untuk tool call baru:
					// ID berbeda → alokasikan index internal baru.
					if c := calls[cur]; c != nil && c.ID != "" && c.ID != tc.ID {
						cur = nextFreeIdx(calls, len(*order))
						res.sseIdx[pidx] = cur
					}
				}
				idx = cur
			case tc.ID != "" && (len(*order) == 0 || tc.ID != calls[lastSeenIndex(calls, order)].ID):
				// Provider tanpa index: ID baru = tool call baru. Cari index
				// bebas — index internal bisa sparse (mis. provider index 2).
				idx = nextFreeIdx(calls, len(*order))
			case *lastIdx >= 0:
				idx = *lastIdx // chunk lanjutan milik tool call terakhir
			default:
				idx = 0
			}
			c, ok := calls[idx]
			if !ok {
				c = &ToolCall{Type: "function"}
				calls[idx] = c
				*order = append(*order, idx)
			}
			*lastIdx = idx
			if tc.ID != "" {
				c.ID = tc.ID
			}
			if tc.Type != "" {
				c.Type = tc.Type
			}
			// arguments bisa string (normal) atau object JSON (gateway tertentu).
			arg := sseArgumentsString(tc.Function.Arguments)
			if tc.Function.Name != "" {
				if c.Function.Name == "" || !strings.HasSuffix(c.Function.Name, tc.Function.Name) {
					c.Function.Name += tc.Function.Name
				}
			}
			c.Function.Arguments += arg
		}
	}
	return true
}

func lastSeenIndex(calls map[int]*ToolCall, order *[]int) int {
	if len(*order) == 0 {
		return 0
	}
	return (*order)[len(*order)-1]
}

// nextFreeIdx mengembalikan index internal terkecil >= start yang belum dipakai.
func nextFreeIdx(calls map[int]*ToolCall, start int) int {
	for {
		if _, taken := calls[start]; !taken {
			return start
		}
		start++
	}
}

type modelInfo struct {
	ID string `json:"id"`
}

func listModels(cfg Config) ([]string, error) {
	if cfg.APIKey == "" {
		return nil, errors.New("API key belum diatur")
	}
	if err := validateBaseURL(cfg.BaseURL); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var lastErr error
	for _, base := range altBaseURLs(cfg.BaseURL) {
		ids, err := fetchModelIDs(ctx, base, cfg.APIKey)
		if err == nil {
			return ids, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// fetchModelIDs mengambil GET <base>/models dan menerima beberapa bentuk
// respons: {"data":[{id}]}, {"models":[...]}, atau array id/objek langsung.
func fetchModelIDs(ctx context.Context, base, apiKey string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", base+"/models", nil)
	if err != nil {
		return nil, fmt.Errorf("base URL tidak valid: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("User-Agent", "cfcode/"+Version)
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("permintaan gagal: %s", redactSecrets(err.Error()))
	}
	defer resp.Body.Close()
	raw, rerr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if rerr != nil && len(raw) == 0 {
		return nil, fmt.Errorf("gagal baca daftar model: %s", redactSecrets(rerr.Error()))
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("HTTP %d: %.300s", resp.StatusCode, redactSecrets(string(raw)))
	}
	return parseModelIDs(raw)
}

func parseModelIDs(raw []byte) ([]string, error) {
	var out struct {
		Data   []modelInfo `json:"data"`
		Models []modelInfo `json:"models"`
	}
	if err := json.Unmarshal(raw, &out); err == nil {
		list := out.Data
		if len(list) == 0 {
			list = out.Models
		}
		var ids []string
		for _, m := range list {
			if m.ID != "" {
				ids = append(ids, m.ID)
			}
		}
		if len(ids) > 0 {
			return ids, nil
		}
	}
	// Bentuk alternatif: array string atau array objek di root.
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err == nil {
		var ids []string
		for _, it := range arr {
			var id string
			if json.Unmarshal(it, &id) == nil && id != "" {
				ids = append(ids, id)
				continue
			}
			var mi modelInfo
			if json.Unmarshal(it, &mi) == nil && mi.ID != "" {
				ids = append(ids, mi.ID)
			}
		}
		if len(ids) > 0 {
			return ids, nil
		}
	}
	return nil, fmt.Errorf("respons daftar model tidak dikenali (%.200s)", redactSecrets(string(raw)))
}
