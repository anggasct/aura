package principal

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
)

func testAPIKey(id string) *APIKey {
	return &APIKey{
		ID:        id,
		KeySHA256: strings.Repeat(id[:1], apiKeyDigestLength),
		PersonaID: "main",
		Class:     string(ClassTrusted),
		Label:     "laptop",
		CreatedAt: time.Date(2026, 11, 5, 10, 0, 0, 0, time.UTC),
	}
}

func TestAPIKeyRoundTrip(t *testing.T) {
	ctx := t.Context()
	keys := NewAPIKeyStore(sqlitetest.OpenMigrated(t, Schema()))
	want := testAPIKey("aaaaaaaaaaaa")
	if err := keys.Create(ctx, want); err != nil {
		t.Fatalf("Create: %v", err)
	}
	got, err := keys.GetByID(ctx, want.ID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.ID != want.ID || got.KeySHA256 != want.KeySHA256 || got.PersonaID != want.PersonaID ||
		got.Class != want.Class || got.Label != want.Label || !slices.Equal(got.Scopes, want.Scopes) ||
		got.MaxRequestsPerMinute != want.MaxRequestsPerMinute || got.DailyBudgetMicros != want.DailyBudgetMicros ||
		!got.CreatedAt.Equal(want.CreatedAt) || !got.RevokedAt.Equal(want.RevokedAt) || !got.Active() {
		t.Fatalf("GetByID = %+v, want %+v active", got, *want)
	}
}

func TestAPIKeyGetByIDUnknown(t *testing.T) {
	keys := NewAPIKeyStore(sqlitetest.OpenMigrated(t, Schema()))
	_, err := keys.GetByID(t.Context(), "zzzzzzzzzzzz")
	if code, ok := fault.CodeOf[ErrorCode](err); !ok || code != ErrorCodeAPIKeyNotFound {
		t.Fatalf("GetByID error = %v, want %s", err, ErrorCodeAPIKeyNotFound)
	}
}

func TestAPIKeyListOrdersByCreation(t *testing.T) {
	ctx := t.Context()
	keys := NewAPIKeyStore(sqlitetest.OpenMigrated(t, Schema()))
	if listed, err := keys.List(ctx); err != nil || len(listed) != 0 {
		t.Fatalf("List on empty store = %v, %v", listed, err)
	}
	later := testAPIKey("bbbbbbbbbbbb")
	later.CreatedAt = later.CreatedAt.Add(time.Hour)
	for _, key := range []*APIKey{later, testAPIKey("aaaaaaaaaaaa")} {
		if err := keys.Create(ctx, key); err != nil {
			t.Fatalf("Create %s: %v", key.ID, err)
		}
	}
	listed, err := keys.List(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(listed) != 2 || listed[0].ID != "aaaaaaaaaaaa" || listed[1].ID != "bbbbbbbbbbbb" {
		t.Fatalf("List = %+v, want creation order", listed)
	}
}

func TestAPIKeyRevokeIsIdempotent(t *testing.T) {
	ctx := t.Context()
	keys := NewAPIKeyStore(sqlitetest.OpenMigrated(t, Schema()))
	key := testAPIKey("aaaaaaaaaaaa")
	if err := keys.Create(ctx, key); err != nil {
		t.Fatalf("Create: %v", err)
	}
	first := key.CreatedAt.Add(time.Minute)
	if changed, err := keys.Revoke(ctx, key.ID, first); err != nil || !changed {
		t.Fatalf("first Revoke = %v, %v; want changed", changed, err)
	}
	if changed, err := keys.Revoke(ctx, key.ID, first.Add(time.Hour)); err != nil || changed {
		t.Fatalf("second Revoke = %v, %v; want unchanged", changed, err)
	}
	got, err := keys.GetByID(ctx, key.ID)
	if err != nil {
		t.Fatalf("GetByID: %v", err)
	}
	if got.Active() || !got.RevokedAt.Equal(first) {
		t.Fatalf("revoked key = %+v, want revoked at %s", got, first)
	}
}

func TestAPIKeyRevokeUnknown(t *testing.T) {
	keys := NewAPIKeyStore(sqlitetest.OpenMigrated(t, Schema()))
	_, err := keys.Revoke(t.Context(), "zzzzzzzzzzzz", time.Now())
	if code, ok := fault.CodeOf[ErrorCode](err); !ok || code != ErrorCodeAPIKeyNotFound {
		t.Fatalf("Revoke error = %v, want %s", err, ErrorCodeAPIKeyNotFound)
	}
}

func TestAPIKeyCreateRejects(t *testing.T) {
	ctx := t.Context()
	keys := NewAPIKeyStore(sqlitetest.OpenMigrated(t, Schema()))
	if err := keys.Create(ctx, testAPIKey("aaaaaaaaaaaa")); err != nil {
		t.Fatalf("seed Create: %v", err)
	}
	sameDigest := testAPIKey("bbbbbbbbbbbb")
	sameDigest.KeySHA256 = strings.Repeat("a", apiKeyDigestLength)
	badClass := testAPIKey("cccccccccccc")
	badClass.Class = "admin"
	shortID := testAPIKey("dddddddddddd")
	shortID.ID = "short"
	noLabel := testAPIKey("eeeeeeeeeeee")
	noLabel.Label = " "
	noTime := testAPIKey("ffffffffffff")
	noTime.CreatedAt = time.Time{}
	cases := map[string]struct {
		key  *APIKey
		want ErrorCode
	}{
		"duplicate id":     {key: testAPIKey("aaaaaaaaaaaa"), want: ErrorCodeAPIKeyConflict},
		"duplicate digest": {key: sameDigest, want: ErrorCodeAPIKeyConflict},
		"unknown class":    {key: badClass, want: ErrorCodeAPIKeyInvalid},
		"short id":         {key: shortID, want: ErrorCodeAPIKeyInvalid},
		"blank label":      {key: noLabel, want: ErrorCodeAPIKeyInvalid},
		"missing time":     {key: noTime, want: ErrorCodeAPIKeyInvalid},
		"nil key":          {key: nil, want: ErrorCodeInvalidArgument},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			err := keys.Create(ctx, tc.key)
			if code, ok := fault.CodeOf[ErrorCode](err); !ok || code != tc.want {
				t.Fatalf("Create error = %v, want %s", err, tc.want)
			}
		})
	}
}

