# Aura Astral — Live Screen Guidance & Co-Pilot

Aura Astral lets your local Aura Desktop assistant see selected apps on your computer, highlight buttons in **Guide** mode, and assist with actions in **Co-Pilot** mode—with built-in privacy masking, instant physical override, and zero extra daemons or GPU requirements.

## Guide vs Co-Pilot

| Mode | What Aura Can Do | Required Permissions |
| --- | --- | --- |
| **Guide** *(read-only)* | Sees selected apps and draws click-through highlights and labels on your screen to show you where to click. Never moves your mouse or types. | **See your screen**, **Read app buttons** |
| **Co-Pilot** | Sees selected apps, shows a transparent virtual cursor and compact status pill, and performs approved actions inside your allowlisted apps. | **See your screen**, **Read app buttons**, **Control mouse & keyboard** |

## Quick Setup in Aura Desktop

1. Open **Settings → This Device → Aura Astral** in Aura Desktop.
2. Under **1. Computer Permissions**, click **Open System Settings** next to any item marked *Action needed*. Aura automatically detects when each permission is granted.
3. Under **2. Choose Allowed Apps & Privacy Shield**, pick the running apps you want Aura to help with. Any app you do not select is automatically masked out before screenshots leave your computer.
4. Under **3. Verify Privacy Overlay**, click **Test Overlay** to confirm Aura's highlights and controls stay hidden from screen captures.
5. Check the **Live AI Profile** card to see the live voice and vision capabilities Aura automatically detected from your configured AI provider keys (zero GPU required).
6. Under **4. Turn On Aura Astral**, choose your **Default live session mode** (**Guide (Read-Only)** or **Co-Pilot (Interactive)**), click **Enable Aura Astral**, and confirm once (`Save & Restart`).

> **Remote & Multi-Device Computers:** Aura Astral works both locally and across paired Mac, Windows, and Linux computers running Aura Desktop—each computer remains strictly fail-closed opt-in until you enable Aura Astral on that device.

## Privacy & Safety Guarantees

- **Pre-Encode HiDPI Privacy Masking:** Password fields and non-allowlisted windows are painted solid black directly inside the raw screen buffer at exact Retina/HiDPI scale *before* any image is encoded.
- **Instant Physical Override (`<5ms`):** Moving your physical mouse past the override threshold, pressing any key, or hitting the panic hotkey (`Ctrl+Alt+Esc`) immediately halts Aura's synthetic input locally and aborts the active session.
- **Click-Through Isolation & Anti-Clickjacking:** Aura's overlay highlights run in a permanently click-through, zero-command window. The compact top-center status pill enforces a `500ms` dwell delay before controls activate, and clicking **Review & Approve** brings focus to the main Aura window for native security confirmation.
- **Zero-Exposure Credential Injection:** When filling a verified password field from your Secrets Vault, secrets are encrypted end-to-end to your local device key, injected synthetically, and zeroized immediately from memory.

## Platform Notes

| Platform | Screen Capture & Overlay Exclusion | Physical Override |
| --- | --- | --- |
| **macOS** | Native ScreenCaptureKit / CoreGraphics with overlay window exclusion and Accessibility (`AXUIElement`) inspection | Hardware-isolated `CGEventTap` + panic hotkey |
| **Windows** | Native GDI/Graphics capture with `WDA_EXCLUDEFROMCAPTURE` protection and UI Automation | Dedicated low-level mouse/keyboard hook + panic hotkey |
| **Linux (X11)** | X11 capture + `XTest` synthetic input | Raw pointer monitor + panic hotkey |
| **Linux (Wayland)** | Window-scoped capture posture (or temporary overlay hide during keyframes when monitor-level exclusion is unavailable) | Global panic hotkey (`Ctrl+Alt+Esc`) disclosed in the on-screen status pill |

## Adaptive Live Loop & Zero-GPU AI Profiles

Aura Astral automatically adapts to the AI provider keys you already configured in **Settings → Models & Budget**—with zero manual WebSocket URLs and zero local GPU requirement:

- **Gemini Live:** Live two-way voice + native live vision + accessibility diffs using your Gemini API key.
- **OpenAI Realtime:** Live two-way voice + accessibility diffs + on-demand vision using your OpenAI API key.
- **Adaptive Co-Pilot (Anthropic, OpenRouter, or any Vision LLM):** Accessibility diffs + adaptive keyframes paired with text or voice assistance.

To keep latency low and token spend minimal, Astral follows a three-tier ladder:

1. **CLI, Connectors & Browser Automation First:** Programmatic tasks run directly without capturing pixels.
2. **Accessibility Tree Diffs (`<= 16 KiB`):** Compact UI structure diffs explain most desktop changes at **0 FPS** outbound video.
3. **4-State Adaptive Vision:** Emits **0 FPS** when idle or when the accessibility tree is sufficient, **1–2 FPS** during spoken visual questions or custom canvases, and short **3–5 FPS** motion bursts (auto-decaying after 3 seconds) during scrolling or dragging.

### Switching Modes Live & Instant Voice Barge-In

