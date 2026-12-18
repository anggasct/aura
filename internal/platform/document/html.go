package document

import (
	"bytes"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
)

func ExtractHTML(raw []byte) string {
	if len(raw) == 0 {
		return ""
	}
	node, err := html.Parse(bytes.NewReader(raw))
	if err != nil {
		return ""
	}
	renderer := &htmlRenderer{maxBytes: MaxSourceBytes}
	renderer.renderChildren(node)
	out := strings.ToValidUTF8(strings.TrimSpace(compactBlankLines(string(renderer.out))), "\uFFFD")
	if len(out) > MaxSourceBytes {
		return out[:runeBoundary(out, MaxSourceBytes)]
	}
	return out
}

func runeBoundary(text string, limit int) int {
	if limit >= len(text) {
		return len(text)
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return cut
}

type htmlRenderer struct {
	out              []byte
	maxBytes         int
	afterInlineClose bool
}

func (r *htmlRenderer) renderChildren(node *html.Node) {
	for child := node.FirstChild; child != nil && len(r.out) < r.maxBytes; child = child.NextSibling {
		r.renderNode(child)
	}
}

func (r *htmlRenderer) renderNode(node *html.Node) {
	if len(r.out) >= r.maxBytes {
		return
	}
	switch node.Type {
	case html.CommentNode, html.DoctypeNode:
		return
	case html.TextNode:
		r.text(node.Data)
		return
	case html.ElementNode:
	default:
		r.renderChildren(node)
		return
	}
	if htmlDroppedElement(node) {
		return
	}
	switch node.Data {
	case "h1", "h2", "h3", "h4", "h5", "h6":
		r.ensureBlock()
		r.write(strings.Repeat("#", int(node.Data[1]-'0')) + " ")
		r.renderChildren(node)
		r.ensureBlock()
	case "p", "div", "section", "article", "header", "footer", "nav", "aside", "main", "figure", "figcaption", "dd", "dt", "summary", "form", "fieldset":
		r.ensureBlock()
		r.renderChildren(node)
		r.ensureBlock()
	case "br":
		r.write("\n")
	case "hr":
		r.ensureBlock()
		r.write("---")
		r.ensureBlock()
	case "ul", "ol", "dl":
		r.ensureBlock()
		r.renderChildren(node)
		r.ensureBlock()
	case "li":
		r.ensureLine()
		r.write("- ")
		r.renderChildren(node)
		r.write("\n")
	case "blockquote":
		r.ensureBlock()
		r.write("> ")
		r.renderChildren(node)
		r.ensureBlock()
	case "pre":
		r.ensureBlock()
		r.write("```\n")
		r.writeRawText(node)
		r.write("\n```")
		r.ensureBlock()
	case "code":
		r.openInline("`")
		r.renderChildren(node)
		r.closeInline("`")
	case "strong", "b":
		r.openInline("**")
		r.renderChildren(node)
		r.closeInline("**")
	case "em", "i":
		r.openInline("*")
		r.renderChildren(node)
		r.closeInline("*")
	case "a":
		r.openInline("[")
		r.renderChildren(node)
		r.closeInline("]")
		if href := htmlAttr(node, "href"); href != "" {
			r.write("(" + href + ")")
			r.afterInlineClose = true
		}
	default:
		r.renderChildren(node)
	}
}

func (r *htmlRenderer) text(text string) {
	collapsed := strings.Join(strings.Fields(text), " ")
	if collapsed == "" {
		if text != "" && r.afterInlineClose && !r.endsWithSpace() {
			r.write(" ")
			r.afterInlineClose = false
		}
		return
	}
	if r.afterInlineClose && !r.endsWithSpace() && startsWithWord(collapsed) {
		r.write(" ")
	}
	r.afterInlineClose = false
	r.write(collapsed)
	r.write(" ")
}

func (r *htmlRenderer) openInline(marker string) {
	r.afterInlineClose = false
	r.write(marker)
}

func (r *htmlRenderer) closeInline(marker string) {
	r.out = bytes.TrimRight(r.out, " ")
	r.write(marker)
	r.afterInlineClose = true
}

func (r *htmlRenderer) writeRawText(node *html.Node) {
	if len(r.out) >= r.maxBytes {
		return
	}
	if node.Type == html.TextNode {
		r.write(node.Data)
		return
	}
	if node.Type == html.ElementNode && htmlDroppedElement(node) {
		return
	}
	for child := node.FirstChild; child != nil && len(r.out) < r.maxBytes; child = child.NextSibling {
		r.writeRawText(child)
	}
}

func (r *htmlRenderer) write(text string) {
	if len(r.out) >= r.maxBytes {
		return
	}
	remaining := r.maxBytes - len(r.out)
	if len(text) > remaining {
		text = text[:runeBoundary(text, remaining)]
	}
	r.out = append(r.out, text...)
}

func (r *htmlRenderer) endsWithSpace() bool {
	return bytes.HasSuffix(r.out, []byte(" ")) || bytes.HasSuffix(r.out, []byte("\n"))
}

func (r *htmlRenderer) ensureBlock() {
	if len(r.out) == 0 {
		return
	}
	r.afterInlineClose = false
	if bytes.HasSuffix(r.out, []byte("\n\n")) {
		return
	}
	if bytes.HasSuffix(r.out, []byte("\n")) {
		r.write("\n")
		return
	}
	r.write("\n\n")
}

func (r *htmlRenderer) ensureLine() {
	r.afterInlineClose = false
	if len(r.out) == 0 || bytes.HasSuffix(r.out, []byte("\n")) {
		return
	}
	r.write("\n")
}

func startsWithWord(text string) bool {
	first, _ := utf8.DecodeRuneInString(text)
	return unicode.IsLetter(first) || unicode.IsDigit(first)
}

func htmlAttr(node *html.Node, key string) string {
	for _, attr := range node.Attr {
		if attr.Key == key {
			return attr.Val
		}
	}
	return ""
}

func htmlDroppedElement(node *html.Node) bool {
	switch node.Data {
	case "script", "style", "noscript", "template", "head", "title", "meta", "link", "iframe", "svg", "canvas", "object", "embed", "input", "textarea":
		return true
	}
	for _, attr := range node.Attr {
		switch attr.Key {
		case "hidden":
			return true
		case "aria-hidden":
			if strings.EqualFold(strings.TrimSpace(attr.Val), "true") {
				return true
			}
		case "style":
			if htmlHiddenStyle(attr.Val) {
				return true
			}
		}
	}
	return false
}

func htmlHiddenStyle(style string) bool {
	for declaration := range strings.SplitSeq(style, ";") {
		name, value, found := strings.Cut(declaration, ":")
		if !found {
			continue
		}
		name = strings.ToLower(strings.TrimSpace(name))
		value = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(strings.ToLower(value)), "!important"))
		switch name {
		case "display":
			if value == "none" {
				return true
			}
		case "visibility":
			if value == "hidden" || value == "collapse" {
				return true
			}
		case "opacity":
			if htmlZeroNumber(strings.TrimSuffix(value, "%")) {
				return true
			}
		case "font-size":
			if htmlZeroLength(value) {
				return true
			}
		}
	}
	return false
}

func htmlZeroNumber(value string) bool {
	number, err := strconv.ParseFloat(value, 64)
	return err == nil && number == 0
}

func htmlZeroLength(value string) bool {
	end := 0
	for end < len(value) && (value[end] == '.' || value[end] == '+' || (value[end] >= '0' && value[end] <= '9')) {
		end++
	}
	return end > 0 && htmlZeroNumber(value[:end])
}

func compactBlankLines(text string) string {
	lines := strings.Split(text, "\n")
	collapsed := make([]string, 0, len(lines))
	blank := false
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			blank = true
			continue
		}
		if blank && len(collapsed) > 0 {
			collapsed = append(collapsed, "")
		}
		blank = false
		collapsed = append(collapsed, strings.TrimRight(line, " \t"))
	}
	return strings.Join(collapsed, "\n")
}
