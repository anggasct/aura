package config

import (
	"slices"
	"strings"
	"sync"

	appchannel "github.com/anggasct/aura/internal/channels/app"
	"github.com/anggasct/aura/internal/platform/secret"
)

type SettingsRedirect struct {
	Kind        string `json:"kind"`
	From        string `json:"from"`
	Destination string `json:"destination"`
}

func SettingsPagesCatalog() []appchannel.SettingsPage {
	return []appchannel.SettingsPage{
		{
			ID:          "general",
			Title:       "General",
			Description: "Look, language, time zone, notifications, and this device.",
			Route:       "/settings/general",
			Order:       1,
			Groups: []appchannel.SettingsPageGroup{
				{
					ID:    "look",
					Title: "Look",
					Rows: []appchannel.SettingsPageRow{
						{
							ID:              "general.look",
							Title:           "Look",
							Help:            "Theme and color palette for this device.",
							Kind:            "choice",
							SearchTerms:     []string{"look", "theme", "dark", "light", "palette", "color", "appearance", "tampilan", "tema", "gelap", "terang", "warna"},
							LocalOnlyDevice: true,
						},
					},
				},
				{
					ID:    "about_you",
					Title: "About you",
					Rows: []appchannel.SettingsPageRow{
						{
							ID:          "general.name",
							Title:       "Your name",
							Help:        "How Aura addresses you.",
							Kind:        "text",
							Fields:      []string{"/owner/name"},
							SearchTerms: []string{"name", "owner", "profile", "nama", "pemilik"},
						},
						{
							ID:          "general.language",
							Title:       "Language",
							Help:        "Leave empty to reply in the language you write in.",
							Kind:        "choice",
							Fields:      []string{"/owner/language"},
							SearchTerms: []string{"language", "locale", "bahasa"},
						},
						{
							ID:          "general.timezone",
							Title:       "Time zone",
							Help:        "Used for schedules, daily spending resets, and quiet hours.",
							Kind:        "choice",
							Fields:      []string{"/owner/timezone"},
							SearchTerms: []string{"timezone", "time zone", "clock", "zona waktu", "waktu"},
						},
						{
							ID:          "general.preferences",
							Title:       "Preferences & suggestions",
							Help:        "Personal defaults and daily persona or project suggestions.",
							Kind:        "text",
							Fields:      []string{"/owner/preferences/*"},
							SearchTerms: []string{"preferences", "suggestions", "suggest personas", "suggest projects", "preferensi", "saran"},
						},
					},
				},
				{
					ID:    "notifications",
					Title: "Notifications",
					Rows: []appchannel.SettingsPageRow{
						{
							ID:              "general.notification_tier",
							Title:           "What may ring",
							Help:            "Choose whether this device rings only when Aura needs you or also when tasks finish.",
							Kind:            "choice",
							SearchTerms:     []string{"ring", "notifications", "alerts", "needs me", "all finished", "dering", "notifikasi", "pemberitahuan"},
							LocalOnlyDevice: true,
						},
						{
							ID:          "general.quiet_hours",
							Title:       "Quiet hours",
							Help:        "Hold non-urgent alerts overnight in your time zone.",
							Kind:        "switch",
							Fields:      []string{"/broadcast/quiet_hours/enabled", "/broadcast/quiet_hours/start", "/broadcast/quiet_hours/end", "/broadcast/timezone"},
							SearchTerms: []string{"quiet hours", "do not disturb", "night", "sleep", "jam tenang", "jangan ganggu", "malam"},
						},
					},
				},
				{
					ID:    "this_device",
					Title: "This device",
					Rows: []appchannel.SettingsPageRow{
						{
							ID:              "general.device_lock",
							Title:           "Lock Aura",
							Help:            "Require biometrics or passcode before opening Aura on this phone.",
							Kind:            "switch",
							SearchTerms:     []string{"lock", "biometric", "fingerprint", "face id", "pin", "kunci", "sidik jari"},
							LocalOnlyDevice: true,
						},
						{
							ID:              "general.autostart",
							Title:           "Start with this computer",
							Help:            "Open Aura automatically when you sign in on desktop.",
							Kind:            "switch",
							SearchTerms:     []string{"start with computer", "autostart", "startup", "login", "mulai otomatis"},
							LocalOnlyDevice: true,
						},
						{
							ID:              "general.shortcut",
							Title:           "Call Aura from anywhere",
							Help:            "Global desktop keyboard shortcut to open Aura.",
							Kind:            "action",
							SearchTerms:     []string{"shortcut", "hotkey", "keyboard", "wayland", "pintasan", "pintas"},
							LocalOnlyDevice: true,
						},
					},
				},
			},
		},
		{
			ID:          "safety",
			Title:       "Safety",
			Description: "What Aura can do, privacy, automatic checker, and fixed limits.",
			Route:       "/settings/safety",
			Order:       2,
			Groups: []appchannel.SettingsPageGroup{
				{
					ID:    "freedom",
					Title: "Freedom & protection",
					Rows: []appchannel.SettingsPageRow{
						{
							ID:          "safety.approval_mode",
							Title:       "When Aura asks first",
							Help:        "Control whether Aura asks before taking actions.",
							Kind:        "choice",
							Fields:      []string{"/security/approval_mode"},
							SearchTerms: []string{"approval", "permission", "ask first", "freedom", "safety", "persetujuan", "izin", "keamanan"},
						},
						{
							ID:          "safety.sandbox_mode",
							Title:       "Sandbox protection",
							Help:        "Keep shell and file actions contained inside isolated sandboxes.",
							Kind:        "choice",
							Fields:      []string{"/security/sandbox_mode"},
							RestartHint: "restart",
							SearchTerms: []string{"sandbox", "isolation", "containment", "keamanan"},
						},
					},
				},
				{
					ID:    "abilities",
					Title: "What Aura can do",
					Rows: []appchannel.SettingsPageRow{
						{
							ID:          "safety.ability_web",
							Title:       "Search and read the web",
							Help:        "Search online and read public web pages.",
							Kind:        "switch",
							Fields:      []string{"/capabilities/enabled"},
							Route:       "/settings/safety/abilities",
							RestartHint: "restart_on_enable",
							SearchTerms: []string{"web", "search", "internet", "read web", "cari", "penelusuran", "web"},
						},
						{
							ID:          "safety.ability_files_commands",
							Title:       "Files and commands",
							Help:        "Read and edit project files, run terminal commands, and use the sandboxed code interpreter.",
							Kind:        "switch",
							Fields:      []string{"/capabilities/enabled"},
							Route:       "/settings/safety/abilities",
							RestartHint: "restart_on_enable",
							SearchTerms: []string{"files", "commands", "terminal", "shell", "code interpreter", "berkas", "perintah"},
						},
						{
							ID:          "safety.ability_browser",
							Title:       "Use a web browser",
							Help:        "Navigate interactive websites inside a sandboxed browser.",
							Kind:        "switch",
							Fields:      []string{"/capabilities/enabled"},
							Route:       "/settings/safety/abilities",
							RestartHint: "restart_on_enable",
							SearchTerms: []string{"browser", "website", "headless", "peramban"},
						},
						{
							ID:          "safety.ability_screen",
							Title:       "Control a screen",
							Help:        "View and operate a desktop screen with live pause and takeover.",
							Kind:        "switch",
							Fields:      []string{"/capabilities/enabled", "/desktop/enabled"},
							Route:       "/settings/safety/abilities",
							RestartHint: "restart_on_enable",
							SearchTerms: []string{"screen", "desktop", "astral", "control screen", "layar", "kontrol layar"},
						},
						{
							ID:          "safety.ability_smarthome",
							Title:       "Smart home",
							Help:        "Connect to Home Assistant to check and control home devices.",
							Kind:        "switch",
							Fields:      []string{"/smarthome/enabled"},
							Route:       "/settings/safety/abilities",
							RestartHint: "restart_on_enable",
							SearchTerms: []string{"smart home", "home assistant", "lights", "thermostat", "rumah pintar", "lampu"},
						},
						{
							ID:          "safety.ability_meetings",
							Title:       "Meetings",
							Help:        "Join or record meetings and take notes.",
							Kind:        "switch",
							Fields:      []string{"/meetings/enabled"},
							Route:       "/settings/safety/abilities",
							SearchTerms: []string{"meetings", "meeting", "notes", "transcript", "rapat", "transkrip"},
						},
						{
							ID:          "safety.ability_calls",
							Title:       "Phone calls & Discord live voice",
							Help:        "Place or answer phone calls and join allowlisted Discord voice channels.",
							Kind:        "switch",
							Fields:      []string{"/telephony/enabled", "/capabilities/enabled"},
							Route:       "/settings/safety/abilities",
							RestartHint: "restart_on_enable",
							SearchTerms: []string{"phone", "calls", "telephony", "discord voice", "telepon", "panggilan"},
						},
						{
							ID:          "safety.ability_buying",
							Title:       "Buying things",
							Help:        "Allow owner-approved purchases using a capped spending card.",
							Kind:        "switch",
							Fields:      []string{"/purchases/enabled"},
							Route:       "/settings/safety/abilities",
							RestartHint: "restart_on_enable",
							SearchTerms: []string{"buying", "purchases", "card", "payment", "shopping", "belanja", "pembelian", "bayar"},
						},
					},
				},
				{
					ID:    "privacy",
					Title: "Privacy",
					Rows: []appchannel.SettingsPageRow{
						{
							ID:          "safety.privacy_mode",
							Title:       "Where your data goes",
							Help:        "Choose between cloud AI, scrubbing sensitive details first, or keeping AI strictly on this computer.",
							Kind:        "choice",
							Fields:      []string{"/privacy/mode", "/privacy/egress_scrub", "/privacy/local_ner_enabled", "/privacy/classes", "/privacy/custom_terms"},
							Route:       "/settings/safety/privacy",
							SearchTerms: []string{"privacy", "local only", "scrub", "private", "never leave", "privasi", "lokal", "rahasia"},
						},
					},
				},
				{
					ID:    "more",
					Title: "More",
					Rows: []appchannel.SettingsPageRow{
						{
							ID:          "safety.checker",
							Title:       "Automatic checker",
							Help:        "Second-opinion safety review on sensitive actions.",
							Kind:        "link",
							Fields:      []string{"/reviewer/enabled", "/reviewer/advisory_on_escalated", "/reviewer/model_route", "/reviewer/budget/daily_cap_micros", "/reviewer/budget/monthly_cap_micros"},
							Route:       "/settings/safety/checker",
							SearchTerms: []string{"checker", "reviewer", "second opinion", "audit", "pemeriksa"},
						},
						{
							ID:          "safety.limits",
							Title:       "Limits nobody can change",
							Help:        "Hard constitution boundaries that neither Aura nor prompts can override.",
							Kind:        "link",
							Fields:      []string{"/constitution/enabled", "/constitution/required", "/constitution/anchor_path"},
							Route:       "/settings/safety/limits",
							SearchTerms: []string{"limits", "constitution", "hard rules", "boundaries", "aturan tetap", "batasan"},
						},
						{
							ID:          "safety.heir",
							Title:       "If something happens to you",
							Help:        "What happens if you stop answering, and the mail account that tells your people.",
							Kind:        "link",
							Fields:      []string{"/constitution/dead_man_grace_hours", "/constitution/notice_mail/host", "/constitution/notice_mail/port", "/constitution/notice_mail/username", "/constitution/notice_mail/from", "/constitution/notice_mail/password_ref"},
							Route:       "/settings/safety/heir",
							SearchTerms: []string{"heir", "legacy", "dead man", "emergency", "ahli waris", "darurat"},
						},
						{
							ID:          "safety.buying",
							Title:       "Buying things",
							Help:        "Spending card issuer, approval rules, and allowed payment hosts.",
							Kind:        "link",
							Fields:      []string{"/purchases/require_biometric_app_approval", "/purchases/issuer/provider", "/purchases/issuer/api_key_ref", "/purchases/allowed_psp_hosts"},
							Route:       "/settings/safety/buying",
							SearchTerms: []string{"buying", "purchases", "spending card", "issuer", "belanja", "pembelian"},
						},
					},
				},
			},
		},
		{
			ID:          "ai",
			Title:       "AI model and spending",
			Description: "Monthly cost breakdown, daily and monthly spending limits, and connected AIs.",
			Route:       "/settings/ai",
			Order:       3,
			Groups: []appchannel.SettingsPageGroup{
				{
					ID:    "spending",
					Title: "Cost & spending limits",
					Rows: []appchannel.SettingsPageRow{
						{
							ID:          "ai.cost_summary",
							Title:       "Spent this month",
							Help:        "See what each part of Aura spent and drill into top items.",
							Kind:        "state",
							SearchTerms: []string{"cost", "spent", "spending", "bill", "money", "usage", "biaya", "pengeluaran", "uang"},
						},
						{
							ID:          "ai.daily_limit",
							Title:       "Daily limit",
							Help:        "Maximum AI spend per day across Aura.",
							Kind:        "number",
							Fields:      []string{"/usage/daily_budget_micros", "/usage/currency"},
							SearchTerms: []string{"daily limit", "daily budget", "spending cap", "limit", "batas harian", "anggaran harian"},
						},
						{
							ID:          "ai.monthly_limit",
							Title:       "Monthly limit",
							Help:        "Maximum AI spend per calendar month.",
							Kind:        "number",
							Fields:      []string{"/usage/monthly_budget_micros"},
							SearchTerms: []string{"monthly limit", "monthly budget", "batas bulanan", "anggaran bulanan"},
						},
						{
							ID:          "ai.pool_limits",
							Title:       "Background & automation limits",
							Help:        "Separate daily and monthly caps for automations, memory upkeep, and self-improvement.",
							Kind:        "number",
							Fields:      []string{"/usage/proactive_daily_budget_micros", "/usage/proactive_monthly_budget_micros", "/usage/self_improvement_daily_budget_micros", "/usage/self_improvement_monthly_budget_micros", "/usage/consolidation_daily_budget_micros", "/usage/consolidation_monthly_budget_micros"},
							SearchTerms: []string{"automation budget", "upkeep budget", "proactive limit", "batas otomatisasi"},
						},
					},
				},
				{
					ID:    "which_ai",
					Title: "Which AI does what",
					Rows: []appchannel.SettingsPageRow{
						{
							ID:          "ai.routes",
							Title:       "Which AI does what",
							Help:        "Choose your everyday AI, deep thinking AI, quick AI, and fallbacks.",
							Kind:        "choice",
							Fields:      []string{"/model_routes/*/candidates", "/models/routing/*", "/models/adaptive/enabled", "/models/adaptive/fast_route", "/models/adaptive/deep_route", "/models/adaptive/edge_route"},
							SearchTerms: []string{"model", "ai", "everyday", "deep", "fast", "fallback", "route", "model ai", "pilihan ai"},
						},
						{
							ID:          "ai.pictures",
							Title:       "Pictures",
							Help:        "Model and spending limits for creating and editing images.",
							Kind:        "choice",
							Fields:      []string{"/image_generation/enabled", "/image_generation/route/primary", "/image_generation/route/fallbacks", "/image_generation/daily_budget_micros", "/image_generation/monthly_budget_micros"},
							SearchTerms: []string{"pictures", "images", "image generation", "draw", "gambar", "buat gambar"},
						},
					},
				},
				{
					ID:    "providers",
					Title: "Your AIs",
					Rows: []appchannel.SettingsPageRow{
						{
							ID:          "ai.providers",
							Title:       "Your AIs",
							Help:        "Connect cloud providers or local Ollama models and manage keys.",
							Kind:        "action",
							Fields:      []string{"/models/providers/*/api_key_ref", "/models/providers/*/base_url", "/models/providers/*/protocol", "/models/definitions/*/model", "/models/definitions/*/provider", "/models/definitions/*/api_key_ref", "/models/definitions/*/base_url", "/models/definitions/*/protocol"},
							SearchTerms: []string{"provider", "openai", "anthropic", "claude", "gemini", "ollama", "openrouter", "key", "penyedia ai", "kunci ai"},
						},
					},
				},
			},
		},
		{
			ID:          "channels",
			Title:       "Channels",
			Description: "Messengers, email, who may write to Aura, and where Aura sends alerts.",
			Route:       "/settings/channels",
			Order:       4,
			Groups: []appchannel.SettingsPageGroup{
				{
					ID:    "messengers",
					Title: "Connected channels",
					Rows: []appchannel.SettingsPageRow{
						{
							ID:          "channels.telegram",
							Title:       "Telegram",
							Help:        "Chat with Aura on Telegram.",
							Kind:        "link",
							Fields:      []string{"/channels/telegram/enabled", "/channels/telegram/accounts[]/name", "/channels/telegram/accounts[]/bot_token_ref", "/channels/telegram/accounts[]/allowed_user_ids", "/channels/telegram/accounts[]/allowed_chat_ids", "/channels/telegram/accounts[]/accept_private_chats"},
							Route:       "/settings/channels/telegram",
							SearchTerms: []string{"telegram", "messenger", "chat", "pesan"},
						},
						{
							ID:          "channels.discord",
							Title:       "Discord",
							Help:        "Chat with Aura in Discord DMs or allowlisted servers.",
							Kind:        "link",
							Fields:      []string{"/channels/discord/enabled", "/channels/discord/accounts[]/name", "/channels/discord/accounts[]/bot_token_ref", "/channels/discord/accounts[]/allowed_user_ids", "/channels/discord/accounts[]/allowed_channel_ids", "/channels/discord/accounts[]/allowed_guild_ids", "/channels/discord/accounts[]/accept_dms"},
							Route:       "/settings/channels/discord",
							SearchTerms: []string{"discord", "messenger", "server"},
						},
						{
							ID:          "channels.email",
							Title:       "Email",
							Help:        "Connect IMAP and SMTP accounts.",
							Kind:        "link",
							Fields:      []string{"/channels/email/enabled", "/channels/email/accounts[]/name", "/channels/email/accounts[]/address", "/channels/email/accounts[]/allowed_senders"},
							Route:       "/settings/channels/email",
							SearchTerms: []string{"email", "mail", "imap", "smtp", "surel"},
						},
						{
							ID:          "channels.slack",
							Title:       "Slack",
							Help:        "Connect a Slack workspace.",
							Kind:        "link",
							Fields:      []string{"/channels/slack/enabled", "/channels/slack/bot_token_ref", "/channels/slack/app_token_ref", "/channels/slack/allowed_user_ids", "/channels/slack/allowed_conversation_ids"},
							Route:       "/settings/channels/slack",
							RestartHint: "restart",
							SearchTerms: []string{"slack", "workspace"},
						},
						{
							ID:          "channels.matrix",
							Title:       "Matrix",
							Help:        "Connect an end-to-end encrypted Matrix account.",
							Kind:        "link",
							Fields:      []string{"/channels/matrix/enabled", "/channels/matrix/homeserver", "/channels/matrix/user_id", "/channels/matrix/access_token_ref", "/channels/matrix/allowed_user_ids", "/channels/matrix/allowed_room_ids"},
							Route:       "/settings/channels/matrix",
							RestartHint: "restart",
							SearchTerms: []string{"matrix", "element", "e2ee"},
						},
					},
				},
				{
					ID:    "who_and_where",
					Title: "Who may write & where Aura sends",
					Rows: []appchannel.SettingsPageRow{
						{
							ID:          "channels.owner_identities",
							Title:       "Who counts as you",
							Help:        "Messenger and email accounts recognized as the owner. Changing this requires proof.",
							Kind:        "action",
							Fields:      []string{"/owner/identities"},
							SearchTerms: []string{"who may write", "owner identity", "identities", "guest", "siapa boleh menulis", "identitas pemilik"},
						},
						{
							ID:          "channels.broadcast_destinations",
							Title:       "Where Aura sends alerts",
							Help:        "Choose which channels receive questions that need you and automation results.",
							Kind:        "choice",
							Fields:      []string{"/broadcast/owner_destination", "/broadcast/destinations/*", "/broadcast/fallback/*"},
							SearchTerms: []string{"destinations", "broadcast", "alerts", "questions", "tujuan pesan", "saluran"},
						},
					},
				},
			},
		},
		{
			ID:          "sign_in",
			Title:       "Phones and computers",
			Description: "Paired phones, active browser sessions, passkeys, and remote connection.",
			Route:       "/settings/sign-in",
			Order:       5,
			Groups: []appchannel.SettingsPageGroup{
				{
					ID:    "devices",
					Title: "Connected devices & sign-in",
					Rows: []appchannel.SettingsPageRow{
						{
							ID:          "sign_in.connect_phone",
							Title:       "Connect a phone",
							Help:        "Show a pairing code or QR code for a new phone.",
							Kind:        "action",
							SearchTerms: []string{"connect phone", "pair", "qr", "phone", "mobile", "hubungkan ponsel", "hp", "kode qr"},
						},
						{
							ID:          "sign_in.sessions",
							Title:       "Active devices & sessions",
							Help:        "Review paired devices, sign out browsers, and set how long sign-ins stay active.",
							Kind:        "state",
							Fields:      []string{"/channels/app/web/stay_days", "/channels/app/web/max_days", "/channels/app/max_devices", "/channels/app/device_idle_expiry"},
							SearchTerms: []string{"sessions", "devices", "sign out", "browsers", "active", "sesi", "perangkat", "keluar"},
						},
						{
							ID:          "sign_in.passkeys",
							Title:       "Passkeys",
							Help:        "Add or remove passkeys used to sign in and confirm sensitive changes.",
							Kind:        "action",
							SearchTerms: []string{"passkey", "passkeys", "webauthn", "fingerprint", "face id", "kunci sandi", "masuk"},
						},
					},
				},
				{
					ID:    "connection",
					Title: "Connection",
					Rows: []appchannel.SettingsPageRow{
						{
							ID:          "sign_in.remote_connection",
							Title:       "Reach Aura away from home",
							Help:        "Encrypted relay connection or your own HTTPS phone address.",
							Kind:        "state",
							Fields:      []string{"/channels/app/relay/enabled", "/channels/app/relay/url", "/channels/app/phone_address", "/channels/app/public_base_url"},
							SearchTerms: []string{"remote", "relay", "phone address", "outside home", "koneksi jarak jauh", "alamat"},
						},
						{
							ID:          "sign_in.push_service",
							Title:       "Use Aura's service for notifications",
							Help:        "Deliver encrypted text-free push notifications to your phones.",
							Kind:        "switch",
							Fields:      []string{"/channels/app/push/gateway_allowed"},
							SearchTerms: []string{"push", "push service", "notification service", "gateway", "layanan notifikasi"},
						},
					},
				},
			},
		},
		{
			ID:          "voice",
			Title:       "Voice",
			Description: "How Aura sounds, when it speaks, voice notes, and Talk limits.",
			Route:       "/settings/voice",
			Order:       6,
			Groups: []appchannel.SettingsPageGroup{
				{
					ID:    "speaking",
					Title: "Voice & speaking",
					Rows: []appchannel.SettingsPageRow{
						{
							ID:          "voice.reply_mode",
							Title:       "When Aura speaks",
							Help:        "Off, only when you send voice, or always reply aloud.",
							Kind:        "choice",
							Fields:      []string{"/speech/tts/enabled", "/speech/tts/reply_mode", "/speech/tts/fallback_to_text"},
							SearchTerms: []string{"when it speaks", "voice replies", "tts", "speak", "suara", "bicara", "kapan bicara"},
						},
						{
							ID:          "voice.voice_picker",
							Title:       "Voice & speed",
							Help:        "Choose Aura's speaking voice, provider, and playback speed.",
							Kind:        "choice",
							Fields:      []string{"/speech/tts_provider", "/speech/tts/voice", "/speech/tts/speed", "/speech/tts/format"},
							SearchTerms: []string{"voice", "speed", "accent", "hear", "pilih suara", "kecepatan"},
						},
						{
							ID:          "voice.listening",
							Title:       "Voice notes",
							Help:        "Transcribe spoken messages sent to Aura.",
							Kind:        "choice",
							Fields:      []string{"/speech/voice_notes/enabled", "/speech/stt_provider", "/speech/voice_notes/default_language"},
							SearchTerms: []string{"voice notes", "transcription", "microphone", "stt", "pesan suara", "transkripsi"},
						},
					},
				},
				{
					ID:    "talk_and_calls",
					Title: "Talk & calls",
					Rows: []appchannel.SettingsPageRow{
						{
							ID:          "voice.talk",
							Title:       "Live Talk",
							Help:        "Live conversation mode, camera vision during Talk, and per-session spending limit.",
							Kind:        "choice",
							Fields:      []string{"/talk/realtime/adapter", "/talk/realtime/full_duplex", "/talk/realtime/max_session_usd", "/talk/realtime/max_session_duration", "/talk/realtime/vision_enabled"},
							SearchTerms: []string{"talk", "live voice", "talk limit", "percakapan suara", "batas bicara"},
						},
						{
							ID:          "voice.telephony",
							Title:       "Phone call limits",
							Help:        "Per-call and monthly spending limits for phone calls.",
							Kind:        "number",
							Fields:      []string{"/telephony/max_call_usd", "/telephony/monthly_budget_usd", "/telephony/max_call_duration"},
							SearchTerms: []string{"phone calls", "call budget", "telephony", "panggilan telepon"},
						},
					},
				},
			},
		},
		{
			ID:          "advanced",
			Title:       "Advanced",
			Description: "Saved keys, portable data copies, change history, developers, and all settings.",
			Route:       "/settings/advanced",
			Order:       7,
			Groups: []appchannel.SettingsPageGroup{
				{
					ID:    "tools",
					Title: "Keys, data & history",
					Rows: []appchannel.SettingsPageRow{
						{
							ID:              "advanced.keys",
							Title:           "Saved keys",
							Help:            "See encrypted secrets stored in Aura's vault, what uses them, and when they were last used.",
							Kind:            "link",
							AdvancedSubpage: "keys",
							Route:           "/settings/advanced/keys",
							SearchTerms:     []string{"saved keys", "secrets", "vault", "credentials", "kunci tersimpan", "rahasia"},
						},
						{
							ID:              "advanced.data",
							Title:           "Your data",
							Help:            "Save an encrypted copy, open a copy on a new computer, or delete everything.",
							Kind:            "link",
							Fields:          []string{"/archive/directory", "/archive/default_encrypted"},
							AdvancedSubpage: "data",
							Route:           "/settings/advanced/data",
							SearchTerms:     []string{"data", "copy", "export", "import", "move", "delete everything", "erase", "salinan", "ekspor", "impor", "pindah", "hapus semua"},
						},
						{
							ID:              "advanced.changes",
							Title:           "What was changed",
							Help:            "Review every settings change and undo individual changes.",
							Kind:            "link",
							AdvancedSubpage: "changes",
							Route:           "/settings/advanced/changes",
							SearchTerms:     []string{"changes", "history", "undo", "revisions", "rollback", "riwayat", "perubahan", "urungkan"},
						},
						{
							ID:              "advanced.all",
							Title:           "All settings",
							Help:            "Full searchable settings tree with YAML export and import.",
							Kind:            "link",
							AdvancedSubpage: "all",
							Route:           "/settings/advanced/all",
							SearchTerms:     []string{"all settings", "raw", "yaml", "advanced", "semua pengaturan"},
						},
						{
							ID:              "advanced.developers",
							Title:           "For developers",
							Help:            "API keys, HTTP chat, MCP server, agent federation, telemetry, and server address.",
							Kind:            "link",
							Fields:          []string{"/server/host", "/server/port", "/channels/http/enabled", "/channels/http/listen_address", "/mcp_server/enabled", "/mcp_server/http_enabled", "/federation/a2a_server_enabled", "/federation/a2a_client_enabled", "/delegation/enabled", "/telemetry/exporter", "/telemetry/endpoint", "/diagnostics/enabled", "/logging/level"},
							AdvancedSubpage: "developers",
							Route:           "/settings/advanced/developers",
							SearchTerms:     []string{"developers", "api keys", "http", "mcp server", "federation", "telemetry", "webhooks", "pengembang", "kunci api"},
						},
						{
							ID:          "advanced.sync",
							Title:       "Sync with Git",
							Help:        "Keep skills and templates synced with a Git repository.",
							Kind:        "action",
							Fields:      []string{"/sync/enabled", "/sync/remote", "/sync/branch", "/sync/interval"},
							SearchTerms: []string{"git sync", "sync", "repository", "git", "sinkronisasi"},
						},
						{
							ID:          "advanced.health_link",
							Title:       "Health and updates",
							Help:        "Backups, software updates, runtimes, self-improvement, and diagnostics.",
							Kind:        "link",
							Route:       "/health",
							SearchTerms: []string{"health", "backups", "updates", "self improvement", "incidents", "kesehatan", "cadangan", "pembaruan"},
						},
					},
				},
			},
		},
	}
}

