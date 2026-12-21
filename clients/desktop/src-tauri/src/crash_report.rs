use std::backtrace::Backtrace;
use std::fs::{self, OpenOptions};
use std::io::{Read, Write};
use std::panic::PanicHookInfo;
use std::path::{Path, PathBuf};

use chrono::Utc;
use serde::{Deserialize, Serialize};

use crate::error::{DesktopError, ErrorCode};

const PENDING_CRASH_FILENAME: &str = "pending-crash.json";
const PENDING_CRASH_TMP_FILENAME: &str = "pending-crash.json.tmp";
const MAX_CRASH_FILE_BYTES: u64 = 32 * 1024;
const MAX_TITLE_CHARS: usize = 240;
const MAX_MESSAGE_CHARS: usize = 1024;
const MAX_STACK_CHARS: usize = 8192;

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct PendingCrashReport {
    pub client_platform: String,
    pub kind: String,
    pub severity: String,
    pub title: String,
    pub message: String,
    pub component: String,
    pub app_version: String,
    pub os_version: String,
    pub stack_trace: String,
    pub occurred_at: String,
}

pub fn pending_crash_path(config_dir: &Path) -> PathBuf {
    config_dir.join(PENDING_CRASH_FILENAME)
}

fn truncate_chars(input: &str, max_chars: usize) -> String {
    input.chars().take(max_chars).collect()
}

fn redact_path_segment(input: &str, prefix: &str, sep: char) -> String {
    let mut out = String::with_capacity(input.len());
    let mut rest = input;
    while let Some(idx) = rest.find(prefix) {
        let after_prefix = idx + prefix.len();
        out.push_str(&rest[..after_prefix]);
        let tail = &rest[after_prefix..];
        let end_rel = tail
            .find(|c: char| c == sep || c.is_whitespace() || c == '\'' || c == '"')
            .unwrap_or(tail.len());
        if end_rel > 0 {
            out.push_str("[user]");
            rest = &tail[end_rel..];
        } else {
            rest = tail;
        }
    }
    out.push_str(rest);
    out
}

fn redact_token_prefix(input: &str, marker: &str, replacement: &str, min_len: usize) -> String {
    let mut out = String::with_capacity(input.len());
    let mut rest = input;
    while let Some(idx) = rest.find(marker) {
        let after_marker = idx + marker.len();
        let tail = &rest[after_marker..];
        let token_len = tail
            .find(|c: char| {
                !(c.is_ascii_alphanumeric() || matches!(c, '_' | '-' | '.' | '/' | '+' | '='))
            })
            .unwrap_or(tail.len());
        if token_len >= min_len {
            out.push_str(&rest[..idx]);
            out.push_str(replacement);
            rest = &tail[token_len..];
        } else {
            out.push_str(&rest[..after_marker]);
            rest = tail;
        }
    }
    out.push_str(rest);
    out
}

pub fn scrub_crash_text(input: &str, max_chars: usize) -> String {
    let cleaned: String = input
        .chars()
        .filter(|c| {
            let code = *c as u32;
            !((code <= 0x1F && *c != '\n' && *c != '\t')
                || code == 0x7F
                || (0x202A..=0x202E).contains(&code)
                || (0x2066..=0x2069).contains(&code))
        })
        .collect();
    let scrubbed = redact_path_segment(&cleaned, "/home/", '/');
    let scrubbed = redact_path_segment(&scrubbed, "/Users/", '/');
    let scrubbed = redact_path_segment(&scrubbed, "C:\\Users\\", '\\');
    let scrubbed = redact_token_prefix(&scrubbed, "Bearer ", "Bearer [REDACTED]", 8);
    let scrubbed = redact_token_prefix(&scrubbed, "Bot ", "Bot [REDACTED]", 8);
    let scrubbed = redact_token_prefix(&scrubbed, "sk-", "[REDACTED_KEY]", 16);
    let scrubbed = redact_token_prefix(&scrubbed, "eyJ", "[REDACTED_JWT]", 20);
    truncate_chars(&scrubbed, max_chars)
}

