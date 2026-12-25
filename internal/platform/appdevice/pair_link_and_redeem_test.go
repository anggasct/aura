package appdevice_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/anggasct/aura/internal/platform/appdevice"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
)

func TestBuildPairingLinksDirectAndPhoneForms(t *testing.T) {
	t.Parallel()

	longMultiByteName := strings.Repeat("🔥日本", 10)
	links := appdevice.BuildPairingLinks(&appdevice.PairingLinkInput{
		Code:                 "abcdefgh-0123456789abcdef",
		Fingerprint:          "sha256:deadbeef",
		Role:                 appdevice.RoleCompanion,
		IncludeMesh:          false,
		PublicBaseURL:        "http://127.0.0.1:8285",
		RelayEnabled:         true,
		RelayURL:             "wss://aura-relay.kirana.dev",
		RelayRouteID:         "route12345678",
		RelayStaticX25519B64: "rpk-test-value",
		OfficialServicesHost: "aura-relay.kirana.dev",
		ComputerName:         longMultiByteName,
	})
	if !links.PhoneReady || links.TransportMode != "relay" {
		t.Fatalf("unexpected links metadata: %+v", links)
	}
	if !strings.HasPrefix(links.Link, "https://aura-relay.kirana.dev/p#") {
		t.Fatalf("expected official /p# phone link, got %q", links.Link)
	}
	parsedLink, err := url.Parse(links.Link)
	if err != nil {
		t.Fatalf("parse phone link: %v", err)
	}
	if parsedLink.RawQuery != "" {
		t.Fatalf("phone link must keep parameters in fragment, not query: %q", links.Link)
	}
	fragQ, err := url.ParseQuery(parsedLink.Fragment)
	if err != nil {
		t.Fatalf("parse fragment query: %v", err)
	}
	if fragQ.Get("relay") != "wss://aura-relay.kirana.dev" || fragQ.Get("route") != "route12345678" || fragQ.Get("rpk") != "rpk-test-value" {
		t.Fatalf("missing relay params in phone link fragment: %v", fragQ)
	}
	if fragQ.Get("url") != "https://route12345678.relay.aura.internal" {
		t.Fatalf("unexpected phone link url: %q", fragQ.Get("url"))
	}
	gotName := fragQ.Get("name")
	if gotName == "" || len(gotName) > appdevice.MaxPairingComputerNameBytes || !utf8.ValidString(gotName) {
		t.Fatalf("truncated computer name invalid: %q (bytes=%d valid=%v)", gotName, len(gotName), utf8.ValidString(gotName))
	}

	if strings.Contains(links.URI, ".relay.aura.internal") || strings.Contains(links.URI, "relay=") {
		t.Fatalf("other-device URI must stay direct and omit relay internals: %q", links.URI)
	}
	parsedURI, err := url.Parse(links.URI)
	if err != nil {
		t.Fatalf("parse direct URI: %v", err)
	}
	if parsedURI.Query().Get("url") != "http://127.0.0.1:8285" {
		t.Fatalf("direct URI url = %q, want http://127.0.0.1:8285", parsedURI.Query().Get("url"))
	}

	noOfficial := appdevice.BuildPairingLinks(&appdevice.PairingLinkInput{
		Code:                 "abcdefgh-0123456789abcdef",
		Fingerprint:          "sha256:deadbeef",
		PublicBaseURL:        "http://127.0.0.1:8285",
		RelayEnabled:         true,
		RelayURL:             "wss://self.relay.example",
		RelayRouteID:         "route12345678",
		RelayStaticX25519B64: "rpk-test-value",
		OfficialServicesHost: "",
		ComputerName:         "Studio",
	})
	if !strings.HasPrefix(noOfficial.Link, "aura://pair?") || !strings.Contains(noOfficial.Link, "relay=wss") {
		t.Fatalf("without official host phone link must use aura://pair with relay params: %q", noOfficial.Link)
	}

	plainHTTP := appdevice.BuildPairingLinks(&appdevice.PairingLinkInput{
		Code:          "abcdefgh-0123456789abcdef",
		PublicBaseURL: "http://192.168.1.50:8285",
		RelayEnabled:  false,
	})
	if plainHTTP.PhoneReady {
		t.Fatalf("plain http address must not be phone_ready: %+v", plainHTTP)
	}

	ownPhoneAddr := appdevice.BuildPairingLinks(&appdevice.PairingLinkInput{
		Code:          "abcdefgh-0123456789abcdef",
		PublicBaseURL: "http://127.0.0.1:8285",
		PhoneAddress:  "https://phone.example.com",
		RelayEnabled:  false,
	})
	if !ownPhoneAddr.PhoneReady || !strings.Contains(ownPhoneAddr.Link, "url=https%3A%2F%2Fphone.example.com") {
		t.Fatalf("phone_address must be phone_ready and carried in phone link: %+v", ownPhoneAddr)
	}
	if !strings.Contains(ownPhoneAddr.URI, "url=http%3A%2F%2F127.0.0.1%3A8285") {
		t.Fatalf("direct URI must preserve public_base_url: %+v", ownPhoneAddr)
	}
}