func SettingsRedirectsCatalog() []SettingsRedirect {
	return []SettingsRedirect{
		{Kind: "legacy_domain", From: "appearance", Destination: "/settings/general"},
		{Kind: "legacy_domain", From: "aura_astral", Destination: "/settings/safety/abilities"},
		{Kind: "legacy_domain", From: "remote_access", Destination: "/settings/sign-in"},
		{Kind: "legacy_domain", From: "projects", Destination: "/projects"},
		{Kind: "legacy_domain", From: "models", Destination: "/settings/ai"},
		{Kind: "legacy_domain", From: "personas", Destination: "/team"},
		{Kind: "legacy_domain", From: "memory", Destination: "/memory"},
		{Kind: "legacy_domain", From: "channels", Destination: "/settings/channels"},
		{Kind: "legacy_domain", From: "voice_media", Destination: "/settings/voice"},
		{Kind: "legacy_domain", From: "tools_extensions", Destination: "/apps"},
		{Kind: "legacy_domain", From: "proactive_broadcast", Destination: "/automations"},
		{Kind: "legacy_domain", From: "secrets", Destination: "/settings/advanced/keys"},
		{Kind: "legacy_domain", From: "security_reviewer", Destination: "/settings/safety"},
		{Kind: "legacy_domain", From: "fiduciary_privacy", Destination: "/settings/safety/privacy"},
		{Kind: "legacy_domain", From: "self_improvement", Destination: "/health/improve"},
		{Kind: "legacy_domain", From: "sessions_devices", Destination: "/settings/sign-in"},
		{Kind: "legacy_domain", From: "nodes", Destination: "/devices"},
		{Kind: "legacy_domain", From: "mesh_sync", Destination: "/devices"},
		{Kind: "legacy_domain", From: "operations_runtime", Destination: "/health"},
		{Kind: "legacy_domain", From: "all_settings", Destination: "/settings/advanced/all"},
		{Kind: "legacy_domain", From: "revisions", Destination: "/settings/advanced/changes"},

		{Kind: "legacy_alias", From: "cognition", Destination: "/memory"},
		{Kind: "legacy_alias", From: "media", Destination: "/settings/voice"},
		{Kind: "legacy_alias", From: "tools", Destination: "/apps"},
		{Kind: "legacy_alias", From: "broadcast", Destination: "/automations"},
		{Kind: "legacy_alias", From: "security", Destination: "/settings/safety"},
		{Kind: "legacy_alias", From: "sessions", Destination: "/settings/sign-in"},
		{Kind: "legacy_alias", From: "mesh", Destination: "/settings/advanced"},
		{Kind: "legacy_alias", From: "operations", Destination: "/health"},
		{Kind: "legacy_alias", From: "advanced", Destination: "/settings/advanced/all"},

		{Kind: "cross_link", From: "/settings/models", Destination: "/settings/ai"},
		{Kind: "cross_link", From: "/settings/budget", Destination: "/settings/ai"},
		{Kind: "cross_link", From: "/settings/devices", Destination: "/settings/sign-in"},
		{Kind: "cross_link", From: "/settings/notifications", Destination: "/settings/general#notifications"},
		{Kind: "cross_link", From: "/settings/remote_access", Destination: "/settings/sign-in"},
		{Kind: "cross_link", From: "/settings/this-phone", Destination: "/settings/sign-in"},
		{Kind: "cross_link", From: "/operations/reviewer", Destination: "/settings/safety"},
		{Kind: "cross_link", From: "/operations/panic", Destination: "/settings/safety"},
		{Kind: "cross_link", From: "/settings/safety/legacy", Destination: "/settings/safety/heir"},
	}
}

