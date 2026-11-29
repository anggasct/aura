package discord

import (
	"context"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
)

const maxResumeGatewayURLLen = 256

type ResumeCursor struct {
	SessionID        string
	Sequence         int64
	ResumeGatewayURL string
	ConfigDigest     string
	UpdatedAt        time.Time
}

type ResumeStore interface {
	Save(ctx context.Context, cursor *ResumeCursor) error
	Load(ctx context.Context) (ResumeCursor, bool, error)
	Delete(ctx context.Context) error
}

func normalizeResumeGatewayURL(raw string) (string, error) {
	if raw == "" || len(raw) > maxResumeGatewayURLLen {
		return "", fault.New(ErrorCodeInvalidArgument, "resume gateway url is invalid")
	}
	for i := range len(raw) {
		b := raw[i]
		if b < 0x20 || b == 0x7f || b == ' ' || b == '\\' {
			return "", fault.New(ErrorCodeInvalidArgument, "resume gateway url contains forbidden characters")
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fault.New(ErrorCodeInvalidArgument, "resume gateway url is not parseable")
	}
	if !strings.EqualFold(u.Scheme, "wss") {
		return "", fault.New(ErrorCodeInvalidArgument, "resume gateway url must use wss")
	}
	if u.User != nil || u.Opaque != "" || u.Fragment != "" {
		return "", fault.New(ErrorCodeInvalidArgument, "resume gateway url must not contain userinfo, opaque data, or fragment")
	}
	if u.Path != "" && u.Path != "/" {
		return "", fault.New(ErrorCodeInvalidArgument, "resume gateway url must not contain a non-root path")
	}
	hostname := u.Hostname()
	if hostname == "" {
		return "", fault.New(ErrorCodeInvalidArgument, "resume gateway url must include a host")
	}
	if u.Host != hostname && u.Host != net.JoinHostPort(hostname, "443") {
		return "", fault.New(ErrorCodeInvalidArgument, "resume gateway url uses a disallowed port")
	}
	host := strings.ToLower(hostname)
	if !isAllowedDiscordGatewayHost(host) {
		return "", fault.New(ErrorCodeInvalidArgument, "resume gateway url host is not an allowed discord gateway")
	}
	return "wss://" + host + "/?v=10&encoding=json", nil
}

func isAllowedDiscordGatewayHost(host string) bool {
	if host == "" || strings.HasSuffix(host, ".") || net.ParseIP(host) != nil {
		return false
	}
	if host == "gateway.discord.gg" {
		return true
	}
	const rootSuffix = ".discord.gg"
	if !strings.HasSuffix(host, rootSuffix) {
		return false
	}
	prefix := strings.TrimSuffix(host, rootSuffix)
	const gatewaySuffix = ".gateway"
	if strings.HasSuffix(prefix, gatewaySuffix) {
		region := strings.TrimSuffix(prefix, gatewaySuffix)
		return isSingleGatewayLabel(region)
	}
	return strings.HasPrefix(prefix, "gateway") && isSingleGatewayLabel(prefix)
}

func isSingleGatewayLabel(label string) bool {
	if label == "" || len(label) > 63 {
		return false
	}
	if label[0] == '-' || label[len(label)-1] == '-' || strings.HasPrefix(label, "xn--") {
		return false
	}
	for i := range len(label) {
		b := label[i]
		isLower := b >= 'a' && b <= 'z'
		isDigit := b >= '0' && b <= '9'
		if !isLower && !isDigit && b != '-' {
			return false
		}
	}
	return true
}

func gatewayHostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}
