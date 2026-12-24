#!/usr/bin/env bash
set -euo pipefail

# One-command atomic remote deploy & automatic rollback for Aura.
# Builds a clean static Linux binary with canonical ldflags (or uses a prebuilt
# binary), verifies SHA-256 end-to-end, smoke-tests before swap, backs up and
# prunes previous releases, restarts systemd --user aura.service, verifies
# readiness, and automatically rolls back on failure.

SCRIPT_NAME="$(basename "$0")"
SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

PKG="github.com/anggasct/aura/internal/app"
CAPS_PKG="github.com/anggasct/aura/internal/platform/capability"

HOST="${AURA_DEPLOY_HOST:-station}"
PROFILE="${AURA_DEPLOY_PROFILE:-native-linux}"
CAPABILITIES="${AURA_DEPLOY_CAPABILITIES:-}"
GIT_REF="${AURA_DEPLOY_REF:-HEAD}"
BINARY_PATH="${AURA_DEPLOY_BINARY:-}"
REMOTE_BIN="${AURA_REMOTE_BIN:-}"
REMOTE_CONFIG="${AURA_REMOTE_CONFIG:-}"
SERVICE_NAME="${AURA_SERVICE_NAME:-aura.service}"
READY_TIMEOUT="${AURA_READY_TIMEOUT:-20}"
POLL_INTERVAL="${AURA_POLL_INTERVAL:-1}"
KEEP_BACKUPS="${AURA_KEEP_BACKUPS:-3}"

ROLLBACK=0
DRY_RUN=0
SKIP_BUILD=0
WORK_DIR=""
TEMP_WORKTREE=""

usage() {
	cat <<EOF
Usage: ${SCRIPT_NAME} [options]

Atomically deploy or roll back Aura on a remote Linux systemd --user host.

Options:
  --host <ssh-host>          SSH host alias or user@host (default: ${HOST})
  --profile <profile>        Build profile: native-linux|core|exec|browser
                             (also accepts exec-linux|browser-linux; default: ${PROFILE})
  --capabilities <csv>       Optional extra compiled capabilities (default: empty)
  --ref <git-ref>            Git ref to build (default: HEAD / current working tree)
  --binary <prebuilt-path>   Deploy a prebuilt Linux binary directly (skips go build)
  --skip-build               Skip go build; uses --binary or dist/aura-linux-<arch>
  --rollback                 Restore latest remote backup, restart, and verify readiness
  --remote-bin <path>        Remote binary path (default: \$HOME/.local/bin/aura)
  --remote-config <path>     Optional explicit remote YAML config path (default: none)
  --service <name>           Remote systemd --user unit (default: ${SERVICE_NAME})
  --ready-timeout <sec>      Readiness poll timeout in seconds (default: ${READY_TIMEOUT})
  --keep-backups <count>     Number of .bak.<sha> backups to retain (default: ${KEEP_BACKUPS})
  --dry-run                  Show planned steps without modifying remote host
  -h, --help                 Show this help message
EOF
}

log() {
	printf '[deploy-station] %s\n' "$*"
}

warn() {
	printf '[deploy-station] WARN: %s\n' "$*" >&2
}

die() {
	printf '[deploy-station] ERROR: %s\n' "$*" >&2
	exit 1
}

cleanup() {
	if [ -n "${TEMP_WORKTREE}" ] && [ -d "${TEMP_WORKTREE}" ]; then
		git -C "${REPO_ROOT}" worktree remove --force "${TEMP_WORKTREE}" >/dev/null 2>&1 || rm -rf "${TEMP_WORKTREE}"
	fi
	if [ -n "${WORK_DIR}" ] && [ -d "${WORK_DIR}" ]; then
		rm -rf "${WORK_DIR}"
	fi
}
trap cleanup EXIT

require_cmd() {
	command -v "$1" >/dev/null 2>&1 || die "required command not found on PATH: $1"
}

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

normalize_profile() {
	case "$1" in
		native-linux) printf 'native-linux' ;;
		core) printf 'core' ;;
		exec|exec-linux) printf 'exec-linux' ;;
		browser|browser-linux) printf 'browser-linux' ;;
		*) die "unsupported profile '$1': expected native-linux, core, exec (exec-linux), or browser (browser-linux)" ;;
	esac
}

ssh_run_script() {
	local host="$1"
	shift
	local arg_str=""
	local arg
	for arg in "$@"; do
		arg_str="${arg_str} $(printf '%q' "$arg")"
	done
	ssh -o BatchMode=yes -o ConnectTimeout=10 -- "$host" "bash -s --${arg_str}"
}