var (
	bootstrapSchemaFields = map[string]bool{
		"version":          true,
		"storage.path":     true,
		"master_key_ref":   true,
		"bootstrap_listen": true,
		"config_mode":      true,
		"safe_mode":        true,
	}

	featurePageSchemaSections = map[string]string{
		"agents":           "feature:team",
		"bindings":         "feature:team",
		"staff":            "feature:team",
		"children":         "feature:team",
		"command_center":   "feature:team",
		"memory":           "feature:memory",
		"profile":          "feature:memory",
		"knowledge":        "feature:memory",
		"plan":             "feature:memory",
		"plugins":          "feature:apps",
		"mcp":              "feature:apps",
		"skills":           "feature:apps",
		"registry":         "feature:apps",
		"proactive":        "feature:automations",
		"scheduler":        "feature:automations",
		"goals":            "feature:automations",
		"webhook":          "feature:automations",
		"workflows":        "feature:automations",
		"hooks":            "feature:automations",
		"nodes":            "feature:devices",
		"ambient":          "feature:devices",
		"canvas":           "feature:devices",
		"smarthome":        "feature:devices",
		"health":           "feature:health",
		"self_improvement": "feature:health",
		"limitations":      "feature:health",
		"storage":          "feature:health",
	}

	allSettingsOnlySchemaSections = map[string]bool{
		"access":           true,
		"archive":          true,
		"broadcast":        true,
		"browser":          true,
		"capabilities":     true,
		"channels":         true,
		"code_mode":        true,
		"constitution":     true,
		"context":          true,
		"delegation":       true,
		"desktop":          true,
		"diagnostics":      true,
		"federation":       true,
		"image_generation": true,
		"interpreter":      true,
		"logging":          true,
		"lsp":              true,
		"mcp_server":       true,
		"meetings":         true,
		"mesh":             true,
		"model_routes":     true,
		"models":           true,
		"owner":            true,
		"privacy":          true,
		"purchases":        true,
		"replay":           true,
		"resilience":       true,
		"reviewer":         true,
		"runtime":          true,
		"security":         true,
		"server":           true,
		"speech":           true,
		"sync":             true,
		"talk":             true,
		"telemetry":        true,
		"telephony":        true,
		"terminal":         true,
		"tools":            true,
		"usage":            true,
		"vision":           true,
	}
)

