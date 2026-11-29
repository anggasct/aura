package app

import (
	"context"
	"log/slog"
	"testing"
	"time"

	appconfig "github.com/anggasct/aura/internal/app/config"
	"github.com/anggasct/aura/internal/channels/discord"
	"github.com/anggasct/aura/internal/channels/email"
	"github.com/anggasct/aura/internal/channels/kit/access"
	"github.com/anggasct/aura/internal/channels/telegram"
	"github.com/anggasct/aura/internal/platform/durable/durabletest"
	"github.com/anggasct/aura/internal/platform/effect"
	"github.com/anggasct/aura/internal/platform/principal"
	"github.com/anggasct/aura/internal/platform/sqlite/sqlitetest"
	turnstore "github.com/anggasct/aura/internal/platform/turn/store"
)

func TestRecoverChannelEffects_ClaimsExpiredStartedIntentsForEnabledProviders(t *testing.T) {
	cases := map[string]struct {
		emailEnabled    bool
		discordEnabled  bool
		telegramEnabled bool
		wantEmail       effect.State
		wantDiscord     effect.State
		wantTelegram    effect.State
	}{
		"discord enabled only": {
			discordEnabled: true,
			wantEmail:      effect.StateStarted,
			wantDiscord:    effect.StateUnknown,
			wantTelegram:   effect.StateStarted,
		},
		"telegram enabled only": {
			telegramEnabled: true,
			wantEmail:       effect.StateStarted,
			wantDiscord:     effect.StateStarted,
			wantTelegram:    effect.StateUnknown,
		},
		"all three channels enabled": {
			emailEnabled:    true,
			discordEnabled:  true,
			telegramEnabled: true,
			wantEmail:       effect.StateUnknown,
			wantDiscord:     effect.StateUnknown,
			wantTelegram:    effect.StateUnknown,
		},
		"all channels disabled": {
			wantEmail:    effect.StateStarted,
			wantDiscord:  effect.StateStarted,
			wantTelegram: effect.StateStarted,
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			db := sqlitetest.OpenMigrated(t, Schemas()...)
			ensurer, err := access.NewSessionEnsurer(turnstore.NewSessionService(db))
			if err != nil {
				t.Fatalf("NewSessionEnsurer: %v", err)
			}
			if err := ensurer.EnsureSession(t.Context(), "desk/email:work/thread:recover", principal.OwnerID, "desk"); err != nil {
				t.Fatalf("EnsureSession: %v", err)
			}
			journal, err := effect.NewJournal(db, effect.Options{
				Clock:  durabletest.NewManualClock(leasesExpiredAt),
				Logger: slog.New(slog.DiscardHandler),
				Turns:  turnstore.NewTurnStore(db),
			})
			if err != nil {
				t.Fatalf("NewJournal: %v", err)
			}
			emailIntent := startedIntent(t, journal, email.ProviderName)
			discordIntent := startedIntent(t, journal, discord.ProviderName)
			telegramIntent := startedIntent(t, journal, telegram.ProviderName)
			otherIntent := startedIntent(t, journal, "builtin-tools")

			cfg := appconfig.Default()
			cfg.Channels.Email.Enabled = tc.emailEnabled
			cfg.Channels.Discord.Enabled = tc.discordEnabled
			cfg.Channels.Telegram.Enabled = tc.telegramEnabled

			retry, err := recoverChannelEffects(t.Context(), &cfg, db, slog.New(slog.DiscardHandler))
			if err != nil {
				t.Fatalf("recoverChannelEffects: %v", err)
			}
			if retry.pending() {
				t.Errorf("retry.pending() = true, want false for expired leases")
			}

			for intent, want := range map[*effect.Intent]effect.State{
				emailIntent:    tc.wantEmail,
				discordIntent:  tc.wantDiscord,
				telegramIntent: tc.wantTelegram,
				otherIntent:    effect.StateStarted,
			} {
				got, err := journal.Get(t.Context(), intent.ID)
				if err != nil || got.State != want {
					t.Errorf("%s intent = %+v (%v), want %s", intent.Provider, got, err, want)
				}
			}
		})
	}
}

