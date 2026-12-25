package bot

import (
	"html"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	telegramMaxRunes = 4096
	aiBodyMaxRunes   = 3700
	truncatedSuffix  = "\n\n(обрезано)"
)

var (
	reInlineCode = regexp.MustCompile("`([^`\n]+)`")
	reBold       = regexp.MustCompile(`\*\*([^\n*][^\n]*?)\*\*`)
	reItalic     = regexp.MustCompile(`(^|[\s(])\*([^\s*][^\n*]*?)\*([\s.,!?:;)]|$)`)
	reLink       = regexp.MustCompile(`\[([^\]\n]+)\]\((https?://[^\s)]+)\)`)
)

func formatAIResponseHTML(modelLabel, body, note string) string {
	trimmed := truncateRunes(strings.TrimSpace(body), aiBodyMaxRunes)
	rendered := markdownToTelegramHTML(trimmed)

	var sb strings.Builder
	sb.WriteString("<b>")
	sb.WriteString(html.EscapeString(modelLabel))
	sb.WriteString("</b>\n\n")
	sb.WriteString(rendered)

	if strings.TrimSpace(note) != "" {
		sb.WriteString("\n\n<i>")
		sb.WriteString(html.EscapeString(strings.TrimSpace(note)))
		sb.WriteString("</i>")
	}

	return sb.String()
}

func formatAIResponsePlain(modelLabel, body, note string) string {
	var sb strings.Builder
	sb.WriteString(modelLabel)
	sb.WriteString("\n\n")
	sb.WriteString(strings.TrimSpace(body))

	if strings.TrimSpace(note) != "" {
		sb.WriteString("\n\n")
		sb.WriteString(strings.TrimSpace(note))
	}

	return truncateRunes(sb.String(), telegramMaxRunes)
}

func truncateRunes(s string, maxRunes int) string {
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}

	suffixRunes := utf8.RuneCountInString(truncatedSuffix)
	limit := max(maxRunes-suffixRunes, 0)

	var cut int

	count := 0

	for idx := range s {
		if count == limit {
			cut = idx

			break
		}

		count++
	}

	if cut == 0 && limit > 0 {
		return s
	}

	return strings.TrimRight(s[:cut], " \t\n") + truncatedSuffix
}

func markdownToTelegramHTML(md string) string {
	lines := strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n")

	var (
		out      strings.Builder
		inCode   bool
		codeBuf  strings.Builder
		firstOut = true
	)

	writeSep := func() {
		if !firstOut {
			out.WriteByte('\n')
		}

		firstOut = false
	}

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)

		if strings.HasPrefix(trimmed, "```") {
			if !inCode {
				inCode = true

				codeBuf.Reset()
			} else {
				writeSep()
				out.WriteString("<pre><code>")
				out.WriteString(html.EscapeString(strings.TrimSuffix(codeBuf.String(), "\n")))
				out.WriteString("</code></pre>")

				inCode = false
			}

			continue
		}

		if inCode {
			codeBuf.WriteString(line)
			codeBuf.WriteByte('\n')

			continue
		}

		writeSep()
		out.WriteString(renderInlineLine(line))
	}

	if inCode {
		writeSep()
		out.WriteString("<pre><code>")
		out.WriteString(html.EscapeString(strings.TrimSuffix(codeBuf.String(), "\n")))
		out.WriteString("</code></pre>")
	}

	return out.String()
}

func renderInlineLine(line string) string {
	if heading, ok := stripHeading(line); ok {
		return "<b>" + renderInlineText(heading) + "</b>"
	}

	return renderInlineText(line)
}

func stripHeading(line string) (string, bool) {
	trimmed := strings.TrimLeft(line, " ")
	hashes := 0

	for hashes < len(trimmed) && hashes < 6 && trimmed[hashes] == '#' {
		hashes++
	}

	if hashes == 0 || hashes >= len(trimmed) || trimmed[hashes] != ' ' {
		return "", false
	}

	text := strings.TrimSpace(trimmed[hashes+1:])
	if text == "" {
		return "", false
	}

	return text, true
}

func renderInlineText(text string) string {
	var placeholders []string

	stash := func(htmlSnippet string) string {
		idx := len(placeholders)
		placeholders = append(placeholders, htmlSnippet)

		return "\x00PH" + strconv.Itoa(idx) + "\x00"
	}

	work := reInlineCode.ReplaceAllStringFunc(text, func(m string) string {
		sub := reInlineCode.FindStringSubmatch(m)

		return stash("<code>" + html.EscapeString(sub[1]) + "</code>")
	})

	work = reLink.ReplaceAllStringFunc(work, func(m string) string {
		sub := reLink.FindStringSubmatch(m)

		return stash(`<a href="` + html.EscapeString(sub[2]) + `">` + html.EscapeString(sub[1]) + `</a>`)
	})

	escaped := html.EscapeString(work)

	escaped = reBold.ReplaceAllString(escaped, "<b>$1</b>")
	escaped = reItalic.ReplaceAllString(escaped, "${1}<i>${2}</i>${3}")

	for idx, snippet := range placeholders {
		token := "\x00PH" + strconv.Itoa(idx) + "\x00"
		escaped = strings.ReplaceAll(escaped, token, snippet)
	}

	return escaped
}