type settingsRowFieldEntry struct {
	rowID    string
	rowTitle string
	pattern  string
}

var cachedSettingsRowFields = sync.OnceValue(func() []settingsRowFieldEntry {
	pages := SettingsPagesCatalog()
	var entries []settingsRowFieldEntry
	for i := range pages {
		for j := range pages[i].Groups {
			for k := range pages[i].Groups[j].Rows {
				row := pages[i].Groups[j].Rows[k]
				for _, ptr := range row.Fields {
					dot := jsonPointerToSchemaDotPath(ptr)
					if dot == "" {
						continue
					}
					entries = append(entries, settingsRowFieldEntry{
						rowID:    row.ID,
						rowTitle: row.Title,
						pattern:  dot,
					})
				}
			}
		}
	}
	return entries
})

func jsonPointerToSchemaDotPath(ptr string) string {
	trimmed := strings.TrimSpace(ptr)
	trimmed = strings.TrimPrefix(trimmed, "/")
	if trimmed == "" {
		return ""
	}
	parts := strings.Split(trimmed, "/")
	for i := range parts {
		p := strings.ReplaceAll(parts[i], "~1", "/")
		p = strings.ReplaceAll(p, "~0", "~")
		parts[i] = p
	}
	return strings.Join(parts, ".")
}

