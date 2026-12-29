#!/usr/bin/env bash
set -euo pipefail

# First-time and idempotent Linux systemd --user installer for Aura.
# Supports local binary installs (--binary) and verified GitHub Release
# installs (--version <tag|latest>) with fail-closed SHA-256 verification.

SCRIPT_NAME="$(basename "$0")"

AURA_REPO="${AURA_REPO:-anggasct/aura}"
AURA_BIN_DIR="${AURA_BIN_DIR:-$HOME/.local/bin}"
AURA_CONFIG="${AURA_CONFIG:-}"
AURA_STATE_DIR="${AURA_STATE_DIR:-$HOME/.local/state/aura-run}"
AURA_SYSTEMD_USER_DIR="${AURA_SYSTEMD_USER_DIR:-$HOME/.config/systemd/user}"
AURA_SERVICE_NAME="${AURA_SERVICE_NAME:-aura.service}"
AURA_READY_TIMEOUT="${AURA_READY_TIMEOUT:-20}"
AURA_POLL_INTERVAL="${AURA_POLL_INTERVAL:-1}"
AURA_RELEASE_BASE_URL="${AURA_RELEASE_BASE_URL:-}"
AURA_API_BASE_URL="${AURA_API_BASE_URL:-https://api.github.com}"
AURA_FALLBACK_TAG="${AURA_FALLBACK_TAG:-server-latest}"
AURA_KEEP_BACKUPS="${AURA_KEEP_BACKUPS:-3}"
AURA_MINIMAL="${AURA_MINIMAL:-0}"

BINARY_PATH=""
VERSION=""
ROLLBACK=0
DRY_RUN=0
NO_START=0
MINIMAL="${AURA_MINIMAL}"
WORK_DIR=""
INSTALL_TMP=""
UNIT_TMP=""

usage() {
	cat <<EOF
Usage: ${SCRIPT_NAME} [--version <tag|latest> | --binary <path> | --rollback] [options]

Install, update, or roll back Aura as a hardened Linux systemd --user service.
If no source flag is provided, defaults to --version latest (falling back to
the rolling '${AURA_FALLBACK_TAG}' pre-release when no stable v* release exists yet).

Source (mutually exclusive):
  --version <tag|latest>
                        Download official release asset + checksum manifest from
                        GitHub Releases and verify SHA-256 (fails closed on mismatch).
  --binary <path>       Install from a local prebuilt Aura Linux binary.
  --rollback            Restore the latest backup binary, restart, and verify readiness.

Options:
  --bin-dir <dir>       Install directory (default: \${AURA_BIN_DIR:-\$HOME/.local/bin})
  --config <path>       Optional explicit YAML config file (for example gitops_locked);
                        omit to manage settings in the Web App and SQLite
  --state-dir <dir>     Runtime WorkingDirectory (default: \${AURA_STATE_DIR:-\$HOME/.local/state/aura-run})
  --unit-dir <dir>      systemd user unit dir (default: \${AURA_SYSTEMD_USER_DIR:-\$HOME/.config/systemd/user})
  --service <name>      systemd unit name (default: \${AURA_SERVICE_NAME:-aura.service})
  --repo <owner/name>   GitHub repository (default: \${AURA_REPO:-anggasct/aura})
  --ready-timeout <sec> Readiness probe timeout in seconds (default: ${AURA_READY_TIMEOUT})
  --keep-backups <n>    Number of .bak.<sha> backups to retain (default: ${AURA_KEEP_BACKUPS})
  --minimal             Skip automatic Browser & Code Interpreter runtime downloads
  --no-start            Install binary and unit without starting/restarting service
  --dry-run             Print planned actions without modifying system state
  -h, --help            Show this help message
EOF
}

log() {
	printf '[install-aura] %s\n' "$*"
}

warn() {
	printf '[install-aura] WARN: %s\n' "$*" >&2
}

die() {
	printf '[install-aura] ERROR: %s\n' "$*" >&2
	exit 1
}