func TestRedeemPairingCodeConcurrentAndRetentionErrors(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	db, err := dbsqlite.Open(ctx, t.TempDir()+"/appdevice.db", dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	migrations, err := dbsqlite.History(durablesqlite.Schema(), appdevice.Schema())
	if err != nil {
		t.Fatalf("migrations history: %v", err)
	}
	if err := dbsqlite.Migrate(ctx, db, migrations); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	identity, err := appdevice.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}

	now := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	cards := durablesqlite.NewApprovalCardStore(db)
	store := appdevice.NewStore(&appdevice.StoreOptions{
		DB:             db,
		Identity:       identity,
		ApprovalCards:  cards,
		Clock:          clock,
		MaxDevices:     16,
		PairingCodeTTL: 5 * time.Minute,
	})

	usedCode, _, err := store.CreatePairingCode(ctx, principal.OwnerID, "cli:owner")
	if err != nil {
		t.Fatalf("CreatePairingCode used: %v", err)
	}

	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i := range 2 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			pub, _, _ := ed25519.GenerateKey(rand.Reader)
			_, rErr := store.RedeemPairingCode(ctx, &appdevice.RedeemPairingRequest{
				SetupCode:             usedCode,
				DeviceName:            fmt.Sprintf("Phone-%d", idx),
				Platform:              appdevice.PlatformAndroid,
				PublicKeyAlg:          appdevice.KeyAlgEd25519,
				PublicKeyB64:          base64.StdEncoding.EncodeToString(pub),
				RequestedCapabilities: []string{appdevice.CapabilityChat},
			})
			results <- rErr
		}(i)
	}
	wg.Wait()
	close(results)

	successes := 0
	usedErrors := 0
	for rErr := range results {
		switch {
		case rErr == nil:
			successes++
		case fault.HasCode(rErr, appdevice.ErrorCodePairingUsed):
			usedErrors++
		default:
			t.Fatalf("unexpected concurrent redeem error: %v", rErr)
		}
	}
	if successes != 1 || usedErrors != 1 {
		t.Fatalf("concurrent redeem outcomes: successes=%d usedErrors=%d, want 1/1", successes, usedErrors)
	}

	expiredCode, _, err := store.CreatePairingCode(ctx, principal.OwnerID, "cli:owner")
	if err != nil {
		t.Fatalf("CreatePairingCode expired: %v", err)
	}
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	pubB64 := base64.StdEncoding.EncodeToString(pub)

	if _, err := store.RedeemPairingCode(ctx, &appdevice.RedeemPairingRequest{
		SetupCode:             "zzzzzzzz-0123456789abcdef",
		DeviceName:            "Unknown",
		Platform:              appdevice.PlatformAndroid,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          pubB64,
		RequestedCapabilities: []string{appdevice.CapabilityChat},
	}); !fault.HasCode(err, appdevice.ErrorCodePairingInvalid) {
		t.Fatalf("unknown code err = %v, want pairing_code_invalid", err)
	}

	advance(10 * time.Minute)
	if _, err := store.ScrubExpired(ctx); err != nil {
		t.Fatalf("ScrubExpired at +10m: %v", err)
	}

	if _, err := store.RedeemPairingCode(ctx, &appdevice.RedeemPairingRequest{
		SetupCode:             usedCode,
		DeviceName:            "Late Reuse",
		Platform:              appdevice.PlatformAndroid,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          pubB64,
		RequestedCapabilities: []string{appdevice.CapabilityChat},
	}); !fault.HasCode(err, appdevice.ErrorCodePairingUsed) {
		t.Fatalf("used code after scrub err = %v, want pairing_code_used", err)
	}
	if _, err := store.RedeemPairingCode(ctx, &appdevice.RedeemPairingRequest{
		SetupCode:             expiredCode,
		DeviceName:            "Late Expired",
		Platform:              appdevice.PlatformAndroid,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          pubB64,
		RequestedCapabilities: []string{appdevice.CapabilityChat},
	}); !fault.HasCode(err, appdevice.ErrorCodePairingExpired) {
		t.Fatalf("expired code after scrub err = %v, want pairing_code_expired", err)
	}

	advance(25 * time.Hour)
	if _, err := store.ScrubExpired(ctx); err != nil {
		t.Fatalf("ScrubExpired at +25h: %v", err)
	}
	if _, err := store.RedeemPairingCode(ctx, &appdevice.RedeemPairingRequest{
		SetupCode:             expiredCode,
		DeviceName:            "Purged",
		Platform:              appdevice.PlatformAndroid,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          pubB64,
		RequestedCapabilities: []string{appdevice.CapabilityChat},
	}); !fault.HasCode(err, appdevice.ErrorCodePairingInvalid) {
		t.Fatalf("purged code after 24h err = %v, want pairing_code_invalid", err)
	}

	var firstDevID string
	for i := range 16 {
		devPub, _, _ := ed25519.GenerateKey(rand.Reader)
		dev, _, bErr := store.CreateBootstrapOwnerDevice(ctx, &appdevice.BootstrapOwnerDeviceRequest{
			OwnerID:      principal.OwnerID,
			DeviceName:   fmt.Sprintf("Device %d", i),
			Platform:     appdevice.PlatformAndroid,
			PublicKeyAlg: appdevice.KeyAlgEd25519,
			PublicKeyB64: base64.StdEncoding.EncodeToString(devPub),
		})
		if bErr != nil {
			t.Fatalf("CreateBootstrapOwnerDevice %d: %v", i, bErr)
		}
		if i == 0 {
			firstDevID = dev.ID
		}
	}
	if _, _, err := store.CreatePairingCode(ctx, principal.OwnerID, "cli:owner"); !fault.HasCode(err, appdevice.ErrorCodeDeviceLimit) {
		t.Fatalf("CreatePairingCode at 16 active devices err = %v, want device_limit", err)
	}
	if _, err := store.RevokeDevice(ctx, firstDevID); err != nil {
		t.Fatalf("RevokeDevice: %v", err)
	}
	if _, _, err := store.CreatePairingCode(ctx, principal.OwnerID, "cli:owner"); err != nil {
		t.Fatalf("CreatePairingCode after revoking one device failed: %v", err)
	}
}