func schemaPathMatchesPattern(schemaPath, pattern string) bool {
	if schemaPath == pattern {
		return true
	}
	sParts := strings.Split(schemaPath, ".")
	pParts := strings.Split(pattern, ".")
	if len(sParts) != len(pParts) {
		return false
	}
	for i := range pParts {
		pp := pParts[i]
		sp := sParts[i]
		if pp == sp || pp == "*" {
			continue
		}
		if strings.HasSuffix(pp, "[]") && strings.TrimSuffix(pp, "[]") == strings.TrimSuffix(sp, "[]") {
			continue
		}
		if strings.HasSuffix(pp, "[]") {
			base := strings.TrimSuffix(pp, "[]")
			if strings.HasPrefix(sp, base+"[") && strings.HasSuffix(sp, "]") {
				continue
			}
		}
		return false
	}
	return true
}

func SchemaFieldHome(schemaPath string) (string, bool) {
	p := strings.TrimSpace(schemaPath)
	if p == "" {
		return "", false
	}
	if bootstrapSchemaFields[p] {
		return "bootstrap", true
	}
	for _, entry := range cachedSettingsRowFields() {
		if schemaPathMatchesPattern(p, entry.pattern) {
			return "settings_page:" + entry.rowID, true
		}
	}
	section := p
	if head, _, found := strings.Cut(p, "."); found {
		section = head
	}
	if idx := strings.IndexByte(section, '['); idx >= 0 {
		section = section[:idx]
	}
	if home, ok := featurePageSchemaSections[section]; ok {
		return home, true
	}
	if allSettingsOnlySchemaSections[section] {
		return "all_settings_only", true
	}
	return "", false
}