detect_remote_platform() {
	local host="$1"
	local raw
	raw="$(ssh_run_script "$host" <<'REMOTE_EOF'
set -euo pipefail
printf '%s %s %s\n' "$(uname -s)" "$(uname -m)" "$HOME"
REMOTE_EOF
)" || die "failed to detect remote platform on ${host}"

	local raw_os raw_arch remote_home
	read -r raw_os raw_arch remote_home <<<"$raw"

	local os arch
	case "$raw_os" in
		Linux|linux) os="linux" ;;
		*) die "remote host ${host} OS '${raw_os}' is unsupported (expected Linux)" ;;
	esac
	case "$raw_arch" in
		x86_64|amd64) arch="amd64" ;;
		aarch64|arm64) arch="arm64" ;;
		*) die "remote host ${host} arch '${raw_arch}' is unsupported (expected amd64 or arm64)" ;;
	esac
	[ -n "$remote_home" ] || die "could not resolve remote HOME on ${host}"

	printf '%s %s %s\n' "$os" "$arch" "$remote_home"
}

build_binary() {
	local target_os="$1"
	local target_arch="$2"
	local profile="$3"
	local capabilities="$4"
	local git_ref="$5"
	local out_bin="$6"

	require_cmd go
	require_cmd git

	local build_dir="${REPO_ROOT}"
	if [ "$git_ref" != "HEAD" ]; then
		TEMP_WORKTREE="${WORK_DIR}/ref-worktree"
		log "Preparing isolated worktree for ref '${git_ref}'"
		git -C "${REPO_ROOT}" worktree add --detach "${TEMP_WORKTREE}" "${git_ref}" >/dev/null ||
			die "failed to check out git ref '${git_ref}'"
		build_dir="${TEMP_WORKTREE}"
	fi

	local version commit build_date
	version="$(git -C "${build_dir}" describe --tags --always --dirty 2>/dev/null || echo dev)"
	commit="$(git -C "${build_dir}" rev-parse --short HEAD 2>/dev/null || echo none)"
	if [ -n "${SOURCE_DATE_EPOCH:-}" ]; then
		build_date="$(date -u -d "@${SOURCE_DATE_EPOCH}" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null || date -u -r "${SOURCE_DATE_EPOCH}" +%Y-%m-%dT%H:%M:%SZ)"
	else
		build_date="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
	fi

	local ldflags="-s -w -X ${PKG}.version=${version} -X ${PKG}.commit=${commit} -X ${PKG}.date=${build_date}"
	if [ -n "${capabilities}" ]; then
		ldflags="${ldflags} -X ${CAPS_PKG}.buildProfile=${profile} -X ${CAPS_PKG}.buildCapabilities=${capabilities}"
	elif [ "${profile}" != "native-linux" ]; then
		ldflags="${ldflags} -X ${CAPS_PKG}.buildProfile=${profile}"
	fi

	if [ "${SKIP_WEB_BUILD:-0}" != "1" ] && [ -f "${build_dir}/web/workspace/package.json" ]; then
		require_cmd npm
		log "Building Web Workspace assets"
		(
			cd "${build_dir}"
			if [ ! -d web/workspace/node_modules ]; then
				npm --prefix web/workspace ci >/dev/null
			fi
			npm --prefix web/workspace run build >/dev/null
		) || die "web workspace build failed"
	fi

	log "Building Aura (${target_os}/${target_arch}, profile=${profile}, version=${version}, commit=${commit})"
	(
		cd "${build_dir}"
		CGO_ENABLED=0 GOOS="${target_os}" GOARCH="${target_arch}" go build \
			-trimpath \
			-ldflags "${ldflags}" \
			-o "${out_bin}" \
			./cmd/aura
	) || die "go build failed"

	[ -f "${out_bin}" ] && [ -s "${out_bin}" ] || die "go build produced no binary at ${out_bin}"
	chmod 0755 "${out_bin}"
}

