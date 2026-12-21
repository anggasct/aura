package appdevice_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/appdevice"
	durablesqlite "github.com/anggasct/aura/internal/platform/durable/sqlite"
	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
	dbsqlite "github.com/anggasct/aura/internal/platform/sqlite"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func openPersistentAppDeviceStore(
	t *testing.T,
	dbPath, dataDir string,
	clock func() time.Time,
	hasPasskey func(ctx context.Context, deviceID string) (bool, error),
) (*sql.DB, *appdevice.Store) {
	t.Helper()
	db, err := dbsqlite.Open(t.Context(), dbPath, dbsqlite.Options{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	id, err := appdevice.LoadOrCreateIdentity(dataDir)
	if err != nil {
		_ = db.Close()
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	st := appdevice.NewStore(&appdevice.StoreOptions{
		DB:                 db,
		Identity:           id,
		ApprovalCards:      durablesqlite.NewApprovalCardStore(db),
		Clock:              clock,
		HasPasskeyEnrolled: hasPasskey,
	})
	return db, st
}

func countTableRows(t *testing.T, db *sql.DB, table string) int {
	t.Helper()
	var n int
	if err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM `+table).Scan(&n); err != nil {
		t.Fatalf("count %s: %v", table, err)
	}
	return n
}

func TestFormatBrowserLabelAndMaskClientIPPrefix(t *testing.T) {
	t.Parallel()

	labelCases := []struct {
		name string
		ua   string
		want string
	}{
		{name: "empty", ua: "", want: "Web Browser"},
		{name: "chrome macos", ua: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 Chrome/125.0.0.0 Safari/537.36", want: "Chrome on macOS"},
		{name: "firefox linux", ua: "Mozilla/5.0 (X11; Linux x86_64; rv:128.0) Gecko/20100101 Firefox/128.0", want: "Firefox on Linux"},
		{name: "edge windows", ua: "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/125.0.0.0 Safari/537.36 Edg/125.0.0.0", want: "Edge on Windows"},
		{name: "safari ios", ua: "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 Version/18.0 Mobile/15E148 Safari/604.1", want: "Safari on iOS"},
		{name: "chrome android", ua: "Mozilla/5.0 (Linux; Android 15; Pixel 9) AppleWebKit/537.36 Chrome/128.0.0.0 Mobile Safari/537.36", want: "Chrome on Android"},
	}
	for _, tc := range labelCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := appdevice.FormatBrowserLabel(tc.ua); got != tc.want {
				t.Fatalf("FormatBrowserLabel(%q) = %q, want %q", tc.ua, got, tc.want)
			}
		})
	}

	ipCases := []struct {
		name string
		addr string
		want string
	}{
		{name: "empty", addr: "", want: ""},
		{name: "ipv4 loopback", addr: "127.0.0.1:54321", want: "loopback"},
		{name: "ipv6 loopback", addr: "[::1]:8285", want: "loopback"},
		{name: "ipv4 lan", addr: "192.168.1.42:443", want: "192.168.1.0/24"},
		{name: "ipv6", addr: "[2001:db8:abcd:1234::5]:443", want: "2001:db8:abcd::/48"},
		{name: "invalid", addr: "not-an-ip", want: ""},
	}
	for _, tc := range ipCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := appdevice.MaskClientIPPrefix(tc.addr); got != tc.want {
				t.Fatalf("MaskClientIPPrefix(%q) = %q, want %q", tc.addr, got, tc.want)
			}
		})
	}
}

func TestWebQRLoginRestartDurabilityAndExpiry(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "aura.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), durablesqlite.Schema(), appdevice.Schema())

	now := time.Date(2026, 12, 21, 16, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }

	db1, store1 := openPersistentAppDeviceStore(t, dbPath, dir, clock, nil)
	started, err := store1.StartWebQRLogin(t.Context(), &appdevice.StartWebQRLoginRequest{
		UserAgent:  "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/125.0.0.0 Safari/537.36",
		RemoteAddr: "192.168.1.55:42000",
	})
	if err != nil {
		_ = db1.Close()
		t.Fatalf("StartWebQRLogin: %v", err)
	}
	if !strings.HasPrefix(started.QRURI, "aura://web-login?") {
		_ = db1.Close()
		t.Fatalf("unexpected qr_uri: %q", started.QRURI)
	}
	if strings.Contains(started.QRURI, started.PollToken) || strings.Contains(started.QRURI, started.VerificationCode) {
		_ = db1.Close()
		t.Fatalf("qr_uri leaked sensitive token or verification code: %q", started.QRURI)
	}
	if len(started.VerificationCode) != 4 {
		_ = db1.Close()
		t.Fatalf("verification code len = %d, want 4", len(started.VerificationCode))
	}

	view, err := store1.InspectWebQRLogin(t.Context(), started.LoginID)
	if err != nil {
		_ = db1.Close()
		t.Fatalf("InspectWebQRLogin: %v", err)
	}
	if view.BrowserLabel != "Chrome on macOS" || view.ClientIPPrefix != "192.168.1.0/24" || view.State != appdevice.WebQRStatePending {
		_ = db1.Close()
		t.Fatalf("unexpected inspect view: %+v", view)
	}

	approved, err := store1.ApproveWebQRLogin(t.Context(), &appdevice.ApproveWebQRLoginRequest{
		LoginID:           started.LoginID,
		ApprovingDeviceID: "mobiledev123",
		ApprovingOwnerID:  principal.OwnerID,
		VerificationCode:  started.VerificationCode,
	})
	if err != nil {
		_ = db1.Close()
		t.Fatalf("ApproveWebQRLogin: %v", err)
	}
	if approved.State != appdevice.WebQRStateApproved {
		_ = db1.Close()
		t.Fatalf("approved state = %q, want approved", approved.State)
	}
	if countTableRows(t, db1, "app_device") != 0 || countTableRows(t, db1, "app_web_session") != 0 {
		_ = db1.Close()
		t.Fatalf("expected 0 devices and 0 web sessions before claim")
	}
	_ = db1.Close()

	now = now.Add(30 * time.Second)
	db2, store2 := openPersistentAppDeviceStore(t, dbPath, dir, clock, nil)
	claimed, err := store2.PollOrClaimWebQRLogin(t.Context(), &appdevice.ClaimWebQRLoginRequest{
		LoginID:    started.LoginID,
		PollToken:  started.PollToken,
		UserAgent:  "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) Chrome/125.0.0.0 Safari/537.36",
		RemoteAddr: "192.168.1.55:42000",
	})
	if err != nil {
		_ = db2.Close()
		t.Fatalf("PollOrClaimWebQRLogin after restart: %v", err)
	}
	if claimed.State != appdevice.WebQRStateClaimed || claimed.ClaimedDevice == nil || claimed.CreatedSession == nil {
		_ = db2.Close()
		t.Fatalf("unexpected claimed result: %+v", claimed)
	}
	if claimed.ClaimedDevice.HasCapability(appdevice.CapabilityNodes) {
		_ = db2.Close()
		t.Fatalf("claimed web device must never hold nodes capability")
	}
	if claimed.CreatedSession.Session.LoginMethod != appdevice.WebLoginMethodQR || claimed.CreatedSession.Session.SessionID == "" {
		_ = db2.Close()
		t.Fatalf("unexpected claimed session metadata: %+v", claimed.CreatedSession.Session)
	}
	sessionToken := claimed.CreatedSession.SessionToken
	_ = db2.Close()

	now = now.Add(1 * time.Minute)
	db3, store3 := openPersistentAppDeviceStore(t, dbPath, dir, clock, nil)
	defer func() { _ = db3.Close() }()
	authSess, err := store3.AuthenticateWebSession(t.Context(), sessionToken)
	if err != nil {
		t.Fatalf("AuthenticateWebSession after second restart: %v", err)
	}
	if authSess.Session.SessionID != claimed.CreatedSession.Session.SessionID {
		t.Fatalf("session_id mismatch after restart: got %q want %q", authSess.Session.SessionID, claimed.CreatedSession.Session.SessionID)
	}

	expStart, err := store3.StartWebQRLogin(t.Context(), &appdevice.StartWebQRLoginRequest{
		UserAgent:  "Firefox/128.0 Linux",
		RemoteAddr: "10.0.0.5:1234",
	})
	if err != nil {
		t.Fatalf("StartWebQRLogin expired case: %v", err)
	}
	_ = db3.Close()

	now = now.Add(appdevice.WebQRLoginTTL + time.Second)
	db4, store4 := openPersistentAppDeviceStore(t, dbPath, dir, clock, nil)
	defer func() { _ = db4.Close() }()
	if _, err := store4.InspectWebQRLogin(t.Context(), expStart.LoginID); !fault.HasCode(err, appdevice.ErrorCodeQRLoginNotPending) {
		t.Fatalf("expired InspectWebQRLogin err = %v, want qr_login_not_pending", err)
	}
	if _, err := store4.ApproveWebQRLogin(t.Context(), &appdevice.ApproveWebQRLoginRequest{
		LoginID:           expStart.LoginID,
		ApprovingDeviceID: "mobiledev123",
		ApprovingOwnerID:  principal.OwnerID,
		VerificationCode:  expStart.VerificationCode,
	}); !fault.HasCode(err, appdevice.ErrorCodeQRLoginNotPending) {
		t.Fatalf("expired ApproveWebQRLogin err = %v, want qr_login_not_pending", err)
	}
}

func TestWebQRLoginZeroGhostQRLJackingAndConcurrentClaim(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "aura.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), durablesqlite.Schema(), appdevice.Schema())

	now := time.Date(2026, 12, 21, 17, 0, 0, 0, time.UTC)
	db, store := openPersistentAppDeviceStore(t, dbPath, dir, func() time.Time { return now }, nil)
	defer func() { _ = db.Close() }()

	t.Run("cancel blocks late approve with zero ghost rows", func(t *testing.T) {
		started, err := store.StartWebQRLogin(t.Context(), &appdevice.StartWebQRLoginRequest{UserAgent: "Chrome/125.0 Linux", RemoteAddr: "127.0.0.1:1000"})
		if err != nil {
			t.Fatalf("StartWebQRLogin: %v", err)
		}
		if _, err := store.CancelWebQRLogin(t.Context(), started.LoginID, started.PollToken); err != nil {
			t.Fatalf("CancelWebQRLogin: %v", err)
		}
		if _, err := store.ApproveWebQRLogin(t.Context(), &appdevice.ApproveWebQRLoginRequest{
			LoginID:           started.LoginID,
			ApprovingDeviceID: "mobiledev123",
			ApprovingOwnerID:  principal.OwnerID,
			VerificationCode:  started.VerificationCode,
		}); !fault.HasCode(err, appdevice.ErrorCodeQRLoginNotPending) {
			t.Fatalf("late approve err = %v, want qr_login_not_pending", err)
		}
		if countTableRows(t, db, "app_device") != 0 || countTableRows(t, db, "app_web_session") != 0 {
			t.Fatalf("expected 0 ghost rows after cancel + late approve")
		}
	})

	t.Run("3 wrong codes auto-cancel challenge durably", func(t *testing.T) {
		started, err := store.StartWebQRLogin(t.Context(), &appdevice.StartWebQRLoginRequest{UserAgent: "Chrome/125.0 Linux", RemoteAddr: "127.0.0.1:1000"})
		if err != nil {
			t.Fatalf("StartWebQRLogin: %v", err)
		}
		wrong := "0000"
		if started.VerificationCode == "0000" {
			wrong = "9999"
		}
		for attempt := range 2 {
			_, err := store.ApproveWebQRLogin(t.Context(), &appdevice.ApproveWebQRLoginRequest{
				LoginID:           started.LoginID,
				ApprovingDeviceID: "mobiledev123",
				ApprovingOwnerID:  principal.OwnerID,
				VerificationCode:  wrong,
			})
			if !fault.HasCode(err, appdevice.ErrorCodeQRLoginCodeMismatch) {
				t.Fatalf("attempt %d err = %v, want qr_login_code_mismatch", attempt+1, err)
			}
		}
		if _, err := store.ApproveWebQRLogin(t.Context(), &appdevice.ApproveWebQRLoginRequest{
			LoginID:           started.LoginID,
			ApprovingDeviceID: "mobiledev123",
			ApprovingOwnerID:  principal.OwnerID,
			VerificationCode:  wrong,
		}); !fault.HasCode(err, appdevice.ErrorCodeQRLoginNotPending) {
			t.Fatalf("3rd wrong attempt err = %v, want qr_login_not_pending", err)
		}
		if _, err := store.ApproveWebQRLogin(t.Context(), &appdevice.ApproveWebQRLoginRequest{
			LoginID:           started.LoginID,
			ApprovingDeviceID: "mobiledev123",
			ApprovingOwnerID:  principal.OwnerID,
			VerificationCode:  started.VerificationCode,
		}); !fault.HasCode(err, appdevice.ErrorCodeQRLoginNotPending) {
			t.Fatalf("correct code after auto-cancel err = %v, want qr_login_not_pending", err)
		}
		st, err := store.PollOrClaimWebQRLogin(t.Context(), &appdevice.ClaimWebQRLoginRequest{
			LoginID:   started.LoginID,
			PollToken: started.PollToken,
		})
		if err != nil || st.State != appdevice.WebQRStateCancelled {
			t.Fatalf("status after auto-cancel = (%+v, %v), want state=cancelled", st, err)
		}
		if countTableRows(t, db, "app_device") != 0 || countTableRows(t, db, "app_web_session") != 0 {
			t.Fatalf("expected 0 ghost rows after 3 bad attempts")
		}
	})

	t.Run("concurrent claims mint exactly 1 session", func(t *testing.T) {
		started, err := store.StartWebQRLogin(t.Context(), &appdevice.StartWebQRLoginRequest{UserAgent: "Chrome/125.0 Windows", RemoteAddr: "10.1.2.3:5555"})
		if err != nil {
			t.Fatalf("StartWebQRLogin: %v", err)
		}
		if _, err := store.ApproveWebQRLogin(t.Context(), &appdevice.ApproveWebQRLoginRequest{
			LoginID:           started.LoginID,
			ApprovingDeviceID: "mobiledev123",
			ApprovingOwnerID:  principal.OwnerID,
			VerificationCode:  started.VerificationCode,
		}); err != nil {
			t.Fatalf("ApproveWebQRLogin: %v", err)
		}

		const workers = 6
		type outcome struct {
			res *appdevice.WebQRLoginStatusResult
			err error
		}
		outcomes := make([]outcome, workers)
		var wg sync.WaitGroup
		startCh := make(chan struct{})
		for i := range workers {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-startCh
				res, err := store.PollOrClaimWebQRLogin(t.Context(), &appdevice.ClaimWebQRLoginRequest{
					LoginID:    started.LoginID,
					PollToken:  started.PollToken,
					UserAgent:  "Chrome/125.0 Windows",
					RemoteAddr: "10.1.2.3:5555",
				})
				outcomes[idx] = outcome{res: res, err: err}
			}(i)
		}
		close(startCh)
		wg.Wait()

		wins := 0
		conflicts := 0
		for _, o := range outcomes {
			switch {
			case o.err == nil && o.res != nil && o.res.State == appdevice.WebQRStateClaimed:
				wins++
			case fault.HasCode(o.err, appdevice.ErrorCodeQRLoginAlreadyClaimed):
				conflicts++
			default:
				t.Fatalf("unexpected concurrent claim outcome: res=%+v err=%v", o.res, o.err)
			}
		}
		if wins != 1 || conflicts != workers-1 {
			t.Fatalf("wins=%d conflicts=%d, want 1 win and %d conflicts", wins, conflicts, workers-1)
		}
		if countTableRows(t, db, "app_device") != 1 || countTableRows(t, db, "app_web_session") != 1 {
			t.Fatalf("expected exactly 1 device and 1 session after concurrent claim")
		}
	})
}

func TestWebCLILoginSessionsRevocationAndNodesExclusion(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "aura.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), durablesqlite.Schema(), appdevice.Schema())

	now := time.Date(2026, 12, 21, 18, 0, 0, 0, time.UTC)
	passkeys := map[string]bool{}
	db, store := openPersistentAppDeviceStore(t, dbPath, dir, func() time.Time { return now }, func(_ context.Context, deviceID string) (bool, error) {
		return passkeys[deviceID], nil
	})
	defer func() { _ = db.Close() }()

	code, rec, err := store.CreateWebCLILoginCode(t.Context(), principal.OwnerID)
	if err != nil {
		t.Fatalf("CreateWebCLILoginCode: %v", err)
	}
	if len(code) != 17 || code[8] != '-' || !rec.ExpiresAt.Equal(now.Add(appdevice.WebCLILoginTTL)) {
		t.Fatalf("unexpected CLI login code: code=%q rec=%+v", code, rec)
	}

	redeemed, err := store.RedeemWebCLILoginCode(t.Context(), &appdevice.RedeemWebCLILoginRequest{
		Code:       strings.ToUpper(code),
		UserAgent:  "Firefox/128.0 Linux",
		RemoteAddr: "192.168.5.10:8080",
	})
	if err != nil {
		t.Fatalf("RedeemWebCLILoginCode: %v", err)
	}
	if redeemed.Device.Platform != appdevice.PlatformWeb || redeemed.Device.HasCapability(appdevice.CapabilityNodes) {
		t.Fatalf("unexpected CLI redeemed device: %+v", redeemed.Device)
	}
	if redeemed.CreatedSession.Session.LoginMethod != appdevice.WebLoginMethodCLI {
		t.Fatalf("login_method = %q, want cli", redeemed.CreatedSession.Session.LoginMethod)
	}
	if _, err := store.RedeemWebCLILoginCode(t.Context(), &appdevice.RedeemWebCLILoginRequest{Code: code}); !fault.HasCode(err, appdevice.ErrorCodeCLILoginInvalid) {
		t.Fatalf("replay CLI code err = %v, want cli_login_invalid", err)
	}

	code2, _, err := store.CreateWebCLILoginCode(t.Context(), principal.OwnerID)
	if err != nil {
		t.Fatalf("CreateWebCLILoginCode 2: %v", err)
	}
	redeemed2, err := store.RedeemWebCLILoginCode(t.Context(), &appdevice.RedeemWebCLILoginRequest{
		Code:       code2,
		UserAgent:  "Chrome/125.0 Windows",
		RemoteAddr: "127.0.0.1:9000",
	})
	if err != nil {
		t.Fatalf("RedeemWebCLILoginCode 2: %v", err)
	}
	passkeys[redeemed2.Device.ID] = true

	listed, err := store.ListActiveWebSessions(t.Context(), principal.OwnerID)
	if err != nil {
		t.Fatalf("ListActiveWebSessions: %v", err)
	}
	if len(listed) != 2 {
		t.Fatalf("len(listed) = %d, want 2", len(listed))
	}

	if _, err := store.RevokeWebSessionByID(t.Context(), "other-owner", redeemed.CreatedSession.Session.SessionID, nil); !fault.HasCode(err, appdevice.ErrorCodeWebSessionNotFound) {
		t.Fatalf("cross-owner revoke err = %v, want web_session_not_found", err)
	}

	rev1, err := store.RevokeWebSessionByID(t.Context(), principal.OwnerID, redeemed.CreatedSession.Session.SessionID, nil)
	if err != nil {
		t.Fatalf("RevokeWebSessionByID passkey-less: %v", err)
	}
	if !rev1.DeviceRevoked {
		t.Fatalf("expected passkey-less ephemeral web device to be revoked")
	}
	dev1After, found, err := store.GetDevice(t.Context(), redeemed.Device.ID)
	if err != nil || !found || dev1After.Active() {
		t.Fatalf("expected passkey-less web device to be inactive after session revoke: found=%v active=%v err=%v", found, dev1After != nil && dev1After.Active(), err)
	}

	rev2, err := store.RevokeWebSessionByID(t.Context(), principal.OwnerID, redeemed2.CreatedSession.Session.SessionID, nil)
	if err != nil {
		t.Fatalf("RevokeWebSessionByID passkey-enrolled: %v", err)
	}
	if rev2.DeviceRevoked {
		t.Fatalf("expected passkey-enrolled web device to be preserved on session revoke")
	}
	dev2After, found, err := store.GetDevice(t.Context(), redeemed2.Device.ID)
	if err != nil || !found || !dev2After.Active() {
		t.Fatalf("expected passkey-enrolled web device to stay active: found=%v err=%v", found, err)
	}

	setupCode, _, err := store.CreatePairingCode(t.Context(), principal.OwnerID, "cli:owner")
	if err != nil {
		t.Fatalf("CreatePairingCode: %v", err)
	}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	if _, err := store.RedeemPairingCode(t.Context(), &appdevice.RedeemPairingRequest{
		SetupCode:             setupCode,
		DeviceName:            "Browser Node Attempt",
		Platform:              appdevice.PlatformWeb,
		PublicKeyAlg:          appdevice.KeyAlgEd25519,
		PublicKeyB64:          base64.StdEncoding.EncodeToString(pub),
		RequestedCapabilities: []string{appdevice.CapabilityChat, appdevice.CapabilityNodes},
	}); !fault.HasCode(err, appdevice.ErrorCodeRoleEscalationDenied) {
		t.Fatalf("pairing web device with nodes capability err = %v, want role_escalation_denied", err)
	}
	if _, _, err := store.CreateGrantRequest(t.Context(), redeemed2.Device.ID, []string{appdevice.CapabilityNodes}, "cli:owner"); !fault.HasCode(err, appdevice.ErrorCodeRoleEscalationDenied) {
		t.Fatalf("granting nodes capability to web device err = %v, want role_escalation_denied", err)
	}

	if slices.Contains(appdevice.DefaultWebCapabilities(), appdevice.CapabilityNodes) {
		t.Fatalf("DefaultWebCapabilities must never contain nodes")
	}

	expCode, _, err := store.CreateWebCLILoginCode(t.Context(), principal.OwnerID)
	if err != nil {
		t.Fatalf("CreateWebCLILoginCode expired: %v", err)
	}
	now = now.Add(appdevice.WebCLILoginTTL + time.Second)
	if _, err := store.RedeemWebCLILoginCode(t.Context(), &appdevice.RedeemWebCLILoginRequest{Code: expCode}); !fault.HasCode(err, appdevice.ErrorCodeCLILoginExpired) {
		t.Fatalf("expired CLI code err = %v, want cli_login_expired", err)
	}
	if purged, err := store.ScrubExpired(t.Context()); err != nil || purged == 0 {
		t.Fatalf("ScrubExpired = (%d, %v), want > 0 purged", purged, err)
	}
}

func TestRevokeWebSessionCleansUpEphemeralDevicesAndPreservesPasskeyDevices(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "aura.db")
	sqlitetest.Seed(t, dbPath, turnstore.Schema(), durablesqlite.Schema(), appdevice.Schema())

	now := time.Date(2026, 12, 21, 20, 0, 0, 0, time.UTC)
	passkeys := map[string]bool{}
	db, store := openPersistentAppDeviceStore(t, dbPath, dir, func() time.Time { return now }, func(_ context.Context, deviceID string) (bool, error) {
		return passkeys[deviceID], nil
	})
	defer func() { _ = db.Close() }()

	startClaim := func() (*appdevice.Device, *appdevice.CreatedWebSession) {
		t.Helper()
		started, err := store.StartWebQRLogin(t.Context(), &appdevice.StartWebQRLoginRequest{
			UserAgent:  "Chrome/125.0 Linux",
			RemoteAddr: "127.0.0.1:42000",
		})
		if err != nil {
			t.Fatalf("StartWebQRLogin: %v", err)
		}
		if _, err := store.ApproveWebQRLogin(t.Context(), &appdevice.ApproveWebQRLoginRequest{
			LoginID:           started.LoginID,
			ApprovingDeviceID: "mobiledev123",
			ApprovingOwnerID:  principal.OwnerID,
			VerificationCode:  started.VerificationCode,
		}); err != nil {
			t.Fatalf("ApproveWebQRLogin: %v", err)
		}
		claimed, err := store.PollOrClaimWebQRLogin(t.Context(), &appdevice.ClaimWebQRLoginRequest{
			LoginID:    started.LoginID,
			PollToken:  started.PollToken,
			UserAgent:  "Chrome/125.0 Linux",
			RemoteAddr: "127.0.0.1:42000",
		})
		if err != nil || claimed.ClaimedDevice == nil || claimed.CreatedSession == nil {
			t.Fatalf("PollOrClaimWebQRLogin: res=%+v err=%v", claimed, err)
		}
		return claimed.ClaimedDevice, claimed.CreatedSession
	}

	ephemeralDev, ephemeralSess := startClaim()
	if _, err := store.RevokeWebSession(t.Context(), ephemeralSess.SessionToken); err != nil {
		t.Fatalf("RevokeWebSession ephemeral: %v", err)
	}
	devAfter, found, err := store.GetDevice(t.Context(), ephemeralDev.ID)
	if err != nil || !found || devAfter.Active() {
		t.Fatalf("expected ephemeral QR device to be revoked on logout: found=%v active=%v err=%v", found, devAfter != nil && devAfter.Active(), err)
	}

	passkeyDev, passkeySess := startClaim()
	passkeys[passkeyDev.ID] = true
	if _, err := store.RevokeWebSession(t.Context(), passkeySess.SessionToken); err != nil {
		t.Fatalf("RevokeWebSession passkey: %v", err)
	}
	if _, err := store.AuthenticateWebSession(t.Context(), passkeySess.SessionToken); !fault.HasCode(err, appdevice.ErrorCodeDeviceRevoked) {
		t.Fatalf("expected revoked session to fail auth, got %v", err)
	}
	passkeyDevAfter, found, err := store.GetDevice(t.Context(), passkeyDev.ID)
	if err != nil || !found || !passkeyDevAfter.Active() {
		t.Fatalf("expected passkey-enrolled web device to remain active on logout: found=%v err=%v", found, err)
	}
}