cleanup() {
	if [ -n "${INSTALL_TMP}" ] && [ -e "${INSTALL_TMP}" ]; then
		rm -f "${INSTALL_TMP}"
	fi
	if [ -n "${UNIT_TMP}" ] && [ -e "${UNIT_TMP}" ]; then
		rm -f "${UNIT_TMP}"
	fi
	if [ -n "${WORK_DIR}" ] && [ -d "${WORK_DIR}" ]; then
		rm -rf "${WORK_DIR}"
	fi
}
trap cleanup EXIT

sha256_file() {
	local path="$1"
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$path" | awk '{print tolower($1)}'
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$path" | awk '{print tolower($1)}'
	else
		die "neither sha256sum nor shasum is available on PATH"
	fi
}

detect_os() {
	local raw_os="${AURA_OS:-$(uname -s)}"
	case "$raw_os" in
		Linux|linux) printf 'linux' ;;
		*) die "unsupported OS '${raw_os}': ${SCRIPT_NAME} supports Linux systemd user services only" ;;
	esac
}

detect_arch() {
	local raw_arch="${AURA_ARCH:-$(uname -m)}"
	case "$raw_arch" in
		x86_64|amd64) printf 'amd64' ;;
		aarch64|arm64) printf 'arm64' ;;
		*) die "unsupported architecture '${raw_arch}': expected amd64 (x86_64) or arm64 (aarch64)" ;;
	esac
}

require_cmd() {
	local cmd="$1"
	command -v "$cmd" >/dev/null 2>&1 || die "required command not found on PATH: ${cmd}"
}

resolve_latest_tag() {
	require_cmd curl
	local api_url="${AURA_API_BASE_URL%/}/repos/${AURA_REPO}/releases/latest"
	local payload=""
	local tag=""
	if payload="$(curl -fsSL -H 'Accept: application/vnd.github+json' "$api_url" 2>/dev/null)"; then
		tag="$(printf '%s\n' "$payload" | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
	fi
	if [ -n "$tag" ]; then
		printf '%s' "$tag"
		return 0
	fi
	if [ -n "${AURA_FALLBACK_TAG}" ]; then
		local fallback_url="${AURA_API_BASE_URL%/}/repos/${AURA_REPO}/releases/tags/${AURA_FALLBACK_TAG}"
		if payload="$(curl -fsSL -H 'Accept: application/vnd.github+json' "$fallback_url" 2>/dev/null)"; then
			tag="$(printf '%s\n' "$payload" | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)"
			if [ -n "$tag" ]; then
				warn "no stable release found; falling back to rolling pre-release '${tag}'"
				printf '%s' "$tag"
				return 0
			fi
		fi
	fi
	die "could not determine latest release tag from ${api_url}"
}

find_checksum_entry() {
	local manifest="$1"
	local arch="$2"
	local ver_no_v="$3"
	local candidate
	for candidate in \
		"aura_${ver_no_v}_linux_${arch}.tar.gz" \
		"aura_${ver_no_v}_linux_${arch}" \
		"aura-linux-${arch}.tar.gz" \
		"aura-linux-${arch}"; do
		local match
		match="$(awk -v target="$candidate" '
			NF >= 2 {
				file = $2
				sub(/^\*/, "", file)
				if (file == target) {
					print tolower($1) " " file
					exit
				}
			}
		' "$manifest")"
		if [ -n "$match" ]; then
			printf '%s\n' "$match"
			return 0
		fi
	done
	return 1
}