run_rollback() {
	local host="$1"
	local remote_bin="$2"
	local remote_config="$3"
	local service_name="$4"
	local ready_timeout="$5"
	local poll_interval="$6"

	if [ "$DRY_RUN" -eq 1 ]; then
		log "[dry-run] Would find latest ${remote_bin}.bak.* on ${host}"
		log "[dry-run] Would atomically restore it to ${remote_bin}, restart ${service_name}, and verify readiness (${ready_timeout}s)"
		return 0
	fi

	log "Rolling back ${host} (${remote_bin})..."
	ssh_run_script "$host" \
		"$remote_bin" "$remote_config" "$service_name" "$ready_timeout" "$poll_interval" <<'REMOTE_EOF'
set -euo pipefail

remote_bin="$1"
remote_config="$2"
service_name="$3"
ready_timeout="$4"
poll_interval="$5"

latest_bak=""
if ls -1t "${remote_bin}.bak."* >/dev/null 2>&1; then
	latest_bak="$(ls -1t "${remote_bin}.bak."* | head -n 1)"
fi
if [ -z "$latest_bak" ] || [ ! -f "$latest_bak" ]; then
	echo "[remote] ERROR: no backup found matching ${remote_bin}.bak.*" >&2
	exit 1
fi

echo "[remote] Restoring backup: ${latest_bak}"
chmod 0755 "${latest_bak}"
if ! "${latest_bak}" version >/dev/null 2>&1; then
	echo "[remote] ERROR: backup binary failed smoke check ('version'): ${latest_bak}" >&2
	exit 1
fi

rollback_tmp="${remote_bin}.rollback.$$"
cp -f "${latest_bak}" "${rollback_tmp}"
chmod 0755 "${rollback_tmp}"
mv -f "${rollback_tmp}" "${remote_bin}"

systemctl --user restart "${service_name}"

elapsed=0
while [ "$elapsed" -lt "$ready_timeout" ]; do
	if systemctl --user is-active --quiet "${service_name}"; then
		if [ -n "${remote_config}" ]; then
			if "${remote_bin}" status --config "${remote_config}" --probe ready >/dev/null 2>&1; then
				echo "[remote] Rollback healthy:"
				"${remote_bin}" version
				exit 0
			fi
		elif "${remote_bin}" status --probe ready >/dev/null 2>&1; then
			echo "[remote] Rollback healthy:"
			"${remote_bin}" version
			exit 0
		fi
	fi
	sleep "${poll_interval}"
	elapsed=$((elapsed + 1))
done

echo "[remote] ERROR: service ${service_name} failed readiness after rollback (${ready_timeout}s)" >&2
if command -v journalctl >/dev/null 2>&1; then
	journalctl --user -u "${service_name}" -n 40 --no-pager >&2 || true
fi
exit 1
REMOTE_EOF
}

parse_args() {
	while [ "$#" -gt 0 ]; do
		case "$1" in
			--host)
				[ "$#" -ge 2 ] || die "--host requires an SSH target"
				HOST="$2"
				shift 2
				;;
			--profile)
				[ "$#" -ge 2 ] || die "--profile requires a value"
				PROFILE="$2"
				shift 2
				;;
			--capabilities)
				[ "$#" -ge 2 ] || die "--capabilities requires a value"
				CAPABILITIES="$2"
				shift 2
				;;
			--ref)
				[ "$#" -ge 2 ] || die "--ref requires a git ref"
				GIT_REF="$2"
				shift 2
				;;
			--binary)
				[ "$#" -ge 2 ] || die "--binary requires a path"
				BINARY_PATH="$2"
				shift 2
				;;
			--skip-build)
				SKIP_BUILD=1
				shift
				;;
			--rollback)
				ROLLBACK=1
				shift
				;;
			--remote-bin)
				[ "$#" -ge 2 ] || die "--remote-bin requires a path"
				REMOTE_BIN="$2"
				shift 2
				;;
			--remote-config)
				[ "$#" -ge 2 ] || die "--remote-config requires a path"
				REMOTE_CONFIG="$2"
				shift 2
				;;
			--service)
				[ "$#" -ge 2 ] || die "--service requires a unit name"
				SERVICE_NAME="$2"
				shift 2
				;;
			--ready-timeout)
				[ "$#" -ge 2 ] || die "--ready-timeout requires seconds"
				READY_TIMEOUT="$2"
				shift 2
				;;
			--keep-backups)
				[ "$#" -ge 2 ] || die "--keep-backups requires a positive integer"
				KEEP_BACKUPS="$2"
				shift 2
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

	PROFILE="$(normalize_profile "$PROFILE")"
	if [ -z "$HOST" ]; then
		die "--host must not be empty"
	fi
	case "$HOST" in
		-*|*[[:space:]]*|*[[:cntrl:]]*)
			die "invalid --host '${HOST}': must not start with '-' or contain whitespace/control characters"
			;;
	esac
	if ! printf '%s' "$HOST" | grep -Eq '^[[:graph:]]+$'; then
		die "invalid --host '${HOST}': must not contain whitespace or control characters"
	fi
	if [ -n "$CAPABILITIES" ]; then
		case "$CAPABILITIES" in
			*[[:space:]]*|*[[:cntrl:]]*)
				die "invalid --capabilities '${CAPABILITIES}': expected comma-separated capability identifiers"
				;;
		esac
		if ! printf '%s' "$CAPABILITIES" | grep -Eq '^[A-Za-z0-9_,.-]+$'; then
			die "invalid --capabilities '${CAPABILITIES}': expected comma-separated capability identifiers"
		fi
	fi
	case "$SERVICE_NAME" in
		*[[:space:]]*|*[[:cntrl:]]*)
			die "invalid --service '${SERVICE_NAME}'"
			;;
	esac
	if ! printf '%s' "$SERVICE_NAME" | grep -Eq '^[A-Za-z0-9@_.:-]+$'; then
		die "invalid --service '${SERVICE_NAME}'"
	fi
	if ! printf '%s' "$READY_TIMEOUT" | grep -Eq '^[1-9][0-9]*$'; then
		die "--ready-timeout must be a positive integer"
	fi
	if ! printf '%s' "$KEEP_BACKUPS" | grep -Eq '^[1-9][0-9]*$'; then
		die "--keep-backups must be a positive integer"
	fi
}

