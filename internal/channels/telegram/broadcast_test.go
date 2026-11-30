package telegram

import (
	"testing"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/principal"
)

func TestResolveBroadcastTarget(t *testing.T) {
	singleCfg := &Config{
		Enabled: true,
		Accounts: []Account{
			{Name: "owner", AcceptPrivateChats: true, AllowedUserIDs: []string{"1065778107"}},
		},
	}
	ownerOnlyCfg := &Config{
		Enabled: true,
		Accounts: []Account{
			{Name: "owner", AcceptPrivateChats: true},
		},
	}
	multiCfg := &Config{
		Enabled: true,
		Accounts: []Account{
			{Name: "primary", AcceptPrivateChats: true, AllowedUserIDs: []string{"1001", "9999"}, AllowedChatIDs: []string{"-1001111111111", "-1009999999999"}},
			{Name: "secondary", AcceptPrivateChats: true, AllowedUserIDs: []string{"2002", "9999"}, AllowedChatIDs: []string{"-1002222222222", "-1009999999999"}},
		},
	}
	owner := &principal.Owner{Identities: []string{"telegram:555000111", "discord:123456"}}

	t.Run("accepts valid targets", func(t *testing.T) {
		cases := []struct {
			name     string
			cfg      *Config
			owner    *principal.Owner
			instance string
			want     BroadcastTarget
		}{
			{"single account numeric DM", singleCfg, nil, "1065778107", BroadcastTarget{AccountName: "owner", ChatID: 1065778107}},
			{"single account numeric group", singleCfg, nil, "-1001234567890", BroadcastTarget{AccountName: "owner", ChatID: -1001234567890}},
			{"named account via allowed_user_ids", singleCfg, nil, "owner", BroadcastTarget{AccountName: "owner", ChatID: 1065778107}},
			{"named account via owner.identities", ownerOnlyCfg, owner, "owner", BroadcastTarget{AccountName: "owner", ChatID: 555000111}},
			{"multi account unique user", multiCfg, nil, "2002", BroadcastTarget{AccountName: "secondary", ChatID: 2002}},
			{"multi account unique group", multiCfg, nil, "-1001111111111", BroadcastTarget{AccountName: "primary", ChatID: -1001111111111}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, err := ResolveBroadcastTarget(tc.cfg, tc.owner, tc.instance)
				if err != nil {
					t.Fatalf("ResolveBroadcastTarget(%q): %v", tc.instance, err)
				}
				if got != tc.want {
					t.Fatalf("ResolveBroadcastTarget(%q) = %+v, want %+v", tc.instance, got, tc.want)
				}
			})
		}
	})

	t.Run("fails closed on invalid targets", func(t *testing.T) {
		disabledPrivate := &Config{
			Enabled:  true,
			Accounts: []Account{{Name: "owner", AcceptPrivateChats: false, AllowedUserIDs: []string{"1065778107"}}},
		}
		multiUser := &Config{
			Enabled:  true,
			Accounts: []Account{{Name: "owner", AcceptPrivateChats: true, AllowedUserIDs: []string{"1001", "1002"}}},
		}
		multiOwner := &principal.Owner{Identities: []string{"telegram:1001", "telegram:1002"}}

		cases := []struct {
			name     string
			cfg      *Config
			owner    *principal.Owner
			instance string
		}{
			{"nil config", nil, nil, "owner"},
			{"disabled config", &Config{Enabled: false, Accounts: singleCfg.Accounts}, nil, "owner"},
			{"zero accounts", &Config{Enabled: true}, nil, "owner"},
			{"empty instance", singleCfg, nil, ""},
			{"unknown account alias", singleCfg, nil, "unknown"},
			{"accept_private_chats disabled", disabledPrivate, nil, "owner"},
			{"multiple allowed_user_ids", multiUser, nil, "owner"},
			{"no allowed_user_ids and no owner", ownerOnlyCfg, nil, "owner"},
			{"no allowed_user_ids and multiple owner telegram identities", ownerOnlyCfg, multiOwner, "owner"},
			{"multi account unallowlisted user", multiCfg, nil, "3003"},
			{"multi account ambiguous user", multiCfg, nil, "9999"},
			{"multi account unallowlisted group", multiCfg, nil, "-1003333333333"},
			{"multi account ambiguous group", multiCfg, nil, "-1009999999999"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if got, err := ResolveBroadcastTarget(tc.cfg, tc.owner, tc.instance); err == nil {
					t.Fatalf("ResolveBroadcastTarget(%q) = %+v, want error", tc.instance, got)
				} else if !fault.HasCode(err, ErrorCodeInvalidArgument) {
					t.Fatalf("ResolveBroadcastTarget(%q) err = %v, want invalid_argument", tc.instance, err)
				}
			})
		}
	})
}
