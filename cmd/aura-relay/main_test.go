package main

import (
	"bytes"
	"testing"
)

func TestParseConfigFlags(t *testing.T) {
	t.Parallel()

	var errBuf bytes.Buffer
	cfg, level, format, err := parseConfig([]string{
		"--public-host", "old.relay.example.com",
		"--public-host", "new.relay.example.com",
		"--client-ip-header", "CF-Connecting-IP",
		"--trusted-proxies", "127.0.0.1/32,172.17.0.0/16",
		"--trusted-proxies", "::1/128",
		"--app-url", "https://github.com/anggasct/aura/releases/latest/download/aura-mobile.apk",
		"--app-cert-sha256", "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff",
		"--app-cert-sha256", "AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99",
		"--log-level", "warn",
		"--log-format", "text",
	}, &errBuf)
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	if len(cfg.PublicHosts) != 2 || cfg.PublicHosts[0] != "old.relay.example.com" || cfg.PublicHosts[1] != "new.relay.example.com" {
		t.Fatalf("PublicHosts = %v", cfg.PublicHosts)
	}
	if cfg.ClientIPHeader != "CF-Connecting-IP" {
		t.Fatalf("ClientIPHeader = %q", cfg.ClientIPHeader)
	}
	if len(cfg.TrustedProxies) != 3 {
		t.Fatalf("TrustedProxies = %v", cfg.TrustedProxies)
	}
	if len(cfg.AppCertSHA256) != 2 {
		t.Fatalf("AppCertSHA256 = %v", cfg.AppCertSHA256)
	}
	if level != "warn" || format != "text" {
		t.Fatalf("log = %s/%s", level, format)
	}
}

func TestParseConfigRejectsLegacyAndUnsafeProxyFlags(t *testing.T) {
	t.Parallel()

	var errBuf bytes.Buffer
	if _, _, _, err := parseConfig([]string{
		"--public-host", "relay.example.com",
		"--trust-proxy-headers",
	}, &errBuf); err == nil {
		t.Fatal("expected legacy --trust-proxy-headers flag to be rejected")
	}

	errBuf.Reset()
	if _, _, _, err := parseConfig([]string{
		"--public-host", "relay.example.com",
		"--client-ip-header", "CF-Connecting-IP",
	}, &errBuf); err == nil {
		t.Fatal("expected --client-ip-header without --trusted-proxies to fail validation")
	}

	errBuf.Reset()
	if _, _, _, err := parseConfig([]string{
		"--public-host", "relay.example.com",
		"--push-credentials", "/run/secrets/fcm.json",
	}, &errBuf); err == nil {
		t.Fatal("expected --push-credentials without --push-secret-file to fail validation")
	}

	errBuf.Reset()
	cfg, _, _, err := parseConfig([]string{
		"--public-host", "relay.example.com",
		"--push-credentials", "/run/secrets/fcm.json",
		"--push-secret-file", "/run/secrets/push-handle.key",
		"--push-global-per-minute", "5000",
	}, &errBuf)
	if err != nil {
		t.Fatalf("parseConfig with push flags: %v", err)
	}
	if cfg.PushCredentialsFile != "/run/secrets/fcm.json" || cfg.PushSecretFile != "/run/secrets/push-handle.key" || cfg.PushGlobalPerMinute != 5000 {
		t.Fatalf("unexpected push config: %+v", cfg)
	}
}