func TestMigrationV139ToV140PreservesExistingDevices(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	db, err := dbsqlite.Open(ctx, t.TempDir()+"/upgrade.db", dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	all, err := dbsqlite.History(durablesqlite.Schema(), appdevice.Schema())
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	v140Idx := -1
	for i := range all {
		if all[i].Version == 140 {
			v140Idx = i
			break
		}
	}
	if v140Idx < 1 {
		t.Fatalf("v140 migration not found in history: %+v", all)
	}
	if err := dbsqlite.Migrate(ctx, db, all[:v140Idx]); err != nil {
		t.Fatalf("migrate to pre-v140: %v", err)
	}

	nowStr := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC).Format("2006-01-02T15:04:05.000000000Z")
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := db.ExecContext(ctx, `
		INSERT INTO app_device (
			id, owner_id, principal_id, principal_class, name, platform,
			public_key_alg, public_key_b64, capabilities_json,
			secret_sha256, prev_secret_sha256, prev_secret_expires_at, last_rotate_key,
			credential_version, push_provider, push_target, push_environment,
			paired_at, last_seen_at, idle_expires_at, revoked_at
		) VALUES (
			'dev123456789', ?, ?, 'owner', 'Legacy Pixel', 'android',
			'ed25519', ?, '["chat"]',
			?, '', '', '',
			1, '', '', '',
			?, ?, ?, ''
		)`,
		principal.OwnerID,
		principal.OwnerID,
		base64.StdEncoding.EncodeToString(pub),
		strings.Repeat("a", 64),
		nowStr, nowStr, time.Date(2027, 1, 24, 12, 0, 0, 0, time.UTC).Format("2006-01-02T15:04:05.000000000Z"),
	); err != nil {
		t.Fatalf("seed pre-v140 device: %v", err)
	}

	if err := dbsqlite.Migrate(ctx, db, all); err != nil {
		t.Fatalf("migrate to v140: %v", err)
	}

	store := appdevice.NewStore(&appdevice.StoreOptions{DB: db})
	devs, err := store.ListDevices(ctx, principal.OwnerID)
	if err != nil {
		t.Fatalf("ListDevices after v140 upgrade: %v", err)
	}
	if len(devs) != 1 || devs[0].ID != "dev123456789" || devs[0].Name != "Legacy Pixel" || devs[0].Via != "" {
		t.Fatalf("upgraded device mismatch: %+v", devs)
	}
	if err := store.UpdateDeviceVia(ctx, "dev123456789", appdevice.PairingViaRelay); err != nil {
		t.Fatalf("UpdateDeviceVia: %v", err)
	}
	updated, found, err := store.GetDevice(ctx, "dev123456789")
	if err != nil || !found || updated.Via != appdevice.PairingViaRelay {
		t.Fatalf("updated device via = %+v found=%v err=%v", updated, found, err)
	}
}
