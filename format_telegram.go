package main

// Format balasan connector untuk Telegram: Markdown dari model diubah menjadi
// HTML Telegram yang aman (escape < > &, hanya tag yang didukung Telegram),
// supaya balasan tampil rapi seperti bot chat pada umumnya.

import (
	"html"
	"regexp"
	"strings"
)

var tgCodeBlockRe = regexp.MustCompile("(?s)```([A-Za-z0-9_+-]*)\\n?(.*?)```")
var tgInlineCodeRe = regexp.MustCompile("`([^`\\n]+)`")
var tgBoldRe = regexp.MustCompile(`\*\*([^\n*]+)\*\*`)
var tgItalicRe = regexp.MustCompile(`(^|[^\w*])\*([^\n*]+)\*`)
var tgStrikeRe = regexp.MustCompile(`~~([^\n~]+)~~`)
var tgLinkRe = regexp.MustCompile(`\[([^\]\n]+)\]\((https?://[^\s)]+)\)`)

// markdownToTelegramHTML mengubah subset Markdown model menjadi HTML Telegram:
// <b>, <i>, <s>, <code>, <pre><code class="language-x">, <a href>.
func markdownToTelegramHTML(src string) string {
	s := strings.ReplaceAll(src, "\r\n", "\n")
	// 1. code block → placeholder (isi code block tidak diformat lagi)
	var blocks []string
	s = tgCodeBlockRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := tgCodeBlockRe.FindStringSubmatch(m)
		lang, code := sub[1], sub[2]
		body := html.EscapeString(strings.TrimRight(code, "\n"))
		var tag string
		if lang != "" {
			tag = `<pre><code class="language-` + html.EscapeString(lang) + `">` + body + `</code></pre>`
		} else {
			tag = `<pre>` + body + `</pre>`
		}
		blocks = append(blocks, tag)
		return "\uE000B" + string(rune('A'+len(blocks)-1)) + "\uE000"
	})
	// 2. escape seluruh sisa teks
	s = html.EscapeString(s)
	// 3. inline code → placeholder
	var codes []string
	s = tgInlineCodeRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := tgInlineCodeRe.FindStringSubmatch(m)
		codes = append(codes, sub[1])
		return "\uE000C" + string(rune('A'+len(codes)-1)) + "\uE000"
	})
	// 4. bold, strike, italic, link
	s = tgBoldRe.ReplaceAllString(s, "<b>$1</b>")
	s = tgStrikeRe.ReplaceAllString(s, "<s>$1</s>")
	s = tgItalicRe.ReplaceAllString(s, "$1<i>$2</i>")
	s = tgLinkRe.ReplaceAllString(s, `<a href="$2">$1</a>`)
	// 5. kembalikan inline code (isi sudah ter-escape)
	for i, c := range codes {
		s = strings.ReplaceAll(s, "\uE000C"+string(rune('A'+i))+"\uE000", "<code>"+c+"</code>")
	}
	// 6. kembalikan code block
	for i, b := range blocks {
		s = strings.ReplaceAll(s, "\uE000B"+string(rune('A'+i))+"\uE000", b)
	}
	return s
}

// markdownToTelegramPlain membuang penanda markdown sederhana (fallback bila
// Telegram menolak HTML).
func markdownToTelegramPlain(src string) string {
	s := tgCodeBlockRe.ReplaceAllString(src, "$2")
	s = tgInlineCodeRe.ReplaceAllString(s, "$1")
	s = tgBoldRe.ReplaceAllString(s, "$1")
	s = tgStrikeRe.ReplaceAllString(s, "$1")
	s = tgItalicRe.ReplaceAllString(s, "${1}$2")
	s = tgLinkRe.ReplaceAllString(s, `$1 ($2)`)
	return s
}
