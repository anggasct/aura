package canvas

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

const (
	MCPAppSandboxAttr = "allow-scripts"
)

type MCPAppResource struct {
	ServerName     string
	URI            string
	MIMEType       string
	HTML           string
	AllowedActions []string
}

type MCPAppProvider interface {
	ReadUIResource(ctx context.Context, serverName, resourceURI string) (MCPAppResource, error)
}

type MCPAppDescriptor struct {
	Server         string   `json:"server"`
	ResourceURI    string   `json:"resource_uri"`
	HTML           string   `json:"html"`
	Sandbox        string   `json:"sandbox"`
	CSP            string   `json:"csp"`
	CSPNonce       string   `json:"csp_nonce"`
	BridgeNonce    string   `json:"bridge_nonce"`
	AllowedActions []string `json:"allowed_actions,omitempty"`
}

func generateEphemeralNonce() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", wrapError(ErrorCodeUnavailable, "generate ephemeral nonce", err)
	}
	return hex.EncodeToString(buf[:]), nil
}

func BuildMCPAppCSP(cspNonce string) string {
	return fmt.Sprintf(
		"default-src 'none'; script-src 'nonce-%s'; img-src data:; style-src 'unsafe-inline'; connect-src 'none'; form-action 'none'; frame-ancestors 'none'; base-uri 'none'",
		cspNonce,
	)
}

func isValidHTMLTagName(tag string) bool {
	if tag == "" {
		return false
	}
	for i := range len(tag) {
		c := tag[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9' && i > 0) || (c == '-' && i > 0) {
			continue
		}
		return false
	}
	return true
}

func isForbiddenMCPTag(tag string) bool {
	if !isValidHTMLTagName(tag) {
		return true
	}
	switch tag {
	case "iframe", "object", "embed", "applet", "base", "link":
		return true
	default:
		return false
	}
}

func isForbiddenMeta(n *html.Node) bool {
	if n.Data != "meta" {
		return false
	}
	for _, attr := range n.Attr {
		if strings.EqualFold(attr.Key, "http-equiv") {
			v := strings.ToLower(strings.TrimSpace(attr.Val))
			if v == "refresh" || v == "content-security-policy" {
				return true
			}
		}
	}
	return false
}

func isDangerousURLScheme(raw string) bool {
	cleaned := strings.ToLower(strings.TrimSpace(raw))
	cleaned = strings.Map(func(r rune) rune {
		if r <= 0x20 {
			return -1
		}
		return r
	}, cleaned)
	return strings.HasPrefix(cleaned, "javascript:") ||
		strings.HasPrefix(cleaned, "vbscript:") ||
		strings.HasPrefix(cleaned, "data:text/html")
}

func isURLAttr(key string) bool {
	switch strings.ToLower(key) {
	case "href", "src", "action", "formaction", "xlink:href", "poster", "data":
		return true
	default:
		return false
	}
}

func sanitizeHTMLNode(n *html.Node, cspNonce string) {
	for child := n.FirstChild; child != nil; {
		next := child.NextSibling
		if child.Type == html.ElementNode {
			tag := strings.ToLower(child.Data)
			if isForbiddenMCPTag(tag) || isForbiddenMeta(child) {
				n.RemoveChild(child)
				child = next
				continue
			}
			if tag == "script" {
				hasSrc := false
				kept := make([]html.Attribute, 0, len(child.Attr)+1)
				for _, attr := range child.Attr {
					k := strings.ToLower(attr.Key)
					if k == "src" {
						hasSrc = true
						break
					}
					if k == "nonce" {
						continue
					}
					kept = append(kept, attr)
				}
				if hasSrc {
					n.RemoveChild(child)
					child = next
					continue
				}
				kept = append(kept, html.Attribute{Key: "nonce", Val: cspNonce})
				child.Attr = kept
				child = next
				continue
			}
			kept := make([]html.Attribute, 0, len(child.Attr))
			for _, attr := range child.Attr {
				if isURLAttr(attr.Key) && isDangerousURLScheme(attr.Val) {
					continue
				}
				if strings.EqualFold(attr.Key, "src") && !strings.HasPrefix(strings.ToLower(strings.TrimSpace(attr.Val)), "data:image/") {
					continue
				}
				kept = append(kept, attr)
			}
			child.Attr = kept
		}
		sanitizeHTMLNode(child, cspNonce)
		child = next
	}
}

