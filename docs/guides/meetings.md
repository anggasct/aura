# Meetings (Consent-First Notes & Follow-Ups)

Aura helps you take grounded meeting notes, track decisions and action items, ask quiet on-screen questions during a call, and prepare reviewable follow-up drafts—while keeping consent, privacy, and zero-disk audio hygiene front and center.

## Switching Meetings On Without Restart

Meetings is switched **off** by default. You can enable it at any time without restarting Aura:

- **Guided 1-Step Enable:** Turning Meetings on prompts for a single Passkey or biometric confirmation and lets you pick either **Keep it on this computer (Private)** or a **connected speech service**. Changes take effect immediately with zero restart.
- **When Switched Off:** Existing past meetings remain readable, searchable, and erasable; only starting or resuming new listening sessions is blocked.

## Asking First & Truthful Disclosure

Aura never auto-starts listening and never records covertly. Before every meeting, Aura generates an exact disclosure script based on the providers that will actually handle speech and notes:

- **Private (Local-Only):** Requires both a local speech provider and a local AI model before starting. If either is missing, Aura refuses to start rather than silently falling back to a cloud service.
  - **English (`en`):** *"I'm using Aura on my own computer to take written notes. Audio is processed locally in memory only and deleted immediately; nothing is sent to external cloud services. Is everyone okay with that?"*
  - **Indonesian (`id`):** *"Saya memakai Aura di komputer saya sendiri untuk membuat catatan tertulis. Audio diproses secara lokal hanya di memori dan langsung dihapus; tidak ada yang dikirim ke layanan cloud luar. Apakah semua setuju?"*
- **Connected Cloud Service (Non-Private):** Names every external speech or note-writing provider and its retention policy—never falsely claiming that nothing leaves your computer.
- **Fresh Consent Every Time:** `"Everybody said yes"` starts unchecked for every meeting. Aura verifies the disclosure hash when starting so routing changes cannot invalidate what you read aloud.
- **Regional Consent Notice:** Aura defaults to `all_party` consent (requiring confirmation from everyone in the meeting). Operators in strictly one-party jurisdictions may set `meetings.default_jurisdiction_mode: one_party` in configuration; verify local recording laws before changing this setting.
- **Desktop System-Audio Notice:** When capturing system audio alongside your microphone on Desktop, call apps do not display an in-call recording banner—confirm everyone agreed and use **"Copy notice for call chat"** to share the disclosure text.

## While It Runs

- **Zero-Disk Audio & 60-Second Memory Hygiene:** Raw meeting audio is **never** written to disk on the client or server. Audio chunks are bounded to at most 10 seconds (`<= 640 KiB`), zeroed in memory immediately after transcription, and swept by a background watchdog within 60 seconds.
- **1-Tap Late-Joiner Pause & Reconfirm:** Tap **"Someone joined"** to pause capture immediately (`< 500ms`), clear in-flight audio buffers, and display the disclosure script again. Resuming requires a fresh `"Everybody said yes"` confirmation and records the pause gap in the meeting timeline.
- **Instant `"Someone says no"` (Online & Offline):** Stops hardware capture immediately before asking whether to **"Forget everything"** or **"Keep the notes up to now"**. If your listening device is offline, it wipes its volatile RAM ring buffer immediately and sends only a stop/purge intent on reconnect—never buffered audio.
- **Quiet On-Screen Q&A:** Ask text-only questions about the transcript during the meeting. Answers appear solely on your screen with `[MM:SS]` citations and can never call tools or trigger actions.
- **Owner-Protected Live Notes:** Add, edit, or delete structured decisions, action items, open questions, and notes live. Rolling updates and final synthesis deterministically preserve your edits and never resurrect items you deleted.
- **Duration & Cost Guardrails:** Meetings default to 2 hours and USD 0.50 cost cap. You receive a warning 5 minutes before the deadline (and at 80% budget) with the option to extend in 30-minute steps up to a hard **4-hour ceiling**.

## After the Meeting

- **Durable Asynchronous Synthesis:** Ending a meeting returns immediately (`202 Accepted`) while a durable background job writes structured notes and dormant follow-up drafts, surviving page reloads or server restarts.
- **Grounded Citations & Non-Biometric Speakers:** Every AI-extracted decision, action item, and open question must cite an existing transcript segment sequence (`segment_seq`); ungrounded items are dropped automatically. Dual-channel Desktop capture separates your microphone (`Owner`) from call audio (`Remote 1..N`), while single-microphone capture clusters voices ephemerally as `Speaker 1..N` with zero voiceprints or cross-meeting voice recognition.
- **Total Taint Isolation & Zero Auto-Write to Memory:** Everything spoken in a meeting (including segments attributed to you) and all calendar metadata are treated strictly as untrusted external content. Spoken instructions can never execute Aura tools or enter clean Memory automatically.
- **Reviewable Follow-Up Drafts:** Owner-only drafts (`task`, `calendar_hold`, `goal_item`) apply only when you confirm. External drafts (`email`, `message`, `calendar_invite`) require a fresh biometric/Passkey approval card bound to the exact SHA-256 digest of the recipients, subject, and body; editing a draft invalidates any prior approval card.
- **Retention, 72-Hour Notice & Complete Erasure:** Standard meetings expire after 90 days; Private meetings expire after 7 days (extendable up to 365 days). Aura sends one Inbox update 72 hours before expiry. Deleting a meeting previews exact counts of segments, notes, drafts, and linked memory items, cascades deletion, anonymizes device usage logs, and displays an honest cloud data-policy disclaimer whenever external providers were used.