func RowTitleForPath(dotPath string) string {
	p := strings.TrimSpace(dotPath)
	if p == "" {
		return ""
	}
	for _, entry := range cachedSettingsRowFields() {
		if schemaPathMatchesPattern(p, entry.pattern) {
			return entry.rowTitle
		}
	}
	normalized := normalizeMetaPath(p)
	for _, entry := range cachedSettingsRowFields() {
		if schemaPathMatchesPattern(normalized, entry.pattern) {
			return entry.rowTitle
		}
	}
	if label := enrichedLabelForPath(p); label != "" {
		return label
	}
	parts := strings.Split(p, ".")
	last := parts[len(parts)-1]
	return strings.ReplaceAll(last, "_", " ")
}

func enrichedLabelForPath(dotPath string) string {
	table := loadEnrichedSchemaEntries()
	if e, ok := table[dotPath]; ok && strings.TrimSpace(e.Label) != "" {
		return strings.TrimSpace(e.Label)
	}
	normalized := normalizeMetaPath(dotPath)
	if e, ok := table[normalized]; ok && strings.TrimSpace(e.Label) != "" {
		return strings.TrimSpace(e.Label)
	}
	parts := strings.Split(dotPath, ".")
	for i := range parts {
		if idx := strings.IndexByte(parts[i], '['); idx >= 0 {
			parts[i] = parts[i][:idx] + "[]"
		}
	}
	if e, ok := table[strings.Join(parts, ".")]; ok && strings.TrimSpace(e.Label) != "" {
		return strings.TrimSpace(e.Label)
	}
	if len(parts) >= 2 {
		wildcarded := slices.Clone(parts)
		wildcarded[1] = "*"
		if e, ok := table[strings.Join(wildcarded, ".")]; ok && strings.TrimSpace(e.Label) != "" {
			return strings.TrimSpace(e.Label)
		}
	}
	return ""
}

