# Connecting Google Workspace Apps

Aura ships with six built-in Google Workspace apps — **Gmail**, **Google Calendar**, **Google Drive**, **Google Sheets**, **Google Contacts**, and **Google Tasks** — inside the single `aura` binary. Because Aura is self-hosted, you create one personal Google Cloud OAuth client and share it across all six apps.

Your Google OAuth Client ID, Client Secret, and all OAuth refresh/access tokens are stored encrypted in Aura's **Secret Vault** (never in plaintext files).

## 4-Step Setup (Once for All 6 Google Apps)

### Step 1: Create a Google Cloud Project

1. Open [Google Cloud Console](https://console.cloud.google.com/) and sign in with your Google account.
2. Create a personal project (for example, **My Aura**) and select it.
3. Open **APIs & Services**.

### Step 2: Enable Only the APIs You Plan to Use

In **APIs & Services → Library**, enable the APIs for the Google apps you want Aura to connect to:

- **Gmail API** (for Gmail)
- **Google Calendar API** (for Google Calendar)
- **Google Drive API** (for Google Drive)
- **Google Sheets API** (for Google Sheets)
- **Google People API** (for Google Contacts)
- **Google Tasks API** (for Google Tasks)

### Step 3: Create an OAuth 2.0 Client ID

1. Open **APIs & Services → Credentials → Create Credentials → OAuth client ID**.
2. Choose **Desktop app** (recommended for local or LAN Aura installs — Aura uses PKCE and lets you copy-and-paste the redirected address from your browser bar).
   - If your Aura server has a public HTTPS `public_base_url`, you may alternatively create a **Web application** client and register `http://127.0.0.1/callback` (and your server's `https://<your-host>/v1/app/apps/<app-id>/oauth/callback` URL).
3. Copy the **Client ID** (ends in `.apps.googleusercontent.com`) and **Client Secret**.
4. In Aura's **Plugins** screen, click **Set Up Google OAuth (1x)** and save both values. Aura encrypts them in your Secret Vault as `aura_google_client_id` and `aura_google_client_secret` (legacy `AURA_GMAIL_CLIENT_ID` / `AURA_GMAIL_CLIENT_SECRET` environment variables continue to work as a fallback).

### Step 4: Publish the OAuth Consent Screen to "In production"

1. Open **Google Auth Platform / OAuth consent screen → Audience**.
2. Click **Publish app** so the publishing status changes from **Testing** to **In production**.

::: warning Why "In production" matters
Google Cloud projects left in **Testing** mode automatically expire OAuth refresh tokens every **7 days**, forcing you to sign in again each week. Publishing your personal project to **In production** removes the 7-day expiry.

When signing in to your own unverified personal project, Google displays a one-time *"Google hasn't verified this app"* screen. Choose **Advanced → Go to &lt;your project&gt; (unsafe)** to proceed — you are authorizing your own private Google Cloud project running on your own Aura station.
:::

## Signing In & Copy-and-Paste Callback

1. Click **Add** or **Connect** on Gmail, Google Calendar, Google Drive, Google Sheets, Google Contacts, or Google Tasks.
2. Complete sign-in in your browser.
3. When using Desktop loopback mode (`http://127.0.0.1/callback`), your browser redirects to a local address that cannot load — **this is normal**. Copy the full URL from your browser's address bar and paste it into Aura to finish connecting.
   - Sign-in links expire after **10 minutes** and are single-use.
   - Re-authenticating with a **different** Google account than the one already bound to that app is blocked until you explicitly confirm switching accounts.

## Partial Permissions ("Rights not all given")

Google's consent screen lets you tick individual permissions (for example, granting read-only access to Gmail without granting send/compose permission). Aura honors partial grants:

- Actions covered by your granted permissions work normally.
- Actions requiring unchecked permissions stay hidden and refused until you reconnect and grant them.
- Aura shows a **"Rights not all given"** status badge on the app so you can see which permissions are missing.

## Platform Requirement

Built-in apps execute inside Aura's Linux sandbox (`Landlock` + `seccomp`). On non-Linux hosts (macOS or Windows), built-in connectors appear as **Needs Linux**; run Aura on Linux (or inside a Linux VM/WSL2 with Landlock enabled) to connect them.