fn extract_panic_message(info: &PanicHookInfo<'_>) -> String {
    if let Some(s) = info.payload().downcast_ref::<&str>() {
        (*s).to_string()
    } else if let Some(s) = info.payload().downcast_ref::<String>() {
        s.clone()
    } else {
        "rust panic without string payload".to_string()
    }
}

pub fn build_panic_report(
    message: &str,
    location: Option<&str>,
    backtrace: &str,
) -> PendingCrashReport {
    let scrubbed_msg = scrub_crash_text(message, MAX_MESSAGE_CHARS);
    let component = location
        .map(|loc| scrub_crash_text(loc, 128))
        .filter(|loc| !loc.is_empty())
        .unwrap_or_else(|| "desktop_shell".to_string());
    let title = scrub_crash_text(&format!("Rust panic: {scrubbed_msg}"), MAX_TITLE_CHARS);
    PendingCrashReport {
        client_platform: "desktop".to_string(),
        kind: "rust_panic".to_string(),
        severity: "fatal".to_string(),
        title,
        message: scrubbed_msg,
        component,
        app_version: env!("CARGO_PKG_VERSION").to_string(),
        os_version: format!("{}-{}", std::env::consts::OS, std::env::consts::ARCH),
        stack_trace: scrub_crash_text(backtrace, MAX_STACK_CHARS),
        occurred_at: Utc::now().to_rfc3339(),
    }
}

pub fn write_pending_crash(
    config_dir: &Path,
    report: &PendingCrashReport,
) -> Result<(), std::io::Error> {
    fs::create_dir_all(config_dir)?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        let _ = fs::set_permissions(config_dir, fs::Permissions::from_mode(0o700));
    }

    let encoded = serde_json::to_vec(report)
        .map_err(|err| std::io::Error::new(std::io::ErrorKind::InvalidData, err))?;
    let tmp_path = config_dir.join(PENDING_CRASH_TMP_FILENAME);
    let final_path = pending_crash_path(config_dir);

    let mut open_opts = OpenOptions::new();
    open_opts.write(true).create(true).truncate(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt;
        open_opts.mode(0o600);
    }

    let mut file = open_opts.open(&tmp_path)?;
    file.write_all(&encoded)?;
    file.sync_all()?;
    drop(file);

    fs::rename(&tmp_path, &final_path)?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        let _ = fs::set_permissions(&final_path, fs::Permissions::from_mode(0o600));
    }
    Ok(())
}

pub fn peek_pending_crash(config_dir: &Path) -> Result<Option<PendingCrashReport>, DesktopError> {
    let path = pending_crash_path(config_dir);
    let meta = match fs::symlink_metadata(&path) {
        Ok(meta) => meta,
        Err(err) if err.kind() == std::io::ErrorKind::NotFound => return Ok(None),
        Err(_) => {
            return Err(DesktopError::new(
                ErrorCode::Internal,
                "failed to stat pending crash report",
            ));
        }
    };

    if meta.file_type().is_symlink() || !meta.file_type().is_file() {
        let _ = fs::remove_file(&path);
        return Err(DesktopError::new(
            ErrorCode::Internal,
            "pending crash report is not a regular file",
        ));
    }
    if meta.len() > MAX_CRASH_FILE_BYTES {
        let _ = fs::remove_file(&path);
        return Err(DesktopError::new(
            ErrorCode::Internal,
            "pending crash report exceeds size cap",
        ));
    }

    let file = fs::File::open(&path).map_err(|_| {
        DesktopError::new(ErrorCode::Internal, "failed to open pending crash report")
    })?;
    let mut raw = Vec::new();
    file.take(MAX_CRASH_FILE_BYTES + 1)
        .read_to_end(&mut raw)
        .map_err(|_| {
            DesktopError::new(ErrorCode::Internal, "failed to read pending crash report")
        })?;

    if raw.len() as u64 > MAX_CRASH_FILE_BYTES {
        let _ = fs::remove_file(&path);
        return Err(DesktopError::new(
            ErrorCode::Internal,
            "pending crash report exceeds size cap",
        ));
    }

    let report: PendingCrashReport = serde_json::from_slice(&raw).map_err(|_| {
        let _ = fs::remove_file(&path);
        DesktopError::new(ErrorCode::Internal, "failed to decode pending crash report")
    })?;
    Ok(Some(report))
}

