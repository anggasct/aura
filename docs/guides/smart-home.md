# Smart Home

Connect your self-hosted **Home Assistant** server and home sensors to Aura so you can view rooms at a glance, switch everyday lights and thermostats, choose exactly what Aura may touch, and run local rules that keep working even when your internet or AI providers are offline.

## Connecting Home Assistant (No Restart Required)

You can connect, rotate your Home Assistant key, or disconnect at any time without restarting Aura:

1. Open **Smart home** (from **All features → Smart home** or **Settings → Safety → What Aura can do → Smart home**) and select **Connect**.
2. Tap **Find Home Assistant** to run a one-shot local network discovery (requires `smarthome.allow_private_endpoint: true`, rate-limited to once every 10 seconds, sends no keys), or type your Home Assistant address directly.
3. Paste a **Long-Lived Access Token** from your Home Assistant profile.
4. Confirm with your Passkey or biometric prompt. Aura verifies `/api/config` before saving, stores the key encrypted in Aura's Vault (`vault://smarthome_token`), and starts syncing immediately.

### Shared Wi-Fi, HTTPS & Self-Signed CA Certificates

- On shared Wi-Fi networks, prefer an `https://` address for Home Assistant. If you enter or choose a cleartext `http://` address, Aura displays a warning because anyone on the same network could intercept your Home Assistant key.
- If your Home Assistant uses a private or self-signed TLS certificate, paste your **CA certificate PEM** during setup. Aura validates the PEM and pins it with `0600` permissions — disabling TLS verification is never allowed.

### Disconnecting & 30-Day Retention

Disconnecting Home Assistant (`DELETE /v1/app/home-connection` or `aura home disconnect`) requires biometric/Passkey confirmation. Aura immediately stops the WebSocket stream and pending timers, deletes `vault://smarthome_token` from both disk and memory redaction, and clears cached live states. Your room permission choices, custom names, and rules are kept for **30 days** in case you reconnect, after which a daily cleanup removes them permanently.

## Choosing What Aura May Use

Every newly discovered Home Assistant device and home ambient node starts as **Not at all** — Aura never reads or controls new things automatically.

| Choice | What Aura May Do |
| --- | --- |
| **Not at all** | Completely hidden from AI chat, prompts, tools, rules, and room tiles. Cameras stay permanently locked here. |
| **May look** | Read state and trigger alerts or rules only; switching is blocked. Highest level for sensors. |
| **May switch** | Switch everyday reversible controls (lights, fans, blinds, switches, thermostats within comfort limits) via UI, chat, or local rules. |
| **Asks me** | Every unlock, open, disarm, or high-risk action requires your fresh approval (2-minute timer, biometric/Passkey proof, never auto-approved). |

### Immutable Safety Floors & Bulk Room Allow

- Locks, alarm panels, sirens, garage/gate/entry doors (and covers with an unknown type), water/gas valves, water heaters, lawn mowers, firmware updates, buttons, remotes, numbers, and unrecognized domains can **never** be lowered to **May switch** or triggered automatically by rules.
- Scenes and scripts default to **Asks me** because Aura cannot inspect hidden Home Assistant script actions. Lowering a scene or script to **May switch** requires explicit owner review confirmation plus biometric proof.
- Allowing an entire room to **May switch** automatically sets aside cameras, read-only sensors, high-hazard devices, scenes/scripts, and any smart switch or outlet whose name contains a high-risk appliance keyword (`oven`, `stove`, `heater`, `boiler`, `charger`, `ev`, `pump`, `breaker`, `iron`, `gate`, `garage`, `door`, `lock`, `alarm`) for individual review.
- **Direct UI taps vs. remote/AI calls:** On your authenticated owner app, closing or locking (`lock.lock`, `cover.close_cover`, `alarm_arm_*`, `valve.close_valve`) works with a single tap, while unlocking, opening a security door/garage, disarming an alarm, or opening a valve always requires fresh biometric/Passkey proof bound to the device's current live state.

## Honest State Confirmation & Offline Behavior

- **No fake optimistic states:** When you tap a control, Aura sends the command (`202 Accepted`) and displays **Switching** until Home Assistant confirms the new state over WebSocket (or attributes settle within tolerance). If no confirmation arrives within 5 seconds, Aura runs one read-only state check before reporting **No answer**. For locks, doors, alarms, and valves, Aura offers a read-only **Check again** action instead of a blind retry.
- **Honest offline display:** If Home Assistant becomes unreachable, Aura preserves the last known state and timestamp alongside an offline availability indicator rather than overwriting states with `"offline"`.
- **Missing things:** Devices that disappear from Home Assistant move to **Gone** for 30 days (with an immediate **Forget it** option) while preserving their last reported state.

## Comfort Limits & Prompt-Injection Protection

- **Thermostat comfort bounds:** Temperatures and auxiliary/emergency heat outside `smarthome.comfort_temp_min_c`..`smarthome.comfort_temp_max_c` (default `16.0 °C`–`28.0 °C`) are never dispatched automatically by UI controls, rules, or regular agent actuation, and return the exact limits in your preferred unit (`°C` or `°F`).
- **Untrusted input isolation:** Whenever a conversation includes untrusted external content (such as an email, web page, visitor message, or sensor payload), Aura refuses to actuate **any** smart home device — even **May switch** lights — without a fresh owner approval card (2-minute expiry, never standing grants or automatic reviewer approval).

## Local Rules (No AI or Internet Needed)

Unified rules span Home Assistant devices and home ambient nodes and run locally on your server:

- **Triggers:** State changes, ambient sensor events, durable **duration holds** (surviving Aura restarts and cancelled immediately if the state reverts or Home Assistant disconnects), pure-Go offline **sunrise/sunset** calculations (using Home Assistant's cached latitude, longitude, and timezone), and local **schedules**. Missed clock or solar ticks while offline are never replayed late.
- **Conditions:** Local time windows, owner presence (`home` / `away`), and cross-entity state checks (which fail closed if the checked entity is hidden, missing, or unavailable).
- **Actions (1 to 5 steps):** Switch reversible devices (`direct_actuate` — strictly forbidden for locks, alarms, security doors, and valves), send notifications (with urgent quiet-hours bypass for safety sensors and alarms), or ask Aura (`escalate_turn`, with automatic direct safety fallback if proactive AI budget is exhausted).
- **AI rule drafting & testing:** Describe a rule in plain language to generate a validated draft for review (never saved automatically; manual form works whenever AI is offline), or use **Try it now** to test a rule's actions under all safety checks.
- **Wall-switch override detection:** Aura correlates Home Assistant event context IDs so using a physical wall switch or the Home Assistant app automatically pauses conflicting rules for the rule's override cooldown (default 30 minutes), with a one-tap **Let Aura again** reset.
- **Loop circuit breaker:** Rules that trigger recursively past 3 hops or more than 5 times in 60 seconds are paused automatically (`loop_detected`), persisted across restarts, and notify you once until you inspect and resume them.