download_and_verify_release() {
	local tag="$1"
	local arch="$2"
	local out_bin="$3"

	require_cmd curl

	local resolved_tag="$tag"
	if [ "$resolved_tag" = "latest" ]; then
		if [ -n "$AURA_RELEASE_BASE_URL" ]; then
			die "--version latest cannot be combined with AURA_RELEASE_BASE_URL; pass an explicit version tag"
		fi
		resolved_tag="$(resolve_latest_tag)"
		log "Resolved latest release tag: ${resolved_tag}"
	fi

	case "$resolved_tag" in
		*[[:space:]]*|*[[:cntrl:]]*|*..*|*/*)
			die "invalid release version tag '${resolved_tag}'"
			;;
	esac
	if ! printf '%s' "$resolved_tag" | grep -Eq '^[A-Za-z0-9._+-]+$'; then
		die "invalid release version tag '${resolved_tag}'"
	fi

	local ver_no_v="${resolved_tag#v}"
	local base_url="${AURA_RELEASE_BASE_URL:-https://github.com/${AURA_REPO}/releases/download/${resolved_tag}}"
	base_url="${base_url%/}"

	local manifest_path="${WORK_DIR}/checksums.txt"
	local manifest_name=""
	local candidate_manifest
	for candidate_manifest in SHA256SUMS.txt checksums.txt; do
		if curl -fsSL "${base_url}/${candidate_manifest}" -o "${manifest_path}" 2>/dev/null && [ -s "${manifest_path}" ]; then
			manifest_name="${candidate_manifest}"
			break
		fi
	done
	[ -n "$manifest_name" ] || die "failed to download SHA256SUMS.txt or checksums.txt from ${base_url}"
	log "Downloaded checksum manifest: ${manifest_name}"

	local entry
	entry="$(find_checksum_entry "$manifest_path" "$arch" "$ver_no_v")" ||
		die "no Linux ${arch} asset entry found in ${manifest_name} for version ${resolved_tag}"

	local expected_sha asset_name
	expected_sha="${entry%% *}"
	asset_name="${entry#* }"

	if ! printf '%s' "$expected_sha" | grep -Eq '^[0-9a-f]{64}$'; then
		die "invalid SHA-256 digest '${expected_sha}' for ${asset_name} in ${manifest_name}"
	fi

	local asset_path="${WORK_DIR}/${asset_name}"
	log "Downloading release asset: ${base_url}/${asset_name}"
	curl -fsSL "${base_url}/${asset_name}" -o "${asset_path}" ||
		die "failed to download release asset ${base_url}/${asset_name}"

	local actual_sha
	actual_sha="$(sha256_file "${asset_path}")"
	if [ "$actual_sha" != "$expected_sha" ]; then
		die "SHA-256 mismatch for ${asset_name}: expected ${expected_sha}, got ${actual_sha} (refusing to install)"
	fi
	log "Verified SHA-256 (${asset_name}): ${actual_sha}"

	case "$asset_name" in
		*.tar.gz)
			require_cmd tar
			local extract_dir="${WORK_DIR}/extract"
			mkdir -p "${extract_dir}"
			tar -xzf "${asset_path}" -C "${extract_dir}"
			local extracted_bin=""
			if [ -f "${extract_dir}/aura" ]; then
				extracted_bin="${extract_dir}/aura"
			else
				extracted_bin="$(find "${extract_dir}" -maxdepth 2 -type f -name 'aura' | head -n 1)"
			fi
			[ -n "$extracted_bin" ] && [ -f "$extracted_bin" ] ||
				die "release archive ${asset_name} did not contain an 'aura' binary"
			cp "${extracted_bin}" "${out_bin}"
			;;
		*)
			cp "${asset_path}" "${out_bin}"
			;;
	esac
	chmod 0755 "${out_bin}"
}

render_unit() {
	local bin_path="$1"
	local config_path="$2"
	local state_dir="$3"
	local bin_dir="$4"
	local exec_start="\"${bin_path}\" server"
	if [ -n "${config_path}" ]; then
		exec_start="\"${bin_path}\" server --config \"${config_path}\""
	fi
	cat <<EOF
[Unit]
Description=Aura Personal AI Agent
After=network-online.target
Wants=network-online.target
StartLimitIntervalSec=60
StartLimitBurst=5

[Service]
Type=simple
WorkingDirectory=${state_dir}
Environment="PATH=${bin_dir}:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
ExecStart=${exec_start}
Restart=on-failure
RestartSec=3
TimeoutStopSec=20
Delegate=yes
UMask=0077
LimitNOFILE=65536

[Install]
WantedBy=default.target
EOF
}

wait_for_ready() {
	local bin_path="$1"
	local config_path="$2"
	local service_name="$3"
	local timeout_sec="$4"
	local interval="$5"

	local elapsed=0
	while [ "$elapsed" -lt "$timeout_sec" ]; do
		if systemctl --user is-active --quiet "${service_name}"; then
			if [ -n "${config_path}" ]; then
				if "${bin_path}" status --config "${config_path}" --probe ready >/dev/null 2>&1; then
					return 0
				fi
			elif "${bin_path}" status --probe ready >/dev/null 2>&1; then
				return 0
			fi
		fi
		sleep "${interval}"
		elapsed=$((elapsed + 1))
	done
	return 1
}

prune_backups() {
	local target_bin="$1"
	local keep="$2"
	local count=0
	local f
	while IFS= read -r f; do
		[ -n "$f" ] || continue
		count=$((count + 1))
		if [ "$count" -gt "$keep" ]; then
			rm -f "$f"
		fi
	done < <(ls -1t "${target_bin}.bak."* 2>/dev/null || true)
}

run_rollback() {
	local target_bin="$1"
	local config_path="$2"
	local service_name="$3"
	local timeout_sec="$4"
	local interval="$5"

	if [ "$DRY_RUN" -eq 1 ]; then
		log "[dry-run] Would restore latest ${target_bin}.bak.* backup, restart ${service_name}, and verify readiness (${timeout_sec}s)"
		exit 0
	fi

	local latest_bak=""
	latest_bak="$(ls -1t "${target_bin}.bak."* 2>/dev/null | head -n 1 || true)"
	if [ -z "$latest_bak" ] || [ ! -f "$latest_bak" ]; then
		die "no backup found matching ${target_bin}.bak.*"
	fi

	log "Restoring backup: ${latest_bak}"
	chmod 0755 "${latest_bak}"
	if ! "${latest_bak}" version >/dev/null 2>&1; then
		die "backup binary failed smoke test ('aura version'): ${latest_bak}"
	fi

	local rollback_tmp="${target_bin}.rollback.$$"
	cp -f "${latest_bak}" "${rollback_tmp}"
	chmod 0755 "${rollback_tmp}"
	mv -f "${rollback_tmp}" "${target_bin}"

	require_cmd systemctl
	systemctl --user restart "${service_name}"
	if wait_for_ready "${target_bin}" "${config_path}" "${service_name}" "${timeout_sec}" "${interval}"; then
		log "Rollback healthy:"
		"${target_bin}" version
		exit 0
	fi
	die "rollback binary failed readiness verification after restart"
}

print_setup_card_if_unclaimed() {
	local service_name="$1"
	command -v journalctl >/dev/null 2>&1 || return 0
	local logs=""
	logs="$(journalctl --user -u "${service_name}" -n 80 --no-pager 2>/dev/null || true)"
	[ -n "$logs" ] || return 0
	if ! printf '%s\n' "$logs" | grep -Fq "AURA FIRST SETUP"; then
		return 0
	fi
	local card=""
	card="$(printf '%s\n' "$logs" | awk '/AURA FIRST SETUP/{flag=1} flag{print} /\+---/{if(flag && ++borders>=1){exit}}' || true)"
	printf '\n'
	if [ -n "$card" ]; then
		printf '%s\n' "$card"
	else
		printf '%s\n' "$logs" | grep -E "Local URL:|Mobile URI:|Fingerprint:|Expires:" | tail -n 8 || true
	fi
	printf '\n'
	if [ -n "${SSH_CONNECTION:-}" ]; then
		local login_user="${USER:-$(id -un)}"
		local host_hint=""
		host_hint="$(hostname -f 2>/dev/null || hostname 2>/dev/null || echo '<server-ip>')"
		log "Connected over SSH. To open the Setup Wizard on your computer, run:"
		printf '  ssh -L 8285:127.0.0.1:8285 %s@%s\n\n' "${login_user}" "${host_hint}"
	fi
}

parse_args() {
	while [ "$#" -gt 0 ]; do
		case "$1" in
			--binary)
				[ "$#" -ge 2 ] || die "--binary requires a path"
				BINARY_PATH="$2"
				shift 2
				;;
			--version)
				[ "$#" -ge 2 ] || die "--version requires a tag or 'latest'"
				VERSION="$2"
				shift 2
				;;
			--rollback)
				ROLLBACK=1
				shift
				;;
			--bin-dir)
				[ "$#" -ge 2 ] || die "--bin-dir requires a directory"
				AURA_BIN_DIR="$2"
				shift 2
				;;
			--config)
				[ "$#" -ge 2 ] || die "--config requires a path"
				AURA_CONFIG="$2"
				shift 2
				;;
			--state-dir)
				[ "$#" -ge 2 ] || die "--state-dir requires a directory"
				AURA_STATE_DIR="$2"
				shift 2
				;;
			--unit-dir)
				[ "$#" -ge 2 ] || die "--unit-dir requires a directory"
				AURA_SYSTEMD_USER_DIR="$2"
				shift 2
				;;
			--service)
				[ "$#" -ge 2 ] || die "--service requires a unit name"
				AURA_SERVICE_NAME="$2"
				shift 2
				;;
			--repo)
				[ "$#" -ge 2 ] || die "--repo requires owner/name"
				AURA_REPO="$2"
				shift 2
				;;
			--ready-timeout)
				[ "$#" -ge 2 ] || die "--ready-timeout requires seconds"
				AURA_READY_TIMEOUT="$2"
				shift 2
				;;
			--keep-backups)
				[ "$#" -ge 2 ] || die "--keep-backups requires a positive integer"
				AURA_KEEP_BACKUPS="$2"
				shift 2
				;;
			--minimal)
				MINIMAL=1
				shift
				;;
			--no-start)
				NO_START=1
				shift
				;;
			--dry-run)
				DRY_RUN=1
				shift
				;;
			-h|--help)
				usage
				exit 0
				;;
			*)
				die "unknown argument: $1 (use --help for usage)"
				;;
		esac
	done

	local source_count=0
	[ -n "$BINARY_PATH" ] && source_count=$((source_count + 1))
	[ -n "$VERSION" ] && source_count=$((source_count + 1))
	[ "$ROLLBACK" -eq 1 ] && source_count=$((source_count + 1))
	if [ "$source_count" -gt 1 ]; then
		die "--binary, --version, and --rollback are mutually exclusive"
	fi
	if [ "$source_count" -eq 0 ]; then
		VERSION="latest"
	fi
	if ! printf '%s' "$AURA_READY_TIMEOUT" | grep -Eq '^[1-9][0-9]*$'; then
		die "--ready-timeout must be a positive integer"
	fi
	if ! printf '%s' "$AURA_KEEP_BACKUPS" | grep -Eq '^[1-9][0-9]*$'; then
		die "--keep-backups must be a positive integer"
	fi
	case "$AURA_SERVICE_NAME" in
		*[[:space:]]*|*[[:cntrl:]]*)
			die "invalid --service name '${AURA_SERVICE_NAME}'"
			;;
	esac
	if ! printf '%s' "$AURA_SERVICE_NAME" | grep -Eq '^[A-Za-z0-9@_.:-]+$'; then
		die "invalid --service name '${AURA_SERVICE_NAME}'"
	fi
	if [ -n "$VERSION" ] && [ "$VERSION" != "latest" ]; then
		case "$VERSION" in
			*[[:space:]]*|*[[:cntrl:]]*|*..*|*/*)
				die "invalid --version tag '${VERSION}'"
				;;
		esac
		if ! printf '%s' "$VERSION" | grep -Eq '^[A-Za-z0-9._+-]+$'; then
			die "invalid --version tag '${VERSION}'"
		fi
	fi
}

