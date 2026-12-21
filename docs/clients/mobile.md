# Mobile App

The Aura Mobile App brings your personal assistant, approvals, voice chat, and full server settings to **Android** and **iOS**. You can also optionally enable phone capabilities—such as camera capture, calendar, or location—so Aura can help with tasks on your phone under your direct control.

## Supported Platforms

- **Android (8.0+):** Available in two editions:
  - **Direct / FOSS Edition:** Includes full feature support, including optional owner-approved SMS capabilities and self-hosted UnifiedPush notifications.
  - **Play Store Edition:** Store-compliant build without restricted SMS permissions.
- **iOS:** Native iOS app with Apple Push Notifications and hardware-backed security.

## Biometric Approvals & Offline Security

- **Fingerprint & Face ID Approvals:** Approving risky tool actions, pairing devices, or changing sensitive settings uses a hardware-backed key protected by your phone's biometric prompt (or device PIN/passcode).
- **Optional App Lock:** Turn on App Lock in Mobile **Settings** to require biometrics whenever you reopen the app.
- **Encrypted Offline Cache:** Recent conversations, pending approvals, and state are stored in an encrypted local database on your phone so you can browse history even when offline.

## Everyday Features

### Chat & Project-Grouped Drawer

- Open the navigation drawer to switch between **Projects** (with your chats neatly grouped per project) and **General** chats.
- Scroll smoothly back through long conversation histories, attach photos or files, run slash commands, switch message delivery modes (**Queue**, **Steer**, **Interrupt**), cancel active replies, and choose whether coding tasks run on your server or a paired computer.
- View formatted code blocks, interactive **Canvas** panels, and isolated external tool views right inline.

### Hands-Free Talk Mode & Persona Avatars

- Tap the voice button to start **Talk Mode** for natural, two-way voice chat with automatic speech detection, optional wake word, live vision capture, and instant interruption when you speak.
- Optional smooth animated persona avatars respond to voice activity while respecting your phone's battery state.

### Hub

Open **Hub** for quick access to Aura's active tools and dashboards:

- **Live Agents:** Monitor or steer running multi-agent tasks.
- **Live Canvas:** Jump to active interactive panels and forms.
- **Operations:** Resolve pending approvals and clarifications, read Inbox notifications (including scheduled task alerts), view scheduled runs, and inspect health and error diagnostics.
- **Active Nodes:** See connected desktop and mobile devices or pause remote execution.
- **Smart Home:** View and control your allowlisted Home Assistant devices.
- **Health & Evolution:** Check runtime health, usage, and optional self-improvement proposals.

## Manage Your Server Right from Your Phone

You can administer almost every Aura setting directly inside the Mobile App—no computer or config files needed:

- **Quick QR Onboarding:** Scan the QR code from your terminal Setup Card or Web App to claim a new server or pair your phone.
- **Projects:** Create projects, manage folders, and update project instructions.
- **Models & Budget:** Connect AI providers, discover models automatically, assign Primary/Fallback/Fast roles, and set spending caps.
- **Secrets Vault:** Add or update encrypted API keys and run guided migration from older file-based secrets.
- **Channels, Self-Improvement, Privacy & Owner Rules:** Configure messaging channels, toggle self-improvement, set local-only or cloud-scrubbing privacy rules, adjust Action Reviewer settings, manage owner rules and emergency halt, and monitor multi-device sync—all protected by biometric confirmation for sensitive changes.

## Optional Phone Capabilities (Device Node)

Your phone can optionally act as a paired **Device Node** for your Aura server. **Every capability is turned off by default**—you enable only what you want, and every use is logged (`aura nodes audit`):

- **Camera & Screen Capture:** Take a photo or share a screen snapshot when requested.
- **Location:** Check your current location or geofences.
- **Personal Productivity:** Read or update your calendar, look up contacts, read/copy clipboard text, or view incoming notifications.
- **SMS (Direct / FOSS Android build only):** Search messages or send an owner-approved SMS.

## Push Notifications

Receive instant alerts on your phone when Aura needs an approval, finishes a scheduled task, or sends an owner notice. Configure push transport under **Settings → Channels → App**:

- **iOS:** Apple Push Notification service (APNs)
- **Android:** Firebase Cloud Messaging (FCM) or self-hosted **UnifiedPush**
