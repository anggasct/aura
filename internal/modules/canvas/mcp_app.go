package canvas

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

const (
	MCPAppSandboxAttr         = "allow-scripts"
	MCPAppSnapshotSandboxAttr = ""
	MCPAppBridgeMarkerAttr    = "data-aura-mcp-bridge"
	MCPAppBridgeMarkerValue   = "1"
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

func BuildMCPAppSnapshotCSP() string {
	return "default-src 'none'; script-src 'none'; img-src data:; style-src 'unsafe-inline'; connect-src 'none'; form-action 'none'; frame-ancestors 'none'; base-uri 'none'"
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

func isInlineEventHandlerAttr(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	return len(lower) > 2 && strings.HasPrefix(lower, "on")
}

func escapeForInlineScript(raw string) string {
	r := strings.NewReplacer(
		"</", `<\/`,
		"<!--", `<\!--`,
		"\u2028", `\u2028`,
		"\u2029", `\u2029`,
	)
	return r.Replace(raw)
}

func BuildMCPAppBootstrapScript(bridgeNonce string, allowedActions []string) (string, error) {
	trimmedNonce := strings.TrimSpace(bridgeNonce)
	if trimmedNonce == "" {
		return "", errorf(ErrorCodeInvalidSpec, "mcp app bridge_nonce must not be empty")
	}
	actions := allowedActions
	if actions == nil {
		actions = []string{}
	}
	nonceJSON, err := json.Marshal(trimmedNonce)
	if err != nil {
		return "", wrapError(ErrorCodeInvalidSpec, "failed to encode mcp app bridge_nonce", err)
	}
	actionsJSON, err := json.Marshal(actions)
	if err != nil {
		return "", wrapError(ErrorCodeInvalidSpec, "failed to encode mcp app allowed_actions", err)
	}
	raw := fmt.Sprintf(
		`(function(){if(window.__AURA_MCP_BRIDGE__)return;var n=%s;var a=%s;var b=Object.freeze({version:1,allowed_actions:Object.freeze(a.slice()),allowedActions:Object.freeze(a.slice()),postAction:function(id,p){var k=typeof id==="string"?id.trim():"";if(!k)return false;var d=p&&typeof p==="object"&&!Array.isArray(p)?p:{};if(window.AuraMCPBridge&&typeof window.AuraMCPBridge.postAction==="function"){window.AuraMCPBridge.postAction(n,k,JSON.stringify(d));return true;}if(window.webkit&&window.webkit.messageHandlers&&window.webkit.messageHandlers.AuraMCPBridge&&typeof window.webkit.messageHandlers.AuraMCPBridge.postMessage==="function"){window.webkit.messageHandlers.AuraMCPBridge.postMessage({nonce:n,action_id:k,payload:JSON.stringify(d)});return true;}if(typeof navigator!=="undefined"&&navigator.userActivation&&!navigator.userActivation.isActive){return false;}if(window.parent&&window.parent!==window&&typeof window.parent.postMessage==="function"){window.parent.postMessage({type:"aura.mcp_app.interact",bridge_nonce:n,action_id:k,payload:d},"*");return true;}return false;}});Object.defineProperty(window,"__AURA_MCP_BRIDGE__",{value:b,writable:false,configurable:false,enumerable:false});})();`,
		string(nonceJSON),
		string(actionsJSON),
	)
	return escapeForInlineScript(raw), nil
}

func newMCPAppCSPMetaNode(csp string) *html.Node {
	return &html.Node{
		Type:     html.ElementNode,
		DataAtom: atom.Meta,
		Data:     "meta",
		Attr: []html.Attribute{
			{Key: "http-equiv", Val: "Content-Security-Policy"},
			{Key: "content", Val: csp},
		},
	}
}

func newMCPAppBootstrapNode(cspNonce, bootstrapScript string) *html.Node {
	attrs := make([]html.Attribute, 0, 2)
	if strings.TrimSpace(cspNonce) != "" {
		attrs = append(attrs, html.Attribute{Key: "nonce", Val: cspNonce})
	}
	attrs = append(attrs, html.Attribute{Key: MCPAppBridgeMarkerAttr, Val: MCPAppBridgeMarkerValue})
	scriptNode := &html.Node{
		Type:     html.ElementNode,
		DataAtom: atom.Script,
		Data:     "script",
		Attr:     attrs,
	}
	scriptNode.AppendChild(&html.Node{
		Type: html.TextNode,
		Data: bootstrapScript,
	})
	return scriptNode
}

func findFirstElement(root *html.Node, tag string) *html.Node {
	for child := root.FirstChild; child != nil; child = child.NextSibling {
		if child.Type == html.ElementNode && strings.EqualFold(child.Data, tag) {
			return child
		}
		if found := findFirstElement(child, tag); found != nil {
			return found
		}
	}
	return nil
}

func ensureDocumentHead(doc *html.Node) *html.Node {
	if head := findFirstElement(doc, "head"); head != nil {
		return head
	}
	head := &html.Node{
		Type:     html.ElementNode,
		DataAtom: atom.Head,
		Data:     "head",
	}
	if htmlNode := findFirstElement(doc, "html"); htmlNode != nil {
		htmlNode.InsertBefore(head, htmlNode.FirstChild)
		return head
	}
	doc.InsertBefore(head, doc.FirstChild)
	return head
}

func prependHeadNodes(doc, cspMeta, bootstrap *html.Node) {
	head := ensureDocumentHead(doc)
	if bootstrap != nil {
		head.InsertBefore(bootstrap, head.FirstChild)
	}
	if cspMeta != nil {
		head.InsertBefore(cspMeta, head.FirstChild)
	}
}

func sanitizeHTMLNode(n *html.Node, cspNonce string, stripScripts bool) {
	for child := n.FirstChild; child != nil; {
		next := child.NextSibling
		if child.Type == html.CommentNode {
			n.RemoveChild(child)
			child = next
			continue
		}
		if child.Type == html.ElementNode {
			tag := strings.ToLower(child.Data)
			if isForbiddenMCPTag(tag) || isForbiddenMeta(child) {
				n.RemoveChild(child)
				child = next
				continue
			}
			if tag == "script" {
				if stripScripts {
					n.RemoveChild(child)
					child = next
					continue
				}
				hasSrc := false
				kept := make([]html.Attribute, 0, len(child.Attr)+1)
				for _, attr := range child.Attr {
					k := strings.ToLower(attr.Key)
					if k == "src" {
						hasSrc = true
						break
					}
					if k == "nonce" || k == MCPAppBridgeMarkerAttr {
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
				if strings.EqualFold(attr.Key, MCPAppBridgeMarkerAttr) {
					continue
				}
				if isInlineEventHandlerAttr(attr.Key) {
					continue
				}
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
		sanitizeHTMLNode(child, cspNonce, stripScripts)
		child = next
	}
}

func parseAsFullDocument(rawHTML string) (*html.Node, error) {
	trimmedLower := strings.ToLower(strings.TrimSpace(rawHTML))
	if strings.HasPrefix(trimmedLower, "<!doctype") || strings.HasPrefix(trimmedLower, "<html") {
		doc, err := html.Parse(strings.NewReader(rawHTML))
		if err != nil {
			return nil, wrapError(ErrorCodeInvalidSpec, "failed to parse mcp app html", err)
		}
		return doc, nil
	}
	wrapped := "<!doctype html><html><head><meta charset=\"utf-8\"></head><body>" + rawHTML + "</body></html>"
	doc, err := html.Parse(strings.NewReader(wrapped))
	if err != nil {
		return nil, wrapError(ErrorCodeInvalidSpec, "failed to parse mcp app html fragment", err)
	}
	return doc, nil
}

func sanitizeHTMLWithAST(rawHTML, csp, cspNonce, bridgeNonce string, allowedActions []string) (string, error) {
	bootstrapScript, err := BuildMCPAppBootstrapScript(bridgeNonce, allowedActions)
	if err != nil {
		return "", err
	}
	doc, err := parseAsFullDocument(rawHTML)
	if err != nil {
		return "", err
	}
	sanitizeHTMLNode(doc, cspNonce, false)
	cspMeta := newMCPAppCSPMetaNode(csp)
	bootstrapNode := newMCPAppBootstrapNode(cspNonce, bootstrapScript)
	prependHeadNodes(doc, cspMeta, bootstrapNode)
	var buf bytes.Buffer
	if err := html.Render(&buf, doc); err != nil {
		return "", wrapError(ErrorCodeInvalidSpec, "failed to render sanitized mcp app html", err)
	}
	return buf.String(), nil
}

func SanitizeMCPAppSnapshotHTML(rawHTML string) (string, error) {
	if strings.TrimSpace(rawHTML) == "" {
		return "", nil
	}
	doc, err := parseAsFullDocument(rawHTML)
	if err != nil {
		return "", err
	}
	sanitizeHTMLNode(doc, "", true)
	cspMeta := newMCPAppCSPMetaNode(BuildMCPAppSnapshotCSP())
	prependHeadNodes(doc, cspMeta, nil)
	var buf bytes.Buffer
	if err := html.Render(&buf, doc); err != nil {
		return "", wrapError(ErrorCodeInvalidSpec, "failed to render mcp app snapshot html", err)
	}
	return buf.String(), nil
}

func HasValidServerCSP(rawHTML string) bool {
	doc, err := html.Parse(strings.NewReader(rawHTML))
	if err != nil {
		return false
	}
	head := findFirstElement(doc, "head")
	if head == nil {
		return false
	}
	for child := head.FirstChild; child != nil; child = child.NextSibling {
		if child.Type != html.ElementNode || !strings.EqualFold(child.Data, "meta") {
			continue
		}
		var isCSP bool
		var content string
		for _, attr := range child.Attr {
			if strings.EqualFold(attr.Key, "http-equiv") && strings.EqualFold(strings.TrimSpace(attr.Val), "Content-Security-Policy") {
				isCSP = true
			}
			if strings.EqualFold(attr.Key, "content") {
				content = attr.Val
			}
		}
		if isCSP && strings.Contains(content, "connect-src 'none'") && strings.Contains(content, "default-src 'none'") {
			return true
		}
	}
	return false
}

func SanitizeMCPAppHTML(serverName, resourceURI, rawHTML string, allowedActions []string, maxBytes int) (MCPAppDescriptor, error) {
	return sanitizeMCPApp(serverName, resourceURI, rawHTML, allowedActions, maxBytes, "")
}

// sanitizeMCPApp reuses bridgeNonce when one is given, so a stored app keeps accepting its own actions.
func sanitizeMCPApp(serverName, resourceURI, rawHTML string, allowedActions []string, maxBytes int, bridgeNonce string) (MCPAppDescriptor, error) {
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
	if bridgeNonce == "" {
		if bridgeNonce, err = generateEphemeralNonce(); err != nil {
			return MCPAppDescriptor{}, err
		}
	}

	filteredActions := make([]string, 0, len(allowedActions))
	for _, a := range allowedActions {
		trimmed := strings.TrimSpace(a)
		if trimmed == "" || isReservedActionID(trimmed) {
			continue
		}
		filteredActions = append(filteredActions, trimmed)
	}

	csp := BuildMCPAppCSP(cspNonce)
	sanitized, err := sanitizeHTMLWithAST(rawHTML, csp, cspNonce, bridgeNonce, filteredActions)
	if err != nil {
		return MCPAppDescriptor{}, err
	}

	return MCPAppDescriptor{
		Server:         strings.TrimSpace(serverName),
		ResourceURI:    strings.TrimSpace(resourceURI),
		HTML:           sanitized,
		Sandbox:        MCPAppSandboxAttr,
		CSP:            csp,
		CSPNonce:       cspNonce,
		BridgeNonce:    bridgeNonce,
		AllowedActions: filteredActions,
	}, nil
}

type mcpBridgeRateLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	entries map[string][]time.Time
}

func newMCPBridgeRateLimiter(limit int, window time.Duration) *mcpBridgeRateLimiter {
	if limit <= 0 {
		limit = serverMCPBridgeRateLimitPerMin
	}
	if window <= 0 {
		window = serverMCPBridgeRateWindowSeconds * time.Second
	}
	return &mcpBridgeRateLimiter{
		limit:   limit,
		window:  window,
		entries: make(map[string][]time.Time),
	}
}

func (l *mcpBridgeRateLimiter) Allow(key string, now time.Time) bool {
	if l == nil {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.entries == nil {
		l.entries = make(map[string][]time.Time)
	}
	cutoff := now.Add(-l.window)
	if len(l.entries) > 1024 {
		for k, ts := range l.entries {
			kept := ts[:0]
			for _, t := range ts {
				if t.After(cutoff) {
					kept = append(kept, t)
				}
			}
			if len(kept) == 0 {
				delete(l.entries, k)
			} else {
				l.entries[k] = kept
			}
		}
	}
	ts := l.entries[key]
	kept := ts[:0]
	for _, t := range ts {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= l.limit {
		l.entries[key] = kept
		return false
	}
	kept = append(kept, now)
	l.entries[key] = kept
	return true
}