provision_station_defaults() {
	local target_bin="$1"
	local cfg_path="$2"
	local state_dir="$3"
	local target_arch="$4"
	local cfg_args=()
	if [ -n "$cfg_path" ]; then
		cfg_args=(--config "$cfg_path")
	fi

	if [ "$MINIMAL" = "1" ]; then
		log "Skipping managed runtime downloads (--minimal); run 'aura browser install' and 'aura interpreter install all' anytime"
	elif [ "$target_arch" = "amd64" ]; then
		log "Provisioning Browser Automation runtime (chrome-headless-shell)..."
		if ! (cd "$state_dir" && "${target_bin}" browser install ${cfg_args[@]+"${cfg_args[@]}"}); then
			warn "Browser runtime install skipped; retry anytime with 'aura browser install' or from Web/Mobile Operations"
		fi
		log "Provisioning Code Interpreter runtimes (python, javascript, go)..."
		if ! (cd "$state_dir" && "${target_bin}" interpreter install all ${cfg_args[@]+"${cfg_args[@]}"}); then
			warn "Code Interpreter runtime install skipped; retry anytime with 'aura interpreter install all' or from Web/Mobile Operations"
		fi
	else
		log "Skipping amd64-only managed runtimes on ${target_arch}"
	fi

	log "Creating initial verified backup..."
	if ! (cd "$state_dir" && "${target_bin}" storage backup ${cfg_args[@]+"${cfg_args[@]}"}); then
		warn "Initial backup skipped; Aura also runs automatic daily backups in the background"
	fi
}