main() {
	parse_args "$@"
	require_cmd ssh

	local platform_info remote_os remote_arch remote_home
	platform_info="$(detect_remote_platform "$HOST")"
	read -r remote_os remote_arch remote_home <<<"$platform_info"

	local target_bin="${REMOTE_BIN:-${remote_home}/.local/bin/aura}"
	local target_config="${REMOTE_CONFIG}"

	log "Target host: ${HOST} (${remote_os}/${remote_arch})"
	log "Remote binary: ${target_bin}"
	log "Remote service: ${SERVICE_NAME}"

	if [ "$ROLLBACK" -eq 1 ]; then
		run_rollback "$HOST" "$target_bin" "$target_config" "$SERVICE_NAME" "$READY_TIMEOUT" "$POLL_INTERVAL"
		exit 0
	fi

	require_cmd scp
	WORK_DIR="$(mktemp -d)"

	local deploy_bin=""
	if [ -n "$BINARY_PATH" ]; then
		[ -f "$BINARY_PATH" ] || die "prebuilt binary not found: ${BINARY_PATH}"
		[ -s "$BINARY_PATH" ] || die "prebuilt binary is empty: ${BINARY_PATH}"
		deploy_bin="$BINARY_PATH"
		log "Using prebuilt binary: ${deploy_bin}"
	elif [ "$SKIP_BUILD" -eq 1 ]; then
		local default_dist="${REPO_ROOT}/dist/aura-${remote_os}-${remote_arch}"
		[ -f "$default_dist" ] || die "--skip-build requested but no binary found at ${default_dist} (pass --binary <path>)"
		deploy_bin="$default_dist"
		log "Using existing dist binary: ${deploy_bin}"
	elif [ "$DRY_RUN" -eq 1 ]; then
		log "[dry-run] Would build Aura (${remote_os}/${remote_arch}, profile=${PROFILE}, ref=${GIT_REF})"
	else
		deploy_bin="${WORK_DIR}/aura-${remote_os}-${remote_arch}"
		build_binary "$remote_os" "$remote_arch" "$PROFILE" "$CAPABILITIES" "$GIT_REF" "$deploy_bin"
	fi

	if [ "$DRY_RUN" -eq 1 ]; then
		log "[dry-run] Would compute SHA-256 and upload binary to ${HOST}:${target_bin}.new"
		log "[dry-run] Would verify remote SHA-256 and run '${target_bin}.new version'"
		log "[dry-run] Would back up existing ${target_bin} -> ${target_bin}.bak.<old-sha> (keeping latest ${KEEP_BACKUPS})"
		log "[dry-run] Would atomically swap ${target_bin}.new -> ${target_bin}, restart ${SERVICE_NAME}, and poll readiness (${READY_TIMEOUT}s)"
		log "[dry-run] On failure, would print last 40 journal lines, automatically roll back to previous backup, and exit non-zero"
		exit 0
	fi

	local local_sha
	local_sha="$(sha256_file "$deploy_bin")"
	log "Local binary SHA-256: ${local_sha}"

	local remote_dir
	remote_dir="$(dirname "$target_bin")"
	ssh_run_script "$HOST" "$remote_dir" <<'REMOTE_EOF'
set -euo pipefail
mkdir -p "$1"
REMOTE_EOF

	log "Uploading staged binary to ${HOST}:${target_bin}.new"
	scp -o BatchMode=yes -o ConnectTimeout=10 -- "$deploy_bin" "${HOST}:${target_bin}.new" ||
		die "failed to upload binary to ${HOST}:${target_bin}.new"

	log "Verifying remote binary, performing atomic swap, and checking readiness..."
	ssh_run_script "$HOST" \
		"$target_bin" "$target_config" "$SERVICE_NAME" "$local_sha" \
		"$READY_TIMEOUT" "$POLL_INTERVAL" "$KEEP_BACKUPS" <<'REMOTE_EOF'
set -euo pipefail

remote_bin="$1"
remote_config="$2"
service_name="$3"
expected_sha="$4"
ready_timeout="$5"
poll_interval="$6"
keep_backups="$7"

staged_bin="${remote_bin}.new"

sha256_remote() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{print tolower($1)}'
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | awk '{print tolower($1)}'
	else
		echo "[remote] ERROR: neither sha256sum nor shasum found on remote host" >&2
		exit 1
	fi
}