func FilterSettingsPagesForViewOnly(pages []appchannel.SettingsPage) []appchannel.SettingsPage {
	if len(pages) == 0 {
		return pages
	}
	out := make([]appchannel.SettingsPage, 0, len(pages))
	for i := range pages {
		p := pages[i]
		groups := make([]appchannel.SettingsPageGroup, 0, len(p.Groups))
		for j := range p.Groups {
			g := p.Groups[j]
			rows := make([]appchannel.SettingsPageRow, 0, len(g.Rows))
			for k := range g.Rows {
				row := g.Rows[k]
				switch row.AdvancedSubpage {
				case "keys", "developers", "all":
					continue
				}
				rows = append(rows, row)
			}
			if len(rows) > 0 {
				g.Rows = rows
				groups = append(groups, g)
			}
		}
		p.Groups = groups
		out = append(out, p)
	}
	return out
}

var (
	viewOnlyDeniedTopSections = map[string]bool{
		"server":      true,
		"mcp_server":  true,
		"federation":  true,
		"delegation":  true,
		"telemetry":   true,
		"diagnostics": true,
		"webhook":     true,
		"sync":        true,
		"mesh":        true,
		"archive":     true,
		"logging":     true,
		"runtime":     true,
		"replay":      true,
		"resilience":  true,
		"terminal":    true,
		"health":      true,
		"storage":     true,
	}

	viewOnlyDeniedPrefixes = []string{
		"channels.http",
		"owner.identities",
		"version",
		"master_key_ref",
		"bootstrap_listen",
		"config_mode",
		"safe_mode",
		"storage.path",
	}
)