- **Guide → Co-Pilot:** Escalating a live session from read-only **Guide** to interactive **Co-Pilot** requires a fresh owner confirmation and verified input monitoring + unlocked screen.
- **Co-Pilot → Guide:** De-escalating back to read-only **Guide** takes effect immediately with zero prompt and blocks further synthetic input.
- **Instant Voice Barge-In (`<= 50ms`):** Interrupting Aura mid-sentence immediately cancels active multi-step desktop actions locally before waiting on any network round trip.

## Privacy Shield & Hybrid UI Grounding

### Always-On Pre-Encode Privacy Shield

Before any frame is encoded on your computer (on both live and virtual desktops), Aura's built-in Privacy Shield paints solid black boxes over:

- **Password Managers:** 1Password, Bitwarden, KeePassXC, Apple Passwords / Keychain Access, Windows Credential Manager, gnome-keyring, and similar vaults.
- **Private & Incognito Browser Windows:** Windows titled Incognito, InPrivate, Private Browsing, or Private Window.
- **Your Custom Private Apps:** Any additional apps you mark as always masked in **Settings → This Device → Aura Astral**.
- **Password Input Fields & Non-Allowlisted Windows:** Any password box or app outside your allowlist.

Weakening the built-in shield or changing your private-app list always requires a fresh signed security confirmation.

### Choosing a Visual Grounding Preset (Zero GPU Required by Default)

For custom canvases without accessibility trees (such as Figma, CAD, PDF viewers, or remote desktops), choose one of three presets under **Settings → This Device → Aura Astral**:

| Preset | Best For | Privacy & Fallback Behavior |
| --- | --- | --- |
| **Cloud Live** *(default)* | Any laptop or desktop (zero GPU required) | Uses your configured cloud AI vision provider over already-masked screenshots. |
| **Hybrid Turbo** | Apple Silicon, GPU PCs, or homelab servers running Ollama / MLX / vLLM | Grounds clicks locally (`Qwen3-VL` / `UI-TARS`) with sub-second speed and falls back automatically to **Cloud Live** if busy or unsure. |
| **100% Local** | Strict zero-cloud-egress environments | Locks your turn AI model, Talk transport, and visual grounder to local or homelab endpoints only—never falling back to cloud. |

Use **Test & Discover Models** in Settings to auto-detect vision models from your local server and select an optional API key directly from your encrypted Secrets Vault (no manual YAML editing). If your local server is offline, Aura offers a 1-click **Switch to Cloud Live** button.

## Skill Compilation (Zero-Waste Repeatability)

After completing a desktop task, you can compile the recorded workflow into a reusable Aura Skill so future runs replay deterministically over the accessibility tree without re-paying visual reasoning cost:

- **Zero Plaintext Persistence:** Aura stores only sanitized UI element locators (`app_id`, `role`, `name`, `action_kind`, `key_combo`, `scroll`, and `vault://` reference names)—never raw typed text or secret values.
- **Quarantined Before Activation:** Compiled skills (`SKILL.md` + `references/workflow.json`) are staged in quarantine with `desktop_session` provenance and screened for secrets before you review and approve them (`aura skills review` / `aura skills accept`).
- **Commit Safety Preserved:** Replaying a compiled skill groups contiguous non-commit steps into fast `desktop.act-batch` calls while always requiring fresh owner approval for `desktop.commit` and `desktop.type-secret` steps.
- **Compile from CLI or App:** Run `aura desktop skill compile --session-id <id> --skill-name <slug>` or tap **Save as Reusable Skill** on a completed session in Aura Mobile.

## Multi-Device Remote Nodes, Split-Compute & Global Panic Stop

- **Fail-Closed Per-Computer Opt-In:** Every paired computer starts with Aura Astral disabled. Before opening an approval prompt, Aura verifies target eligibility, asks you to pick by friendly computer name if multiple opted-in computers are online, pins the device's manifest digest into the approval, and enforces an exclusive per-node lease lock so two sessions never fight over the same desktop.
- **Split-Compute Homelab GPU Grounding (`vision.grounder`):** Thin laptops can offload local visual grounding over encrypted Aura node transport (`node.grounder.rpc`) to a paired homelab GPU node that enables the `vision.grounder` capability—zero exposed Ollama/vLLM ports and zero cloud egress.
- **Per-Device & Global Panic Cascade:** Halting a single device (`aura nodes panic`) aborts only that computer's active desktop sessions. Triggering **Panic Stop All Desktops** (in Aura Mobile, `POST /v1/app/desktop/panic`, `aura desktop panic-all`, or a Constitution Emergency Halt) transactionally marks all active desktop sessions aborted, tears down virtual desktop cgroups, and broadcasts signed abort frames to every connected computer.

## Mobile Remote Astral

Open **Hub → Aura Astral** in Aura Mobile (Android/iOS) to supervise and control your opted-in computers from anywhere:

- View plain-language computer statuses (`Ready`, `Astral Active`, `Paused`, `Screen Locked`, `Astral Off`, `Offline`)—with guided setup when no computer is paired yet.
- Switch sessions between **Guide** and **Co-Pilot**, tap **Take Over** / **Resume Aura**, or hit **Panic Stop All Desktops**.
- Inspect the live masked preview with exact click target crosshairs and approve sensitive `desktop.commit` actions with hardware-backed **Fingerprint / Face ID (`BiometricPrompt`)** verification.
- Turn completed sessions into reusable skills and tap **Review & Activate Skill** straight from the confirmation banner.