func TestAPIKeyExpiresAtPersistsAndEvaluatesActiveAt(t *testing.T) {
	ctx := t.Context()
	keys := NewAPIKeyStore(sqlitetest.OpenMigrated(t, Schema()))

	expiring := testAPIKey("1234567890ab")
	expiring.ExpiresAt = expiring.CreatedAt.Add(time.Hour)
	if err := keys.Create(ctx, expiring); err != nil {
		t.Fatalf("Create expiring: %v", err)
	}
	got, err := keys.GetByID(ctx, expiring.ID)
	if err != nil {
		t.Fatalf("GetByID expiring: %v", err)
	}
	if !got.ExpiresAt.Equal(expiring.ExpiresAt) {
		t.Fatalf("ExpiresAt = %v, want %v", got.ExpiresAt, expiring.ExpiresAt)
	}
	if !got.ActiveAt(expiring.CreatedAt.Add(30 * time.Minute)) {
		t.Fatal("expected key active before expires_at")
	}
	if got.ActiveAt(expiring.ExpiresAt) || got.ActiveAt(expiring.ExpiresAt.Add(time.Second)) {
		t.Fatal("expected key expired at and after expires_at")
	}

	nonExpiring := testAPIKey("1234567890cd")
	nonExpiring.KeySHA256 = strings.Repeat("b", apiKeyDigestLength)
	if err := keys.Create(ctx, nonExpiring); err != nil {
		t.Fatalf("Create non-expiring: %v", err)
	}
	gotNoExp, err := keys.GetByID(ctx, nonExpiring.ID)
	if err != nil {
		t.Fatalf("GetByID non-expiring: %v", err)
	}
	if !gotNoExp.ExpiresAt.IsZero() || !gotNoExp.ActiveAt(nonExpiring.CreatedAt.Add(365*24*time.Hour)) {
		t.Fatalf("non-expiring key should remain active: %+v", gotNoExp)
	}

	past := testAPIKey("1234567890ef")
	past.KeySHA256 = strings.Repeat("c", apiKeyDigestLength)
	past.ExpiresAt = past.CreatedAt
	if err := keys.Create(ctx, past); !fault.HasCode(err, ErrorCodeAPIKeyInvalid) {
		t.Fatalf("Create with expires_at <= created_at = %v, want %s", err, ErrorCodeAPIKeyInvalid)
	}
}
