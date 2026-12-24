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
5. Under **4. Turn On Aura Astral**, click **Enable Aura Astral** and confirm once (`Save & Restart`).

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
