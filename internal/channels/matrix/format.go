//go:build matrix_native

package matrix

import (
	"html"
	"net/url"
	"strings"
)

const (
	MatrixHTMLFormat    = "org.matrix.custom.html"
	maxMessageRunes     = 4000
	maxFormattedHTMLCap = 16384
)

type FormattedMessage struct {
	Body          string
	FormattedBody string
	Format        string
}

func FormatMessage(text string) FormattedMessage {
	plain := strings.ReplaceAll(text, "\r\n", "\n")
	rendered := renderSafeMatrixHTML(plain)
	if rendered == "" || len(rendered) > maxFormattedHTMLCap {
		return FormattedMessage{Body: plain}
	}
	return FormattedMessage{
		Body:          plain,
		FormattedBody: rendered,
		Format:        MatrixHTMLFormat,
	}
}

func SplitMessage(text string) []string {
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	runes := []rune(normalized)
	if len(runes) <= maxMessageRunes {
		return []string{normalized}
	}
	var chunks []string
	for len(runes) > 0 {
		if len(runes) <= maxMessageRunes {
			chunks = append(chunks, string(runes))
			break
		}
		cut := maxMessageRunes
		for i := maxMessageRunes - 1; i > maxMessageRunes/2; i-- {
			if runes[i] == '\n' {
				cut = i + 1
				break
			}
		}
		chunks = append(chunks, string(runes[:cut]))
		runes = runes[cut:]
	}
	return chunks
}

func renderSafeMatrixHTML(plain string) string {
	lines := strings.Split(plain, "\n")
	var out strings.Builder
	inCodeBlock := false
	inList := false

	closeList := func() {
		if inList {
			out.WriteString("</ul>")
			inList = false
		}
	}

	for idx, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			closeList()
			if !inCodeBlock {
				inCodeBlock = true
				out.WriteString("<pre><code>")
			} else {
				inCodeBlock = false
				out.WriteString("</code></pre>")
			}
			continue
		}
		if inCodeBlock {
			out.WriteString(html.EscapeString(line))
			out.WriteByte('\n')
			continue
		}
		if after, ok := strings.CutPrefix(trimmed, "- "); ok {
			if !inList {
				inList = true
				out.WriteString("<ul>")
			}
			out.WriteString("<li>")
			out.WriteString(renderInlineSafeHTML(after))
			out.WriteString("</li>")
			continue
		}
		closeList()
		if after, ok := strings.CutPrefix(trimmed, "> "); ok {
			out.WriteString("<blockquote>")
			out.WriteString(renderInlineSafeHTML(after))
			out.WriteString("</blockquote>")
			continue
		}
		out.WriteString(renderInlineSafeHTML(line))
		if idx < len(lines)-1 {
			out.WriteString("<br />")
		}
	}
	closeList()
	if inCodeBlock {
		out.WriteString("</code></pre>")
	}
	return out.String()
}

func renderInlineSafeHTML(line string) string {
	var out strings.Builder
	i := 0
	for i < len(line) {
		if line[i] == '`' {
			end := strings.IndexByte(line[i+1:], '`')
			if end >= 0 {
				code := line[i+1 : i+1+end]
				out.WriteString("<code>")
				out.WriteString(html.EscapeString(code))
				out.WriteString("</code>")
				i += end + 2
				continue
			}
		}
		if i+1 < len(line) && line[i] == '*' && line[i+1] == '*' {
			end := strings.Index(line[i+2:], "**")
			if end > 0 {
				bold := line[i+2 : i+2+end]
				out.WriteString("<strong>")
				out.WriteString(html.EscapeString(bold))
				out.WriteString("</strong>")
				i += end + 4
				continue
			}
		}
		if line[i] == '[' {
			if label, href, nextIdx, ok := parseMarkdownLink(line, i); ok {
				if isSafeMatrixLink(href) {
					out.WriteString(`<a href="`)
					out.WriteString(html.EscapeString(href))
					out.WriteString(`">`)
					out.WriteString(html.EscapeString(label))
					out.WriteString(`</a>`)
				} else {
					out.WriteString(html.EscapeString(label))
				}
				i = nextIdx
				continue
			}
		}
		out.WriteString(html.EscapeString(line[i : i+1]))
		i++
	}
	return out.String()
}

func parseMarkdownLink(s string, start int) (label, href string, nextIdx int, ok bool) {
	closeBracket := strings.IndexByte(s[start+1:], ']')
	if closeBracket <= 0 {
		return "", "", 0, false
	}
	openParenIdx := start + 1 + closeBracket + 1
	if openParenIdx >= len(s) || s[openParenIdx] != '(' {
		return "", "", 0, false
	}
	closeParen := strings.IndexByte(s[openParenIdx+1:], ')')
	if closeParen <= 0 {
		return "", "", 0, false
	}
	label = s[start+1 : start+1+closeBracket]
	href = strings.TrimSpace(s[openParenIdx+1 : openParenIdx+1+closeParen])
	return label, href, openParenIdx + 1 + closeParen + 1, true
}

func isSafeMatrixLink(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	return (scheme == "https" || scheme == "mailto") && u.Host != "" || (scheme == "mailto" && u.Opaque != "")
}
