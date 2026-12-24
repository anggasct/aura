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
3. Under **2. Choose Allowed Apps**, pick the running apps you want Aura to help with. Any app you do not select is automatically masked out before screenshots leave your computer.
4. Under **3. Verify Privacy Overlay**, click **Test Overlay** to confirm Aura's highlights and controls stay hidden from screen captures.
5. Check the **Live AI Profile** card to see the live voice and vision capabilities Aura automatically detected from your configured AI provider keys (zero GPU required).
6. Under **4. Turn On Aura Astral**, choose your **Default live session mode** (**Guide (Read-Only)** or **Co-Pilot (Interactive)**), click **Enable Aura Astral**, and confirm once (`Save & Restart`).

> **Note on Remote Server (Companion) profiles:** Live screen control currently runs in **Local Engine** and **Hybrid Standby** desktop profiles. Remote-server screen control arrives in a future update.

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