func TestRecoverChannelEffects_PreservesActiveLeasesAndRetriesAfterExpiry(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	ensurer, err := access.NewSessionEnsurer(turnstore.NewSessionService(db))
	if err != nil {
		t.Fatalf("NewSessionEnsurer: %v", err)
	}
	if err := ensurer.EnsureSession(t.Context(), "desk/email:work/thread:recover", principal.OwnerID, "desk"); err != nil {
		t.Fatalf("EnsureSession: %v", err)
	}
	base := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	clock := durabletest.NewManualClock(base)
	journal, err := effect.NewJournal(db, effect.Options{
		Clock:  clock,
		Logger: slog.New(slog.DiscardHandler),
		Turns:  turnstore.NewTurnStore(db),
	})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	discordIntent := startedIntent(t, journal, discord.ProviderName)
	clock.Advance(5 * time.Second)
	telegramIntent := startedIntent(t, journal, telegram.ProviderName)

	cfg := appconfig.Default()
	cfg.Channels.Discord.Enabled = true
	cfg.Channels.Telegram.Enabled = true

	retry, err := recoverChannelEffectsWithClock(t.Context(), &cfg, db, clock, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("recoverChannelEffectsWithClock: %v", err)
	}
	if !retry.pending() {
		t.Fatal("retry.pending() = false, want true for active leases")
	}
	for _, intent := range []*effect.Intent{discordIntent, telegramIntent} {
		got, err := journal.Get(t.Context(), intent.ID)
		if err != nil || got.State != effect.StateStarted {
			t.Fatalf("%s intent = %+v (%v), want active lease preserved as started", intent.Provider, got, err)
		}
	}

	var discordRetryAt, telegramRetryAt time.Time
	for _, item := range retry.retries {
		switch item.provider {
		case discord.ProviderName:
			discordRetryAt = item.at
		case telegram.ProviderName:
			telegramRetryAt = item.at
		}
	}
	if !telegramRetryAt.After(discordRetryAt) {
		t.Fatalf("telegram retry (%v) must be after discord retry (%v)", telegramRetryAt, discordRetryAt)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		retry.run(t.Context())
	}()

	clock.AwaitArmed(t, 1)
	clock.Advance(discordRetryAt.Sub(clock.Now()) + time.Second)

	clock.AwaitArmed(t, 1)
	if got, err := journal.Get(t.Context(), discordIntent.ID); err != nil || got.State != effect.StateUnknown {
		t.Fatalf("discord intent after first retry = %+v (%v), want unknown", got, err)
	}
	if got, err := journal.Get(t.Context(), telegramIntent.ID); err != nil || got.State != effect.StateStarted {
		t.Fatalf("telegram intent before its lease expiry = %+v (%v), want started", got, err)
	}

	clock.Advance(telegramRetryAt.Sub(clock.Now()) + time.Second)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("channel recovery retry did not finish after lease expiry")
	}

	for _, intent := range []*effect.Intent{discordIntent, telegramIntent} {
		got, err := journal.Get(t.Context(), intent.ID)
		if err != nil || got.State != effect.StateUnknown {
			t.Errorf("%s intent after retry = %+v (%v), want unknown", intent.Provider, got, err)
		}
	}
}

func TestRecoverChannelEffects_RetryCancelsCleanly(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	ensurer, err := access.NewSessionEnsurer(turnstore.NewSessionService(db))
	if err != nil {
		t.Fatalf("NewSessionEnsurer: %v", err)
	}
	if err := ensurer.EnsureSession(t.Context(), "desk/email:work/thread:recover", principal.OwnerID, "desk"); err != nil {
		t.Fatalf("EnsureSession: %v", err)
	}
	base := time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC)
	clock := durabletest.NewManualClock(base)
	journal, err := effect.NewJournal(db, effect.Options{
		Clock:  clock,
		Logger: slog.New(slog.DiscardHandler),
		Turns:  turnstore.NewTurnStore(db),
	})
	if err != nil {
		t.Fatalf("NewJournal: %v", err)
	}
	discordIntent := startedIntent(t, journal, discord.ProviderName)

	cfg := appconfig.Default()
	cfg.Channels.Discord.Enabled = true

	retry, err := recoverChannelEffectsWithClock(t.Context(), &cfg, db, clock, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("recoverChannelEffectsWithClock: %v", err)
	}
	if !retry.pending() {
		t.Fatal("retry.pending() = false, want true")
	}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		retry.run(ctx)
	}()
	clock.AwaitArmed(t, 1)
	cancel()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("channel recovery retry did not stop on context cancellation")
	}

	got, err := journal.Get(t.Context(), discordIntent.ID)
	if err != nil || got.State != effect.StateStarted {
		t.Errorf("discord intent after cancelled retry = %+v (%v), want started", got, err)
	}
}

func TestRecoverChannelEffects_FailsClosedWhenJournalUnreadable(t *testing.T) {
	db := sqlitetest.OpenMigrated(t, Schemas()...)
	if err := db.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	cfg := appconfig.Default()
	cfg.Channels.Discord.Enabled = true
	if _, err := recoverChannelEffects(t.Context(), &cfg, db, slog.New(slog.DiscardHandler)); err == nil {
		t.Fatal("recoverChannelEffects succeeded against an unreadable journal")
	}
}