func visibleRowPatterns(pages []appchannel.SettingsPage) []string {
	var patterns []string
	for i := range pages {
		for j := range pages[i].Groups {
			for k := range pages[i].Groups[j].Rows {
				for _, ptr := range pages[i].Groups[j].Rows[k].Fields {
					if dot := jsonPointerToSchemaDotPath(ptr); dot != "" {
						patterns = append(patterns, dot)
					}
				}
			}
		}
	}
	return patterns
}

func pathMatchesVisiblePattern(dotPath, pattern string) bool {
	if schemaPathMatchesPattern(dotPath, pattern) {
		return true
	}
	if strings.HasPrefix(dotPath, pattern+".") {
		return true
	}
	sParts := strings.Split(dotPath, ".")
	pParts := strings.Split(pattern, ".")
	if len(sParts) > len(pParts) && schemaPathMatchesPattern(strings.Join(sParts[:len(pParts)], "."), pattern) {
		return true
	}
	return false
}

func isViewOnlyPathAllowed(dotPath string, patterns []string) bool {
	p := strings.TrimSpace(dotPath)
	if p == "" {
		return false
	}
	if bootstrapSchemaFields[p] || FieldMetaForPath(p).Tier == TierBootstrap {
		return false
	}
	top := p
	if head, _, found := strings.Cut(p, "."); found {
		top = head
	}
	if idx := strings.IndexByte(top, '['); idx >= 0 {
		top = top[:idx]
	}
	if viewOnlyDeniedTopSections[top] {
		return false
	}
	for _, denied := range viewOnlyDeniedPrefixes {
		if p == denied || strings.HasPrefix(p, denied+".") {
			return false
		}
	}
	if isSensitiveConflictField(p, nil) {
		return false
	}
	for _, pat := range patterns {
		if pathMatchesVisiblePattern(p, pat) {
			return true
		}
	}
	return false
}

func filterMapForViewOnly(src map[string]any, prefix string, patterns []string, vault secret.Screen) map[string]any {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]any)
	for k, v := range src {
		next := k
		if prefix != "" {
			next = prefix + "." + k
		}
		if isSensitiveConflictField(next, nil) {
			continue
		}
		switch node := v.(type) {
		case map[string]any:
			if filtered := filterMapForViewOnly(node, next, patterns, vault); len(filtered) > 0 {
				out[k] = filtered
			}
		case []any:
			if !isViewOnlyPathAllowed(next, patterns) {
				continue
			}
			out[k] = filterSliceForViewOnly(node, next, patterns, vault)
		default:
			if !isViewOnlyPathAllowed(next, patterns) {
				continue
			}
			if valueContainsSensitive(node, vault) {
				continue
			}
			out[k] = node
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func filterSliceForViewOnly(src []any, prefix string, patterns []string, vault secret.Screen) []any {
	if len(src) == 0 {
		return []any{}
	}
	out := make([]any, 0, len(src))
	for _, item := range src {
		switch elem := item.(type) {
		case map[string]any:
			if filtered := filterMapForViewOnly(elem, prefix, patterns, vault); len(filtered) > 0 {
				out = append(out, filtered)
			}
		default:
			if valueContainsSensitive(elem, vault) {
				continue
			}
			out = append(out, elem)
		}
	}
	return out
}

func filterSettingsForViewOnly(eff *EffectiveConfig, visiblePages []appchannel.SettingsPage, vault secret.Screen) (cfg, prov map[string]any) {
	patterns := visibleRowPatterns(visiblePages)
	cfg = filterMapForViewOnly(eff.EffectiveMap, "", patterns, vault)
	if cfg == nil {
		cfg = map[string]any{}
	}
	prov = make(map[string]any)
	for ptr, meta := range eff.Provenance {
		dotPath := jsonPointerToSchemaDotPath(ptr)
		if !isViewOnlyPathAllowed(dotPath, patterns) {
			continue
		}
		prov[ptr] = meta
	}
	return cfg, prov
}