func sanitizeHTMLWithAST(rawHTML, cspNonce string) (string, error) {
	bodyCtx := &html.Node{
		Type:     html.ElementNode,
		DataAtom: atom.Body,
		Data:     "body",
	}
	trimmedLower := strings.ToLower(strings.TrimSpace(rawHTML))
	if strings.HasPrefix(trimmedLower, "<!doctype") || strings.HasPrefix(trimmedLower, "<html") {
		doc, err := html.Parse(strings.NewReader(rawHTML))
		if err != nil {
			return "", wrapError(ErrorCodeInvalidSpec, "failed to parse mcp app html", err)
		}
		sanitizeHTMLNode(doc, cspNonce)
		var buf bytes.Buffer
		if err := html.Render(&buf, doc); err != nil {
			return "", wrapError(ErrorCodeInvalidSpec, "failed to render sanitized mcp app html", err)
		}
		return buf.String(), nil
	}
	nodes, err := html.ParseFragment(strings.NewReader(rawHTML), bodyCtx)
	if err != nil {
		return "", wrapError(ErrorCodeInvalidSpec, "failed to parse mcp app html fragment", err)
	}
	root := &html.Node{Type: html.DocumentNode}
	for _, n := range nodes {
		root.AppendChild(n)
	}
	sanitizeHTMLNode(root, cspNonce)
	var buf bytes.Buffer
	for c := root.FirstChild; c != nil; c = c.NextSibling {
		if err := html.Render(&buf, c); err != nil {
			return "", wrapError(ErrorCodeInvalidSpec, "failed to render sanitized mcp app html", err)
		}
	}
	return buf.String(), nil
}

func SanitizeMCPAppHTML(serverName, resourceURI, rawHTML string, allowedActions []string, maxBytes int) (MCPAppDescriptor, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMCPAppMaxHTMLBytes
	}
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(resourceURI)), "ui://") {
		return MCPAppDescriptor{}, errorf(ErrorCodeInvalidSpec, "mcp app resource_uri must use ui:// scheme")
	}
	if strings.TrimSpace(rawHTML) == "" {
		return MCPAppDescriptor{}, errorf(ErrorCodeInvalidSpec, "mcp app html resource must not be empty")
	}
	if len(rawHTML) > maxBytes {
		return MCPAppDescriptor{}, errorf(ErrorCodeInvalidSpec, "mcp app html size %d exceeds limit %d bytes", len(rawHTML), maxBytes)
	}

	cspNonce, err := generateEphemeralNonce()
	if err != nil {
		return MCPAppDescriptor{}, err
	}
	bridgeNonce, err := generateEphemeralNonce()
	if err != nil {
		return MCPAppDescriptor{}, err
	}

	sanitized, err := sanitizeHTMLWithAST(rawHTML, cspNonce)
	if err != nil {
		return MCPAppDescriptor{}, err
	}

	filteredActions := make([]string, 0, len(allowedActions))
	for _, a := range allowedActions {
		trimmed := strings.TrimSpace(a)
		if trimmed == "" || isReservedActionID(trimmed) {
			continue
		}
		filteredActions = append(filteredActions, trimmed)
	}

	return MCPAppDescriptor{
		Server:         strings.TrimSpace(serverName),
		ResourceURI:    strings.TrimSpace(resourceURI),
		HTML:           sanitized,
		Sandbox:        MCPAppSandboxAttr,
		CSP:            BuildMCPAppCSP(cspNonce),
		CSPNonce:       cspNonce,
		BridgeNonce:    bridgeNonce,
		AllowedActions: filteredActions,
	}, nil
}
