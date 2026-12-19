package mcp

import (
	"context"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

type UIResource struct {
	ServerName string
	URI        string
	MIMEType   string
	HTML       string
}

func (c *Client) ReadUIResource(ctx context.Context, uri string) (UIResource, error) {
	if c == nil {
		return UIResource{}, Errorf(ErrServerUnavailable, "mcp client is nil")
	}
	trimmed := strings.TrimSpace(uri)
	if !strings.HasPrefix(strings.ToLower(trimmed), "ui://") {
		return UIResource{}, Errorf(ErrConfigInvalid, "mcp ui resource uri must use ui:// scheme")
	}
	c.mu.Lock()
	session := c.session
	timeout := time.Duration(c.cfg.RequestTimeout)
	name := c.cfg.Name
	c.mu.Unlock()
	if session == nil {
		return UIResource{}, Errorf(ErrServerUnavailable, "mcp server %q is not connected", name)
	}
	callCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		callCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	res, err := session.ReadResource(callCtx, &sdk.ReadResourceParams{URI: trimmed})
	if err != nil {
		return UIResource{}, Wrap(ErrServerUnavailable, err, "read mcp ui resource "+trimmed)
	}
	if res == nil || len(res.Contents) == 0 {
		return UIResource{}, Errorf(ErrResultInvalid, "mcp ui resource %q returned empty contents", trimmed)
	}
	for _, content := range res.Contents {
		if content == nil {
			continue
		}
		if strings.TrimSpace(content.Text) != "" {
			return UIResource{
				ServerName: name,
				URI:        trimmed,
				MIMEType:   content.MIMEType,
				HTML:       content.Text,
			}, nil
		}
	}
	return UIResource{}, Errorf(ErrResultInvalid, "mcp ui resource %q has no text html payload", trimmed)
}

func (m *Manager) ReadUIResource(ctx context.Context, serverName, resourceURI string) (UIResource, error) {
	if m == nil || m.cfg == nil {
		return UIResource{}, Errorf(ErrConfigInvalid, "mcp manager is unavailable")
	}
	name := strings.TrimSpace(serverName)
	uri := strings.TrimSpace(resourceURI)
	if name == "" || uri == "" {
		return UIResource{}, Errorf(ErrConfigInvalid, "mcp_server and resource_uri are required")
	}
	if !strings.HasPrefix(strings.ToLower(uri), "ui://") {
		return UIResource{}, Errorf(ErrConfigInvalid, "mcp ui resource_uri must use ui:// scheme")
	}
	serverCfg, ok := m.cfg.FindServer(name)
	if !ok {
		return UIResource{}, Errorf(ErrServerUnavailable, "mcp server %q is not configured", name)
	}
	if !serverCfg.AllowUI {
		return UIResource{}, Errorf(ErrTrustRequired, "mcp server %q does not allow ui resources (allow_ui is false)", name)
	}
	if m.trustRegistry == nil {
		return UIResource{}, Errorf(ErrTrustRequired, "mcp trust registry is unavailable")
	}
	if err := m.requireConfigTrust(ctx, serverCfg); err != nil {
		return UIResource{}, err
	}
	rec, err := m.trustRegistry.GetTrust(ctx, name)
	if err != nil || rec == nil || rec.Decision != TrustDecisionApproved {
		return UIResource{}, Errorf(ErrTrustRequired, "mcp server %q does not have approved trust state for ui resources", name)
	}
	m.mu.Lock()
	client := m.clients[name]
	m.mu.Unlock()
	if client == nil {
		return UIResource{}, Errorf(ErrServerUnavailable, "mcp server %q is not connected", name)
	}
	return client.ReadUIResource(ctx, uri)
}
