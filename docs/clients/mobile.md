# Mobile App

Aura Mobile (`clients/mobile/`) is a native **Android** and **iOS** client built with **Kotlin Multiplatform (KMP)** and **Compose Multiplatform (CMP)**. It connects to your Aura server's first-party app API (`channels.app`) over HTTPS and WebSockets, and can also register as a paired **Device Node** exposing opted-in phone capabilities.

## Platforms & Distribution Flavors

- **Android:** `minSdk 26` (Android 8.0+), `targetSdk 35`, built with Jetpack Compose Material 3, Ktor OkHttp, CameraX, AndroidX Biometric, and SQLCipher.
  - `directFoss` (default): Direct / FOSS build with `SUPPORTS_RESTRICTED_TELEPHONY = true` (enables SMS device node support when explicitly granted).
  - `playStore`: Store-compliant build with `SUPPORTS_RESTRICTED_TELEPHONY = false`.
- **iOS:** Static framework (`AuraMobileApp`) targeting `iosArm64`, `iosSimulatorArm64`, and `iosX64` with Ktor Darwin networking and native platform bridges.

## Hardware-Backed Biometric Approvals & Security

Sensitive operations (tool approvals, pairing, and Tier 2 configuration patches) require cryptographic unlock proofs tied to device hardware:

- **Android KeyStore / StrongBox:** Generates a hardware-backed `ecdsa_p256` keypair (`dev.aura.mobile.approval_unlock_ecdsa_p256`) using StrongBox when available (`API 28+`). Signing an approval challenge prompts `BiometricPrompt` with a `CryptoObject` (`SHA256withECDSA`), falling back to device credential authentication when configured.
- **Server Protocol Verification:** Aura verifies both `ed25519` and `ecdsa_p256` (`asn1_der` / `p1363`) device unlock signatures bound to the exact challenge nonce, device ID, approval token, action, arguments digest, and preview digest.
- **Encrypted Local Cache (Offline-First):** Android stores cached sessions, turn events, pending approvals, clarifications, command catalog snapshots, and node state inside an encrypted **SQLCipher** database (`aura_mobile_encrypted.db`) keyed by a passphrase managed in `AndroidSecureCredentialStore`.
- **App Lock:** Optional biometric/device-credential app lock protects the app on resume.

## Key Mobile Screens & Capabilities

### Chat, Infinite Scroll & Turn Controls

- **Paginated Session History:** Loads recent session events and supports smooth infinite scroll backwards through long conversations while keeping offline SQLCipher cache synchronized.
- **Turn Controls & Slash Commands:** Switch delivery mode (`queue`, `steer`, `interrupt`), cancel running turns, execute server slash commands via `SlashCommandEngine`, upload attachments, and select target execution nodes (`NodeTargetState`).
- **Rich Markdown & Interactive Canvas:** Renders Markdown with code blocks, inline **A2UI** panels, and sandboxed **MCP App WebViews** (`MCPAppWebView`).

### Talk Mode, Voice & Animated Avatar Presence

- **Hands-Free Talk Mode (`VoiceOverlayScreen`):** Real-time voice conversation with PCM16 Voice Activity Detection (`Pcm16VadProcessor`), wake-word matching, on-device speech recognition/synthesis adapters, vision capture, and interruption gating.
- **Persona Avatars:** Platform shader-rendered persona avatar presence (`PlatformAvatarShader`) governed by power/battery monitors and synced to audio envelopes.

### Devices & Nodes (`DevicesAndNodesScreen` & `DeviceCapabilitiesScreen`)

Paired mobile devices can act as owner-controlled **Device Nodes**. Every capability is off by default and governed by explicit per-capability grants and audit logs (`aura nodes audit`):

- **Camera & Screen Capture:** Photo/clip capture via CameraX (`CameraXNodeExecutor`) and opt-in screen capture (`MediaProjectionNodeExecutor`).
- **Location & Geofences:** Current location sensing (`LocationNodeExecutor`).
- **Personal Productivity:** Calendar queries/mutations (`CalendarNodeExecutor`), contacts lookup (`ContactsAndDeviceCommandsExecutor`), clipboard access (`ClipboardNodeExecutor`), and notification listener (`AuraNotificationListenerService`).
- **SMS (`directFoss` flavor only):** SMS queries and owner-approved sends (`SmsNodeExecutor`).

### Control Plane, Operations & Mesh Sync

Aura Mobile includes dedicated mobile-native management screens so you can administer your server from your phone:

- **Setup Wizard & Onboarding (`SetupWizardScreen`, `OnboardingScreen`):** QR scanner pairing (`AndroidQrScanner`) and first-run server claim.
- **Zero-YAML Configuration (`ConfigControlScreen`):** Edit models, personas, channels, and advanced config patches with biometric approval.
- **Operations & Governance (`OperationsHubScreen`, `LiveAgentsScreen`, `ReviewerSafetyScreen`, `FiduciaryCenterScreen`, `SmartHomeScreen`, `PrivacyEdgeScreen`, `HealthEvolutionScreen`):** Manage approvals, native `app:owner` broadcast alerts, live cron run history, active Command Center agents, [Action Reviewer](/security/constitution-and-governance#independent-action-reviewer-reviewer) rules, [Owner Constitution & Fiduciary controls](/security/constitution-and-governance), [Smart Home & Privacy/Edge](/security/privacy-and-ambient) settings, and runtime health/evolution.
- **Mesh & Sync (`MeshSyncScreen`):** Monitor E2EE mesh status, peers, fencing epoch, and trigger syncs.

## Push Notifications

Aura's `channels.app.push` configuration supports three push notification transports for waking mobile devices on approvals and owner notices:

- **APNs** (iOS) via `channels.app.push.apns` (`key_id`, `team_id`, `bundle_id`, `private_key_ref`, `sandbox`)
- **FCM** (Android) via `channels.app.push.fcm` (`project_id`, `service_account_ref`)
- **UnifiedPush** (FOSS / self-hosted Android push) via `channels.app.push.unifiedpush.enabled`

## Building Android Locally

```bash
cd clients/mobile

# Run shared KMP & Android unit tests
./gradlew :composeApp:testDirectFossDebugUnitTest

# Build directFoss debug APK
./gradlew :composeApp:assembleDirectFossDebug

# Build playStore debug APK
./gradlew :composeApp:assemblePlayStoreDebug
```
