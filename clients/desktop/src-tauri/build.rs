use std::env;
use std::fs;
use std::path::Path;

fn main() {
    println!("cargo:rerun-if-env-changed=AURA_SIDECAR_SHA256");
    let digest_path = Path::new("binaries/aura.sha256");
    println!("cargo:rerun-if-changed={}", digest_path.display());

    if env::var("AURA_SIDECAR_SHA256").is_err() {
        if let Ok(raw) = fs::read_to_string(digest_path) {
            let trimmed = raw.split_whitespace().next().unwrap_or("").trim();
            if trimmed.len() == 64 && trimmed.chars().all(|c| c.is_ascii_hexdigit()) {
                println!(
                    "cargo:rustc-env=AURA_SIDECAR_SHA256={}",
                    trimmed.to_ascii_lowercase()
                );
            }
        }
    }

    if env::var("PROFILE").as_deref() != Ok("release") {
        if let Ok(target) = env::var("TARGET") {
            let bin_name = if target.contains("windows") {
                format!("aura-{target}.exe")
            } else {
                format!("aura-{target}")
            };
            let sidecar_path = Path::new("binaries").join(bin_name);
            if !sidecar_path.exists() {
                let _ = fs::create_dir_all("binaries");
                let _ = fs::write(&sidecar_path, b"aura-sidecar-dev-placeholder\n");
            }
        }
    }

    tauri_build::build();
}