main() {
	parse_args "$@"

	local target_os target_arch
	target_os="$(detect_os)"
	target_arch="$(detect_arch)"

	local target_bin="${AURA_BIN_DIR%/}/aura"
	local unit_path="${AURA_SYSTEMD_USER_DIR%/}/${AURA_SERVICE_NAME}"

	log "Target host: ${target_os}/${target_arch}"
	log "Install binary: ${target_bin}"
	if [ -n "${AURA_CONFIG}" ]; then
		log "Config path: ${AURA_CONFIG}"
	else
		log "Config mode: managed in SQLite (no YAML file)"
	fi
	log "State dir: ${AURA_STATE_DIR}"
	log "Systemd unit: ${unit_path}"

	if [ "$ROLLBACK" -eq 1 ]; then
		run_rollback "${target_bin}" "${AURA_CONFIG}" "${AURA_SERVICE_NAME}" "${AURA_READY_TIMEOUT}" "${AURA_POLL_INTERVAL}"
	fi

	if [ -n "$BINARY_PATH" ]; then
		[ -f "$BINARY_PATH" ] || die "binary not found: ${BINARY_PATH}"
		[ -s "$BINARY_PATH" ] || die "binary is empty: ${BINARY_PATH}"
	fi
	if [ -n "${AURA_CONFIG}" ]; then
		[ -f "${AURA_CONFIG}" ] || die "config file not found: ${AURA_CONFIG}"
	fi

	if [ "$DRY_RUN" -eq 1 ]; then
		if [ -n "$BINARY_PATH" ]; then
			log "[dry-run] Would stage and atomically install ${BINARY_PATH} -> ${target_bin} (0755)"
		else
			log "[dry-run] Would download and SHA-256 verify Aura ${VERSION} (${target_os}/${target_arch}) -> ${target_bin} (0755)"
		fi
		if [ -n "${AURA_CONFIG}" ]; then
			log "[dry-run] Would use explicit config at ${AURA_CONFIG} (never overwritten)"
		else
			log "[dry-run] Would boot without a YAML config file (manage settings in the Web App / SQLite)"
		fi
		log "[dry-run] Would write systemd user unit to ${unit_path}:"
		render_unit "${target_bin}" "${AURA_CONFIG}" "${AURA_STATE_DIR}" "${AURA_BIN_DIR%/}"
		if [ "$NO_START" -eq 0 ]; then
			log "[dry-run] Would run systemctl --user daemon-reload, enable, restart ${AURA_SERVICE_NAME}, and verify aura status"
			if [ "$MINIMAL" = "0" ]; then
				log "[dry-run] Would provision managed runtimes (aura browser install, aura interpreter install all) and initial backup (aura storage backup)"
			else
				log "[dry-run] Would skip managed runtime provisioning (--minimal)"
			fi
		fi
		exit 0
	fi

	WORK_DIR="$(mktemp -d)"
	local staged_bin="${WORK_DIR}/aura"

	if [ -n "$BINARY_PATH" ]; then
		cp "${BINARY_PATH}" "${staged_bin}"
		chmod 0755 "${staged_bin}"
		log "Staged local binary (SHA-256: $(sha256_file "${staged_bin}"))"
	else
		download_and_verify_release "${VERSION}" "${target_arch}" "${staged_bin}"
	fi

	if ! "${staged_bin}" version >/dev/null 2>&1; then
		die "staged binary failed smoke test ('aura version')"
	fi

	mkdir -p "${AURA_BIN_DIR}" "${AURA_STATE_DIR}" "${AURA_SYSTEMD_USER_DIR}"
	chmod 0750 "${AURA_STATE_DIR}" 2>/dev/null || true

	local backup_path=""
	if [ -f "${target_bin}" ]; then
		local prev_sha
		prev_sha="$(sha256_file "${target_bin}")"
		backup_path="${target_bin}.bak.${prev_sha:0:12}"
		cp -f "${target_bin}" "${backup_path}"
		chmod 0755 "${backup_path}"
		log "Backed up previous binary to ${backup_path}"
		prune_backups "${target_bin}" "${AURA_KEEP_BACKUPS}"
	fi

	INSTALL_TMP="${AURA_BIN_DIR%/}/.aura.install.$$"
	cp "${staged_bin}" "${INSTALL_TMP}"
	chmod 0755 "${INSTALL_TMP}"
	mv -f "${INSTALL_TMP}" "${target_bin}"
	INSTALL_TMP=""
	log "Installed ${target_bin} atomically"

	if [ -n "${AURA_CONFIG}" ]; then
		log "Using explicit config at ${AURA_CONFIG} (never overwritten)"
	fi

	UNIT_TMP="${AURA_SYSTEMD_USER_DIR%/}/.${AURA_SERVICE_NAME}.tmp.$$"
	render_unit "${target_bin}" "${AURA_CONFIG}" "${AURA_STATE_DIR}" "${AURA_BIN_DIR%/}" >"${UNIT_TMP}"
	chmod 0644 "${UNIT_TMP}"
	mv -f "${UNIT_TMP}" "${unit_path}"
	UNIT_TMP=""
	log "Wrote systemd user unit: ${unit_path}"

	if [ "$NO_START" -eq 1 ]; then
		log "Skipping systemd activation (--no-start)"
		exit 0
	fi

	require_cmd systemctl
	systemctl --user daemon-reload
	systemctl --user enable "${AURA_SERVICE_NAME}"
	systemctl --user restart "${AURA_SERVICE_NAME}"
	log "Enabled and started ${AURA_SERVICE_NAME}"

	if wait_for_ready "${target_bin}" "${AURA_CONFIG}" "${AURA_SERVICE_NAME}" "${AURA_READY_TIMEOUT}" "${AURA_POLL_INTERVAL}"; then
		log "Aura is active and ready:"
		"${target_bin}" version
		if command -v loginctl >/dev/null 2>&1; then
			local linger_state=""
			linger_state="$(loginctl show-user "${USER:-$(id -un)}" -p Linger --value 2>/dev/null || true)"
			if [ "$linger_state" = "no" ]; then
				warn "systemd user lingering is disabled; run 'sudo loginctl enable-linger ${USER:-$(id -un)}' so Aura starts on boot"
			fi
		fi
		provision_station_defaults "${target_bin}" "${AURA_CONFIG}" "${AURA_STATE_DIR}" "${target_arch}"
		print_setup_card_if_unclaimed "${AURA_SERVICE_NAME}"
		exit 0
	fi

	warn "Aura did not report ready within ${AURA_READY_TIMEOUT}s; recent logs:"
	if command -v journalctl >/dev/null 2>&1; then
		journalctl --user -u "${AURA_SERVICE_NAME}" -n 40 --no-pager >&2 || true
	fi
	if [ -n "${backup_path}" ] && [ -f "${backup_path}" ]; then
		warn "Rolling back automatically to ${backup_path}..."
		local rollback_tmp="${target_bin}.rollback.$$"
		cp -f "${backup_path}" "${rollback_tmp}"
		chmod 0755 "${rollback_tmp}"
		mv -f "${rollback_tmp}" "${target_bin}"
		systemctl --user restart "${AURA_SERVICE_NAME}" || true
		if wait_for_ready "${target_bin}" "${AURA_CONFIG}" "${AURA_SERVICE_NAME}" "${AURA_READY_TIMEOUT}" "${AURA_POLL_INTERVAL}"; then
			warn "Automatic rollback succeeded; restored previous healthy binary"
		else
			warn "Automatic rollback restart did not report ready; inspect journalctl --user -u ${AURA_SERVICE_NAME}"
		fi
	fi
	die "${AURA_SERVICE_NAME} failed readiness verification"
}

main "$@"