wait_ready() {
	local elapsed=0
	while [ "$elapsed" -lt "$ready_timeout" ]; do
		if systemctl --user is-active --quiet "${service_name}"; then
			if [ -n "${remote_config}" ]; then
				if "${remote_bin}" status --config "${remote_config}" --probe ready >/dev/null 2>&1; then
					return 0
				fi
			elif "${remote_bin}" status --probe ready >/dev/null 2>&1; then
				return 0
			fi
		fi
		sleep "${poll_interval}"
		elapsed=$((elapsed + 1))
	done
	return 1
}

[ -f "${staged_bin}" ] || { echo "[remote] ERROR: staged binary missing at ${staged_bin}" >&2; exit 1; }
chmod 0755 "${staged_bin}"

actual_sha="$(sha256_remote "${staged_bin}")"
if [ "${actual_sha}" != "${expected_sha}" ]; then
	rm -f "${staged_bin}"
	echo "[remote] ERROR: remote SHA-256 mismatch: expected ${expected_sha}, got ${actual_sha} (aborted before swap)" >&2
	exit 1
fi
echo "[remote] Verified remote SHA-256: ${actual_sha}"

if ! staged_version="$("${staged_bin}" version 2>&1)"; then
	rm -f "${staged_bin}"
	echo "[remote] ERROR: staged binary failed smoke test ('${staged_bin} version'):" >&2
	echo "${staged_version}" >&2
	exit 1
fi

backup_path=""
if [ -f "${remote_bin}" ]; then
	old_sha="$(sha256_remote "${remote_bin}")"
	backup_path="${remote_bin}.bak.${old_sha}"
	cp -f "${remote_bin}" "${backup_path}"
	chmod 0755 "${backup_path}"
	echo "[remote] Backed up previous binary -> ${backup_path}"

	# Prune backups beyond keep_backups (newest first).
	idx=0
	while IFS= read -r bak; do
		[ -n "$bak" ] || continue
		idx=$((idx + 1))
		if [ "$idx" -gt "$keep_backups" ] && [ "$bak" != "$backup_path" ]; then
			rm -f "$bak"
		fi
	done < <(ls -1t "${remote_bin}.bak."* 2>/dev/null || true)
fi

# Atomic swap inside the same directory.
mv -f "${staged_bin}" "${remote_bin}"
echo "[remote] Atomically swapped ${remote_bin}"

deploy_ok=0
if systemctl --user restart "${service_name}"; then
	if wait_ready; then
		deploy_ok=1
	fi
fi

if [ "$deploy_ok" -eq 1 ]; then
	echo "[remote] Deployment healthy:"
	"${remote_bin}" version
	exit 0
fi

echo "[remote] ERROR: new binary failed startup or readiness check within ${ready_timeout}s" >&2
echo "[remote] Last 40 journal lines for ${service_name}:" >&2
if command -v journalctl >/dev/null 2>&1; then
	journalctl --user -u "${service_name}" -n 40 --no-pager >&2 || true
fi

if [ -n "${backup_path}" ] && [ -f "${backup_path}" ]; then
	echo "[remote] Automatically rolling back to ${backup_path}..." >&2
	rollback_tmp="${remote_bin}.rollback.$$"
	cp -f "${backup_path}" "${rollback_tmp}"
	chmod 0755 "${rollback_tmp}"
	mv -f "${rollback_tmp}" "${remote_bin}"
	if systemctl --user restart "${service_name}" && wait_ready; then
		echo "[remote] Automatic rollback succeeded; restored previous healthy binary:" >&2
		"${remote_bin}" version >&2 || true
	else
		echo "[remote] CRITICAL: automatic rollback restart/readiness also failed!" >&2
	fi
else
	echo "[remote] WARN: no previous backup existed to roll back to" >&2
fi

exit 1
REMOTE_EOF
}

main "$@"