pub fn clear_pending_crash(config_dir: &Path) -> Result<(), DesktopError> {
    let path = pending_crash_path(config_dir);
    match fs::remove_file(&path) {
        Ok(()) => Ok(()),
        Err(err) if err.kind() == std::io::ErrorKind::NotFound => Ok(()),
        Err(_) => Err(DesktopError::new(
            ErrorCode::Internal,
            "failed to clear pending crash report",
        )),
    }
}

pub fn take_pending_crash(config_dir: &Path) -> Result<Option<PendingCrashReport>, DesktopError> {
    let report = peek_pending_crash(config_dir)?;
    if report.is_some() {
        clear_pending_crash(config_dir)?;
    }
    Ok(report)
}

pub fn install_panic_hook(config_dir: PathBuf) {
    let previous = std::panic::take_hook();
    std::panic::set_hook(Box::new(move |info| {
        let msg = extract_panic_message(info);
        let loc = info
            .location()
            .map(|l| format!("{}:{}:{}", l.file(), l.line(), l.column()));
        let bt = Backtrace::force_capture().to_string();
        let report = build_panic_report(&msg, loc.as_deref(), &bt);
        let _ = write_pending_crash(&config_dir, &report);
        previous(info);
    }));
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn scrubs_secrets_and_home_paths_from_panic_reports() {
        let raw = "panic at /home/alice/repo/src/lib.rs with Bearer eyJhbGciOiJIUzI1NiJ9.abcdef123456.sig789 and sk-liveSecretToken1234567890";
        let scrubbed = scrub_crash_text(raw, MAX_MESSAGE_CHARS);
        assert!(scrubbed.contains("/home/[user]/repo/src/lib.rs"));
        assert!(!scrubbed.contains("alice"));
        assert!(!scrubbed.contains("sk-liveSecretToken1234567890"));
        assert!(!scrubbed.contains("eyJhbGciOiJIUzI1NiJ9"));
    }

    #[test]
    fn writes_and_consumes_pending_crash_report_once() {
        let dir = tempfile::tempdir().expect("tempdir");
        let report = build_panic_report(
            "boom at /Users/bob/app.rs",
            Some("src/lib.rs:42:5"),
            "frame0",
        );
        write_pending_crash(dir.path(), &report).expect("write crash");

        let taken = take_pending_crash(dir.path())
            .expect("take crash")
            .expect("crash present");
        assert_eq!(taken.client_platform, "desktop");
        assert_eq!(taken.kind, "rust_panic");
        assert_eq!(taken.severity, "fatal");
        assert!(!taken.message.contains("bob"));

        let second = take_pending_crash(dir.path()).expect("second take");
        assert!(second.is_none());
    }

    #[test]
    fn peek_preserves_pending_crash_until_clear_succeeds() {
        let dir = tempfile::tempdir().expect("tempdir");
        let report = build_panic_report(
            "crash at /home/alice/src/main.rs",
            Some("src/main.rs:10:2"),
            "frame0",
        );
        write_pending_crash(dir.path(), &report).expect("write crash");

        let first = peek_pending_crash(dir.path())
            .expect("first peek")
            .expect("crash present on first peek");
        let second = peek_pending_crash(dir.path())
            .expect("second peek")
            .expect("crash preserved until cleared");
        assert_eq!(first, second);

        clear_pending_crash(dir.path()).expect("clear crash");
        let after_clear = peek_pending_crash(dir.path()).expect("peek after clear");
        assert!(after_clear.is_none());

        clear_pending_crash(dir.path()).expect("clear idempotent");
    }
}
