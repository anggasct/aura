#!/usr/bin/env bash
set -euo pipefail

# Deterministic local test suite for scripts/install-aura-server.sh and
# scripts/deploy-station.sh. Uses temp dirs and fake shims on PATH; never
# touches the network or any live SSH host.

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
INSTALL_SCRIPT="${REPO_ROOT}/scripts/install-aura-server.sh"
DEPLOY_SCRIPT="${REPO_ROOT}/scripts/deploy-station.sh"

TEST_ROOT="$(mktemp -d)"
PASS_COUNT=0

cleanup() {
	rm -rf "${TEST_ROOT}"
}
trap cleanup EXIT

fail() {
	printf 'FAIL: %s\n' "$*" >&2
	exit 1
}

assert_eq() {
	local actual="$1"
	local expected="$2"
	local msg="$3"
	if [ "$actual" != "$expected" ]; then
		fail "${msg}: expected '${expected}', got '${actual}'"
	fi
}

assert_contains() {
	local haystack="$1"
	local needle="$2"
	local msg="$3"
	if ! printf '%s\n' "$haystack" | grep -Fq -- "$needle"; then
		fail "${msg}: expected output to contain '${needle}'; got:\n${haystack}"
	fi
}

assert_not_contains() {
	local haystack="$1"
	local needle="$2"
	local msg="$3"
	if printf '%s\n' "$haystack" | grep -Fq -- "$needle"; then
		fail "${msg}: expected output NOT to contain '${needle}'; got:\n${haystack}"
	fi
}

assert_file_exists() {
	[ -f "$1" ] || fail "expected file to exist: $1"
}

assert_file_not_exists() {
	[ ! -e "$1" ] || fail "expected path NOT to exist: $1"
}

sha256_file() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{print tolower($1)}'
	else
		shasum -a 256 "$1" | awk '{print tolower($1)}'
	fi
}

make_fake_aura() {
	local out_path="$1"
	local ver="$2"
	local health="${3:-healthy}"
	cat >"${out_path}" <<EOF
#!/usr/bin/env bash
set -euo pipefail
case "\${1:-}" in
	version)
		echo "aura ${ver}"
		exit 0
		;;
	config)
		if [ "\${2:-}" = "init" ]; then
			out=""
			shift 2
			while [ "\$#" -gt 0 ]; do
				if [ "\$1" = "--out" ]; then
					out="\$2"
					shift 2
				else
					shift
				fi
			done
			[ -n "\$out" ] || exit 1
			mkdir -p "\$(dirname "\$out")"
			printf '# generated starter config for ${ver}\n' >"\$out"
			exit 0
		fi
		exit 1
		;;
	status)
		shift
		if [ -n "\${FAKE_AURA_STATUS_LOG:-}" ]; then
			echo "\$*" >>"\${FAKE_AURA_STATUS_LOG}"
		fi
		if [ "${health}" = "healthy" ]; then
			echo "ready: yes"
			exit 0
		else
			echo "ready: no" >&2
			exit 2
		fi
		;;
	browser|interpreter|storage)
		if [ -n "\${FAKE_AURA_PROVISION_LOG:-}" ]; then
			echo "\$*" >>"\${FAKE_AURA_PROVISION_LOG}"
		fi
		if [ "\${FAKE_AURA_PROVISION_FAIL:-0}" = "1" ] && [ "\$1" != "storage" ]; then
			echo "simulated upstream error" >&2
			exit 1
		fi
		exit 0
		;;
	*)
		exit 0
		;;
esac
EOF
	chmod 0755 "${out_path}"
}

create_shims() {
	local shim_dir="$1"
	local state_dir="$2"
	mkdir -p "${shim_dir}" "${state_dir}"

	cat >"${shim_dir}/systemctl" <<EOF
#!/usr/bin/env bash
set -euo pipefail
echo "\$*" >>"${state_dir}/systemctl.log"
# Strip --user
if [ "\${1:-}" = "--user" ]; then
	shift
fi
case "\${1:-}" in
	daemon-reload|enable)
		exit 0
		;;
	restart|start)
		if [ "\${FAKE_SYSTEMCTL_FAIL_RESTART:-0}" = "1" ]; then
			exit 1
		fi
		touch "${state_dir}/service.active"
		exit 0
		;;
	is-active)
		[ -f "${state_dir}/service.active" ] && exit 0
		exit 3
		;;
	*)
		exit 0
		;;
esac
EOF
	chmod 0755 "${shim_dir}/systemctl"

	cat >"${shim_dir}/journalctl" <<EOF
#!/usr/bin/env bash
set -euo pipefail
echo "\$*" >>"${state_dir}/journalctl.log"
echo "Dec 20 19:00:00 host aura[1234]: FAKE_JOURNAL_CRASH_LINE simulated startup error"
EOF
	chmod 0755 "${shim_dir}/journalctl"

	cat >"${shim_dir}/loginctl" <<'EOF'
#!/usr/bin/env bash
echo "yes"
EOF
	chmod 0755 "${shim_dir}/loginctl"

	cat >"${shim_dir}/npm" <<EOF
#!/usr/bin/env bash
set -euo pipefail
echo "\$*" >>"${state_dir}/npm.log"
exit 0
EOF
	chmod 0755 "${shim_dir}/npm"

	cat >"${shim_dir}/uname" <<'EOF'
#!/usr/bin/env bash
case "${1:-}" in
	-s) echo "${FAKE_UNAME_S:-Linux}" ;;
	-m) echo "${FAKE_UNAME_M:-x86_64}" ;;
	*) echo "${FAKE_UNAME_S:-Linux}" ;;
esac
EOF
	chmod 0755 "${shim_dir}/uname"

	cat >"${shim_dir}/curl" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
out=""
url=""
while [ "$#" -gt 0 ]; do
	case "$1" in
		-o)
			out="$2"
			shift 2
			;;
		-H)
			shift 2
			;;
		-*)
			shift
			;;
		*)
			url="$1"
			shift
			;;
	esac
done
[ -n "$url" ] || exit 22
rel="${url##*/}"
src="${FAKE_RELEASE_DIR}/${rel}"
[ -f "$src" ] || exit 22
if [ -n "$out" ]; then
	cp "$src" "$out"
else
	cat "$src"
fi
EOF
	chmod 0755 "${shim_dir}/curl"

	cat >"${shim_dir}/ssh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
while [ "$#" -gt 0 ]; do
	case "$1" in
		--)
			shift
			break
			;;
		-o)
			shift 2
			;;
		-*)
			shift
			;;
		*)
			break
			;;
	esac
done
host="$1"
shift
cmd="$*"
echo "${host}: ${cmd}" >>"${FAKE_SSH_LOG}"
HOME="${FAKE_REMOTE_HOME}" PATH="${FAKE_REMOTE_PATH}" bash -c "${cmd}"
EOF
	chmod 0755 "${shim_dir}/ssh"

	cat >"${shim_dir}/scp" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
while [ "$#" -gt 0 ]; do
	case "$1" in
		--)
			shift
			break
			;;
		-o)
			shift 2
			;;
		-*)
			shift
			;;
		*)
			break
			;;
	esac
done
src="$1"
dst="$2"
echo "${src} -> ${dst}" >>"${FAKE_SCP_LOG}"
dst_path="${dst#*:}"
mkdir -p "$(dirname "${dst_path}")"
cp -f "${src}" "${dst_path}"
if [ "${FAKE_SCP_CORRUPT:-0}" = "1" ]; then
	printf 'CORRUPT' >>"${dst_path}"
fi
EOF
	chmod 0755 "${shim_dir}/scp"

	cat >"${shim_dir}/go" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [ "${1:-}" = "build" ]; then
	printf 'CGO_ENABLED=%s GOOS=%s GOARCH=%s ARGS=%s\n' \
		"${CGO_ENABLED:-}" "${GOOS:-}" "${GOARCH:-}" "$*" >>"${FAKE_GO_LOG}"
	out=""
	shift
	while [ "$#" -gt 0 ]; do
		if [ "$1" = "-o" ]; then
			out="$2"
			shift 2
		else
			shift
		fi
	done
	[ -n "$out" ] || exit 1
	cp -f "${FAKE_BUILT_BINARY}" "${out}"
	chmod 0755 "${out}"
	exit 0
fi
exit 0
EOF
	chmod 0755 "${shim_dir}/go"
}

run_test() {
	local name="$1"
	shift
	"$@"
	PASS_COUNT=$((PASS_COUNT + 1))
	printf 'PASS: %s\n' "$name"
}

# 1. Syntax checks
test_syntax() {
	bash -n "${INSTALL_SCRIPT}"
	bash -n "${DEPLOY_SCRIPT}"
	bash -n "$0"
}

# 2. install-aura-server.sh --dry-run makes zero mutations
test_install_dry_run() {
	local case_dir="${TEST_ROOT}/install-dry-run"
	local shim_dir="${case_dir}/shims"
	local state_dir="${case_dir}/state"
	local fake_home="${case_dir}/home"
	mkdir -p "${fake_home}"
	create_shims "${shim_dir}" "${state_dir}"

	local bin_src="${case_dir}/aura-src"
	make_fake_aura "${bin_src}" "v1.0.0-dry" "healthy"

	local out
	out="$(HOME="${fake_home}" PATH="${shim_dir}:${PATH}" AURA_OS=Linux AURA_ARCH=x86_64 \
		bash "${INSTALL_SCRIPT}" --binary "${bin_src}" --dry-run)"
	assert_contains "${out}" "Delegate=yes" "dry-run should preview Delegate=yes"
	assert_contains "${out}" "Restart=on-failure" "dry-run should preview Restart=on-failure"
	assert_contains "${out}" "ExecStart=\"${fake_home}/.local/bin/aura\" server" "dry-run should preview YAML-free ExecStart"
	if printf '%s\n' "${out}" | grep -Fq -- "--config"; then
		fail "dry-run without --config must not emit --config in ExecStart"
	fi
	assert_file_not_exists "${fake_home}/.local/bin/aura"
	assert_file_not_exists "${fake_home}/.config/aura/aura.yaml"
	assert_file_not_exists "${fake_home}/.config/systemd/user/aura.service"
	assert_file_not_exists "${state_dir}/systemctl.log"
}

# 3. install-aura-server.sh fresh YAML-free install + explicit --config mode
test_install_local_binary_and_idempotency() {
	local case_dir="${TEST_ROOT}/install-local"
	local shim_dir="${case_dir}/shims"
	local state_dir="${case_dir}/state"
	local fake_home="${case_dir}/home"
	mkdir -p "${fake_home}"
	create_shims "${shim_dir}" "${state_dir}"

	local bin_v1="${case_dir}/aura-v1"
	local bin_v2="${case_dir}/aura-v2"
	make_fake_aura "${bin_v1}" "v1.0.0" "healthy"
	make_fake_aura "${bin_v2}" "v1.1.0" "healthy"

	HOME="${fake_home}" PATH="${shim_dir}:${PATH}" AURA_OS=Linux AURA_ARCH=x86_64 AURA_POLL_INTERVAL=0 \
		FAKE_AURA_STATUS_LOG="${state_dir}/status.log" \
		bash "${INSTALL_SCRIPT}" --binary "${bin_v1}" >/dev/null

	assert_file_exists "${fake_home}/.local/bin/aura"
	[ -x "${fake_home}/.local/bin/aura" ] || fail "installed binary must be executable"
	assert_file_not_exists "${fake_home}/.config/aura/aura.yaml"
	assert_file_not_exists "${fake_home}/.config/aura/config.yaml"
	assert_file_exists "${fake_home}/.config/systemd/user/aura.service"

	local unit_content
	unit_content="$(cat "${fake_home}/.config/systemd/user/aura.service")"
	assert_contains "${unit_content}" "Delegate=yes" "unit must enable Delegate=yes"
	assert_contains "${unit_content}" "UMask=0077" "unit must set UMask=0077"
	assert_contains "${unit_content}" "Restart=on-failure" "unit must set Restart=on-failure"
	assert_contains "${unit_content}" "RestartSec=3" "unit must set RestartSec=3"
	assert_contains "${unit_content}" "ExecStart=\"${fake_home}/.local/bin/aura\" server" "unit ExecStart mismatch"
	if printf '%s\n' "${unit_content}" | grep -Fq -- "--config"; then
		fail "fresh install without --config must NOT pass --config in ExecStart"
	fi
	if printf '%s\n' "${unit_content}" | grep -Fq "NoNewPrivileges"; then
		fail "unit must NOT set NoNewPrivileges (breaks AppArmor userns transitions on Ubuntu)"
	fi
	local status_log
	status_log="$(cat "${state_dir}/status.log")"
	assert_eq "${status_log}" "--probe ready" "readiness probe without --config must omit --config"

	local sc_log
	sc_log="$(cat "${state_dir}/systemctl.log")"
	assert_contains "${sc_log}" "--user daemon-reload" "must reload systemd user daemon"
	assert_contains "${sc_log}" "--user enable aura.service" "must enable aura.service"
	assert_contains "${sc_log}" "--user restart aura.service" "must start/restart aura.service"

	# Even if a legacy aura.yaml exists on disk, omitting --config must NOT auto-attach it
	mkdir -p "${fake_home}/.config/aura"
	printf 'custom_sentinel: keep-me-intact\n' >"${fake_home}/.config/aura/aura.yaml"
	HOME="${fake_home}" PATH="${shim_dir}:${PATH}" AURA_OS=Linux AURA_ARCH=x86_64 AURA_POLL_INTERVAL=0 \
		bash "${INSTALL_SCRIPT}" --binary "${bin_v2}" >/dev/null

	assert_eq "$(cat "${fake_home}/.config/aura/aura.yaml")" "custom_sentinel: keep-me-intact" "existing file must never be overwritten"
	assert_eq "$("${fake_home}/.local/bin/aura" version)" "aura v1.1.0" "binary should upgrade atomically to v1.1.0"
	unit_content="$(cat "${fake_home}/.config/systemd/user/aura.service")"
	if printf '%s\n' "${unit_content}" | grep -Fq -- "--config"; then
		fail "upgrade without explicit --config must NOT auto-detect legacy aura.yaml"
	fi

	# Explicit --config fails closed when missing
	local rc=0
	HOME="${fake_home}" PATH="${shim_dir}:${PATH}" AURA_OS=Linux AURA_ARCH=x86_64 \
		bash "${INSTALL_SCRIPT}" --binary "${bin_v2}" --config "${case_dir}/missing.yaml" >/dev/null 2>&1 || rc=$?
	[ "$rc" -ne 0 ] || fail "explicit missing --config MUST fail closed"

	# Explicit --config passes --config to ExecStart and readiness probe without modifying the file
	local gitops_cfg="${case_dir}/gitops.yaml"
	printf 'version: 1\nconfig_mode: gitops_locked\n' >"${gitops_cfg}"
	rm -f "${state_dir}/status.log"
	HOME="${fake_home}" PATH="${shim_dir}:${PATH}" AURA_OS=Linux AURA_ARCH=x86_64 AURA_POLL_INTERVAL=0 \
		FAKE_AURA_STATUS_LOG="${state_dir}/status.log" \
		bash "${INSTALL_SCRIPT}" --binary "${bin_v2}" --config "${gitops_cfg}" >/dev/null

	unit_content="$(cat "${fake_home}/.config/systemd/user/aura.service")"
	assert_contains "${unit_content}" "ExecStart=\"${fake_home}/.local/bin/aura\" server --config \"${gitops_cfg}\"" "explicit --config must be written to ExecStart"
	assert_eq "$(cat "${state_dir}/status.log")" "--config ${gitops_cfg} --probe ready" "readiness probe with explicit --config must pass --config"
	assert_eq "$(cat "${gitops_cfg}")" "$(printf 'version: 1\nconfig_mode: gitops_locked')" "explicit config file must never be overwritten"
}

# 4. install-aura-server.sh release download + SHA-256 verification PASS and fail-closed MISMATCH
test_install_release_checksum_pass_and_fail_closed() {
	local case_dir="${TEST_ROOT}/install-release"
	local shim_dir="${case_dir}/shims"
	local state_dir="${case_dir}/state"
	local fake_home="${case_dir}/home"
	local rel_dir="${case_dir}/release"
	local pkg_dir="${case_dir}/pkg"
	mkdir -p "${fake_home}" "${rel_dir}" "${pkg_dir}"
	create_shims "${shim_dir}" "${state_dir}"

	# Package a valid release tarball for linux/arm64
	make_fake_aura "${pkg_dir}/aura" "v2.3.4" "healthy"
	local archive_name="aura_2.3.4_linux_arm64.tar.gz"
	tar -czf "${rel_dir}/${archive_name}" -C "${pkg_dir}" aura
	local good_sha
	good_sha="$(sha256_file "${rel_dir}/${archive_name}")"
	printf '%s  %s\n' "${good_sha}" "${archive_name}" >"${rel_dir}/SHA256SUMS.txt"

	# PASS case
	HOME="${fake_home}" PATH="${shim_dir}:${PATH}" \
		AURA_OS=Linux AURA_ARCH=aarch64 AURA_POLL_INTERVAL=0 \
		AURA_RELEASE_BASE_URL="https://example.invalid/releases/v2.3.4" \
		FAKE_RELEASE_DIR="${rel_dir}" \
		bash "${INSTALL_SCRIPT}" --version v2.3.4 >/dev/null

	assert_eq "$("${fake_home}/.local/bin/aura" version)" "aura v2.3.4" "release install should install verified binary"

	# FAIL-CLOSED mismatch case: tamper checksum and ensure v2.3.4 stays untouched and exit is non-zero
	printf '0000000000000000000000000000000000000000000000000000000000000000  %s\n' "${archive_name}" >"${rel_dir}/SHA256SUMS.txt"
	rm -f "${state_dir}/systemctl.log"
	local err_out=""
	local rc=0
	err_out="$(HOME="${fake_home}" PATH="${shim_dir}:${PATH}" \
		AURA_OS=Linux AURA_ARCH=aarch64 AURA_POLL_INTERVAL=0 \
		AURA_RELEASE_BASE_URL="https://example.invalid/releases/v2.3.4" \
		FAKE_RELEASE_DIR="${rel_dir}" \
		bash "${INSTALL_SCRIPT}" --version v2.3.4 2>&1)" || rc=$?

	[ "$rc" -ne 0 ] || fail "checksum mismatch MUST exit non-zero"
	assert_contains "${err_out}" "SHA-256 mismatch" "mismatch error should explain checksum failure"
	assert_file_not_exists "${state_dir}/systemctl.log"
	assert_eq "$("${fake_home}/.local/bin/aura" version)" "aura v2.3.4" "existing binary must remain intact after checksum failure"

	# Fallback to GoReleaser checksums.txt when SHA256SUMS.txt is absent
	rm -f "${rel_dir}/SHA256SUMS.txt"
	make_fake_aura "${pkg_dir}/aura" "v2.3.5" "healthy"
	local archive_v235="aura_2.3.5_linux_arm64.tar.gz"
	tar -czf "${rel_dir}/${archive_v235}" -C "${pkg_dir}" aura
	printf '%s  %s\n' "$(sha256_file "${rel_dir}/${archive_v235}")" "${archive_v235}" >"${rel_dir}/checksums.txt"

	HOME="${fake_home}" PATH="${shim_dir}:${PATH}" \
		AURA_OS=Linux AURA_ARCH=aarch64 AURA_POLL_INTERVAL=0 \
		AURA_RELEASE_BASE_URL="https://example.invalid/releases/v2.3.5" \
		FAKE_RELEASE_DIR="${rel_dir}" \
		bash "${INSTALL_SCRIPT}" --version v2.3.5 >/dev/null
	assert_eq "$("${fake_home}/.local/bin/aura" version)" "aura v2.3.5" "checksums.txt fallback should install verified binary"
}

# 5. deploy-station.sh happy path, ldflags verification, SHA-256 mismatch fail-closed, and backup pruning
test_deploy_happy_path_checksum_and_pruning() {
	local case_dir="${TEST_ROOT}/deploy-happy"
	local shim_dir="${case_dir}/shims"
	local state_dir="${case_dir}/state"
	local remote_home="${case_dir}/remote-home"
	mkdir -p "${remote_home}/.local/bin"
	create_shims "${shim_dir}" "${state_dir}"

	# Seed initial v1 binary on remote (no aura.yaml present)
	make_fake_aura "${remote_home}/.local/bin/aura" "v1.0.0" "healthy"
	local v1_sha
	v1_sha="$(sha256_file "${remote_home}/.local/bin/aura")"

	# Prepare v2 binary returned by fake go build
	local built_v2="${case_dir}/built-v2"
	make_fake_aura "${built_v2}" "v2.0.0" "healthy"

	# Dry run first: zero scp / zero mutations
	local dry_out
	dry_out="$(PATH="${shim_dir}:${PATH}" \
		FAKE_REMOTE_HOME="${remote_home}" FAKE_REMOTE_PATH="${shim_dir}:${PATH}" \
		FAKE_SSH_LOG="${state_dir}/ssh.log" FAKE_SCP_LOG="${state_dir}/scp.log" \
		FAKE_GO_LOG="${state_dir}/go.log" FAKE_BUILT_BINARY="${built_v2}" \
		bash "${DEPLOY_SCRIPT}" --host test-station --profile native-linux --dry-run)"
	assert_contains "${dry_out}" "[dry-run] Would build Aura" "dry-run should describe build"
	assert_file_not_exists "${state_dir}/scp.log"
	assert_eq "$("${remote_home}/.local/bin/aura" version)" "aura v1.0.0" "dry-run must not mutate remote binary"

	# Happy-path deploy (v1 -> v2) with fake go build and zero aura.yaml on remote
	PATH="${shim_dir}:${PATH}" \
		FAKE_REMOTE_HOME="${remote_home}" FAKE_REMOTE_PATH="${shim_dir}:${PATH}" \
		FAKE_SSH_LOG="${state_dir}/ssh.log" FAKE_SCP_LOG="${state_dir}/scp.log" \
		FAKE_GO_LOG="${state_dir}/go.log" FAKE_BUILT_BINARY="${built_v2}" \
		FAKE_AURA_STATUS_LOG="${state_dir}/status.log" \
		SKIP_WEB_BUILD=0 AURA_POLL_INTERVAL=0 \
		bash "${DEPLOY_SCRIPT}" --host test-station --profile native-linux >/dev/null

	assert_eq "$(cat "${state_dir}/status.log")" "--probe ready" "deploy readiness probe without --remote-config must omit --config"

	local npm_log
	npm_log="$(cat "${state_dir}/npm.log")"
	assert_contains "${npm_log}" "--prefix web/workspace run build" "deploy-station.sh must rebuild web/workspace assets by default"

	# Verify SKIP_WEB_BUILD=1 skips npm build cleanly
	rm -f "${state_dir}/npm.log"
	PATH="${shim_dir}:${PATH}" \
		FAKE_REMOTE_HOME="${remote_home}" FAKE_REMOTE_PATH="${shim_dir}:${PATH}" \
		FAKE_SSH_LOG="${state_dir}/ssh.log" FAKE_SCP_LOG="${state_dir}/scp.log" \
		FAKE_GO_LOG="${state_dir}/go.log" FAKE_BUILT_BINARY="${built_v2}" \
		FAKE_AURA_STATUS_LOG="${state_dir}/status.log" \
		SKIP_WEB_BUILD=1 AURA_POLL_INTERVAL=0 \
		bash "${DEPLOY_SCRIPT}" --host test-station --profile native-linux >/dev/null
	assert_file_not_exists "${state_dir}/npm.log"

	local go_log
	go_log="$(cat "${state_dir}/go.log")"
	assert_contains "${go_log}" "CGO_ENABLED=0 GOOS=linux" "go build must set CGO_ENABLED=0 GOOS=linux"
	assert_contains "${go_log}" "-trimpath" "go build must pass -trimpath"
	assert_contains "${go_log}" "internal/app.version=" "ldflags must set app.version"
	assert_contains "${go_log}" "internal/app.commit=" "ldflags must set app.commit"
	assert_contains "${go_log}" "internal/app.date=" "ldflags must set app.date"
	assert_not_contains "${go_log}" "internal/platform/capability.buildProfile=" "default native-linux deploy without --capabilities must rely on full default build"
	assert_not_contains "${go_log}" "internal/platform/capability.buildCapabilities=" "default native-linux deploy without --capabilities must not inject empty buildCapabilities"

	# Verify restricted --profile override passes explicit buildProfile ldflag
	rm -f "${state_dir}/go.log"
	PATH="${shim_dir}:${PATH}" \
		FAKE_REMOTE_HOME="${remote_home}" FAKE_REMOTE_PATH="${shim_dir}:${PATH}" \
		FAKE_SSH_LOG="${state_dir}/ssh.log" FAKE_SCP_LOG="${state_dir}/scp.log" \
		FAKE_GO_LOG="${state_dir}/go.log" FAKE_BUILT_BINARY="${built_v2}" \
		FAKE_AURA_STATUS_LOG="${state_dir}/status.log" \
		SKIP_WEB_BUILD=1 AURA_POLL_INTERVAL=0 \
		bash "${DEPLOY_SCRIPT}" --host test-station --profile core >/dev/null
	local restricted_go_log
	restricted_go_log="$(cat "${state_dir}/go.log")"
	assert_contains "${restricted_go_log}" "internal/platform/capability.buildProfile=core" "restricted --profile core must pass explicit buildProfile=core"

	assert_eq "$("${remote_home}/.local/bin/aura" version)" "aura v2.0.0" "remote binary must be swapped to v2.0.0"
	assert_file_not_exists "${remote_home}/.local/bin/aura.new"
	assert_file_exists "${remote_home}/.local/bin/aura.bak.${v1_sha}"

	# Remote SHA-256 mismatch fail-closed (corrupted scp transfer)
	local built_v3="${case_dir}/built-v3"
	make_fake_aura "${built_v3}" "v3.0.0" "healthy"
	local err_out=""
	local rc=0
	err_out="$(PATH="${shim_dir}:${PATH}" \
		FAKE_REMOTE_HOME="${remote_home}" FAKE_REMOTE_PATH="${shim_dir}:${PATH}" \
		FAKE_SSH_LOG="${state_dir}/ssh.log" FAKE_SCP_LOG="${state_dir}/scp.log" \
		FAKE_SCP_CORRUPT=1 AURA_POLL_INTERVAL=0 \
		bash "${DEPLOY_SCRIPT}" --host test-station --binary "${built_v3}" 2>&1)" || rc=$?
	[ "$rc" -ne 0 ] || fail "remote SHA-256 mismatch MUST exit non-zero"
	assert_contains "${err_out}" "remote SHA-256 mismatch" "must report remote SHA-256 mismatch"
	assert_file_not_exists "${remote_home}/.local/bin/aura.new"
	assert_eq "$("${remote_home}/.local/bin/aura" version)" "aura v2.0.0" "v2.0.0 must remain untouched on checksum mismatch"

	# Deploy 4 more versions sequentially to verify backup pruning retains only latest 3
	local ver
	for ver in v3.0.0 v4.0.0 v5.0.0 v6.0.0; do
		local next_bin="${case_dir}/bin-${ver}"
		make_fake_aura "${next_bin}" "${ver}" "healthy"
		# Sleep briefly so mtime ordering is distinct across all filesystems
		sleep 0.05
		PATH="${shim_dir}:${PATH}" \
			FAKE_REMOTE_HOME="${remote_home}" FAKE_REMOTE_PATH="${shim_dir}:${PATH}" \
			FAKE_SSH_LOG="${state_dir}/ssh.log" FAKE_SCP_LOG="${state_dir}/scp.log" \
			AURA_POLL_INTERVAL=0 \
			bash "${DEPLOY_SCRIPT}" --host test-station --binary "${next_bin}" >/dev/null
	done

	assert_eq "$("${remote_home}/.local/bin/aura" version)" "aura v6.0.0" "latest binary should be v6.0.0"
	local bak_count
	bak_count="$(ls -1 "${remote_home}/.local/bin/aura.bak."* | wc -l | tr -d ' ')"
	assert_eq "${bak_count}" "3" "backup pruning must retain exactly 3 backups"
	assert_file_not_exists "${remote_home}/.local/bin/aura.bak.${v1_sha}"
}

# 6. deploy-station.sh automatic rollback when new binary fails readiness + explicit --rollback
test_deploy_auto_rollback_and_manual_rollback() {
	local case_dir="${TEST_ROOT}/deploy-rollback"
	local shim_dir="${case_dir}/shims"
	local state_dir="${case_dir}/state"
	local remote_home="${case_dir}/remote-home"
	mkdir -p "${remote_home}/.local/bin"
	create_shims "${shim_dir}" "${state_dir}"

	# Healthy v1 currently live (no aura.yaml present)
	make_fake_aura "${remote_home}/.local/bin/aura" "v1.0.0-good" "healthy"
	local v1_sha
	v1_sha="$(sha256_file "${remote_home}/.local/bin/aura")"

	# Faulty v2 binary (fails aura status --probe ready)
	local bad_v2="${case_dir}/bad-v2"
	make_fake_aura "${bad_v2}" "v2.0.0-broken" "unhealthy"

	local err_out=""
	local rc=0
	err_out="$(PATH="${shim_dir}:${PATH}" \
		FAKE_REMOTE_HOME="${remote_home}" FAKE_REMOTE_PATH="${shim_dir}:${PATH}" \
		FAKE_SSH_LOG="${state_dir}/ssh.log" FAKE_SCP_LOG="${state_dir}/scp.log" \
		AURA_POLL_INTERVAL=0 \
		bash "${DEPLOY_SCRIPT}" --host test-station --binary "${bad_v2}" --ready-timeout 2 2>&1)" || rc=$?

	[ "$rc" -ne 0 ] || fail "failed health check deploy MUST exit non-zero"
	assert_contains "${err_out}" "FAKE_JOURNAL_CRASH_LINE" "failed deploy must print last 40 journal lines"
	assert_contains "${err_out}" "Automatic rollback succeeded" "failed deploy must automatically roll back"
	assert_eq "$("${remote_home}/.local/bin/aura" version)" "aura v1.0.0-good" "remote binary must be automatically restored to v1.0.0-good"
	assert_file_exists "${remote_home}/.local/bin/aura.bak.${v1_sha}"

	# Now deploy healthy v2, then test explicit --rollback back to v1!
	local good_v2="${case_dir}/good-v2"
	make_fake_aura "${good_v2}" "v2.1.0-good" "healthy"
	sleep 0.05
	PATH="${shim_dir}:${PATH}" \
		FAKE_REMOTE_HOME="${remote_home}" FAKE_REMOTE_PATH="${shim_dir}:${PATH}" \
		FAKE_SSH_LOG="${state_dir}/ssh.log" FAKE_SCP_LOG="${state_dir}/scp.log" \
		AURA_POLL_INTERVAL=0 \
		bash "${DEPLOY_SCRIPT}" --host test-station --binary "${good_v2}" >/dev/null
	assert_eq "$("${remote_home}/.local/bin/aura" version)" "aura v2.1.0-good" "v2.1.0-good should be active before rollback"

	PATH="${shim_dir}:${PATH}" \
		FAKE_REMOTE_HOME="${remote_home}" FAKE_REMOTE_PATH="${shim_dir}:${PATH}" \
		FAKE_SSH_LOG="${state_dir}/ssh.log" FAKE_SCP_LOG="${state_dir}/scp.log" \
		FAKE_AURA_STATUS_LOG="${state_dir}/rollback-status.log" \
		AURA_POLL_INTERVAL=0 \
		bash "${DEPLOY_SCRIPT}" --host test-station --rollback >/dev/null
	assert_eq "$("${remote_home}/.local/bin/aura" version)" "aura v1.0.0-good" "explicit --rollback must restore v1.0.0-good"
	assert_eq "$(cat "${state_dir}/rollback-status.log")" "--probe ready" "rollback readiness probe without --remote-config must omit --config"

	# Explicit --remote-config passes --config to readiness probe
	local custom_cfg="${remote_home}/gitops.yaml"
	printf 'version: 1\nconfig_mode: gitops_locked\n' >"${custom_cfg}"
	rm -f "${state_dir}/rollback-status.log"
	PATH="${shim_dir}:${PATH}" \
		FAKE_REMOTE_HOME="${remote_home}" FAKE_REMOTE_PATH="${shim_dir}:${PATH}" \
		FAKE_SSH_LOG="${state_dir}/ssh.log" FAKE_SCP_LOG="${state_dir}/scp.log" \
		FAKE_AURA_STATUS_LOG="${state_dir}/rollback-status.log" \
		AURA_POLL_INTERVAL=0 \
		bash "${DEPLOY_SCRIPT}" --host test-station --binary "${good_v2}" --remote-config "${custom_cfg}" >/dev/null
	assert_eq "$(cat "${state_dir}/rollback-status.log")" "--config ${custom_cfg} --probe ready" "deploy with explicit --remote-config must pass --config"
}

# 7. Profile alias normalization & invalid profile rejection
test_deploy_profile_validation() {
	local case_dir="${TEST_ROOT}/deploy-profiles"
	local shim_dir="${case_dir}/shims"
	local state_dir="${case_dir}/state"
	local remote_home="${case_dir}/remote-home"
	mkdir -p "${remote_home}"
	create_shims "${shim_dir}" "${state_dir}"

	local out
	out="$(PATH="${shim_dir}:${PATH}" \
		FAKE_REMOTE_HOME="${remote_home}" FAKE_REMOTE_PATH="${shim_dir}:${PATH}" \
		FAKE_SSH_LOG="${state_dir}/ssh.log" \
		bash "${DEPLOY_SCRIPT}" --host test-station --profile exec --dry-run)"
	assert_contains "${out}" "profile=exec-linux" "exec alias must normalize to exec-linux"

	out="$(PATH="${shim_dir}:${PATH}" \
		FAKE_REMOTE_HOME="${remote_home}" FAKE_REMOTE_PATH="${shim_dir}:${PATH}" \
		FAKE_SSH_LOG="${state_dir}/ssh.log" \
		bash "${DEPLOY_SCRIPT}" --host test-station --profile browser --dry-run)"
	assert_contains "${out}" "profile=browser-linux" "browser alias must normalize to browser-linux"

	local rc=0
	bash "${DEPLOY_SCRIPT}" --profile invalid-profile --dry-run >/dev/null 2>&1 || rc=$?
	[ "$rc" -ne 0 ] || fail "invalid profile must fail closed"
}

# 8. Smoke-test failure on remote staged binary fails closed before swap, and --rollback without backups fails closed
test_deploy_smoke_fail_and_no_backup_rollback() {
	local case_dir="${TEST_ROOT}/deploy-edge"
	local shim_dir="${case_dir}/shims"
	local state_dir="${case_dir}/state"
	local remote_home="${case_dir}/remote-home"
	mkdir -p "${remote_home}/.local/bin" "${remote_home}/.config/aura"
	create_shims "${shim_dir}" "${state_dir}"

	# Seed healthy v1 with NO backups yet
	make_fake_aura "${remote_home}/.local/bin/aura" "v1.0.0-only" "healthy"

	# --rollback with zero backups must fail closed cleanly
	local rb_rc=0
	local rb_out=""
	rb_out="$(PATH="${shim_dir}:${PATH}" \
		FAKE_REMOTE_HOME="${remote_home}" FAKE_REMOTE_PATH="${shim_dir}:${PATH}" \
		FAKE_SSH_LOG="${state_dir}/ssh.log" \
		bash "${DEPLOY_SCRIPT}" --host test-station --rollback 2>&1)" || rb_rc=$?
	[ "$rb_rc" -ne 0 ] || fail "--rollback with no backups must exit non-zero"
	assert_contains "${rb_out}" "no backup found" "rollback error should explain missing backup"

	# Staged binary that fails 'version' smoke test must abort BEFORE touching live binary
	local bad_elf="${case_dir}/bad-elf"
	printf '#!/usr/bin/env bash\nexit 126\n' >"${bad_elf}"
	chmod 0755 "${bad_elf}"

	local smoke_rc=0
	local smoke_out=""
	smoke_out="$(PATH="${shim_dir}:${PATH}" \
		FAKE_REMOTE_HOME="${remote_home}" FAKE_REMOTE_PATH="${shim_dir}:${PATH}" \
		FAKE_SSH_LOG="${state_dir}/ssh.log" FAKE_SCP_LOG="${state_dir}/scp.log" \
		AURA_POLL_INTERVAL=0 \
		bash "${DEPLOY_SCRIPT}" --host test-station --binary "${bad_elf}" 2>&1)" || smoke_rc=$?
	[ "$smoke_rc" -ne 0 ] || fail "broken staged binary must fail closed before swap"
	assert_contains "${smoke_out}" "failed smoke test" "smoke test error should be reported"
	assert_file_not_exists "${remote_home}/.local/bin/aura.new"
	assert_eq "$("${remote_home}/.local/bin/aura" version)" "aura v1.0.0-only" "live binary must remain untouched on smoke failure"
}

# 9. Input validation / option-injection negative tests
test_input_validation_negative_cases() {
	local rc=0

	# Reject option injection in --host
	rc=0
	bash "${DEPLOY_SCRIPT}" --host "-oProxyCommand=evil" --dry-run >/dev/null 2>&1 || rc=$?
	[ "$rc" -ne 0 ] || fail "deploy-station.sh must reject --host starting with '-'"

	# Reject whitespace in --host
	rc=0
	bash "${DEPLOY_SCRIPT}" --host "station evil" --dry-run >/dev/null 2>&1 || rc=$?
	[ "$rc" -ne 0 ] || fail "deploy-station.sh must reject whitespace in --host"

	# Reject shell metacharacters in --capabilities
	rc=0
	bash "${DEPLOY_SCRIPT}" --host station --capabilities 'exec-linux;id' --dry-run >/dev/null 2>&1 || rc=$?
	[ "$rc" -ne 0 ] || fail "deploy-station.sh must reject invalid --capabilities"

	# Reject path traversal in --service
	rc=0
	bash "${DEPLOY_SCRIPT}" --host station --service '../evil.service' --dry-run >/dev/null 2>&1 || rc=$?
	[ "$rc" -ne 0 ] || fail "deploy-station.sh must reject invalid --service"

	# Reject path traversal / slash in install-aura-server.sh --version
	rc=0
	AURA_OS=Linux AURA_ARCH=x86_64 bash "${INSTALL_SCRIPT}" --version "../evil" --dry-run >/dev/null 2>&1 || rc=$?
	[ "$rc" -ne 0 ] || fail "install-aura-server.sh must reject '..' in --version"

	rc=0
	AURA_OS=Linux AURA_ARCH=x86_64 bash "${INSTALL_SCRIPT}" --version "v1/../../etc" --dry-run >/dev/null 2>&1 || rc=$?
	[ "$rc" -ne 0 ] || fail "install-aura-server.sh must reject '/' in --version"

	rc=0
	AURA_OS=Linux AURA_ARCH=x86_64 bash "${INSTALL_SCRIPT}" --keep-backups 0 --dry-run >/dev/null 2>&1 || rc=$?
	[ "$rc" -ne 0 ] || fail "install-aura-server.sh must reject 0 for --keep-backups"

	rc=0
	AURA_OS=Linux AURA_ARCH=x86_64 bash "${INSTALL_SCRIPT}" --binary /tmp/a --rollback --dry-run >/dev/null 2>&1 || rc=$?
	[ "$rc" -ne 0 ] || fail "install-aura-server.sh must reject --binary combined with --rollback"
}

test_install_default_version_and_setup_card() {
	local case_dir="${TEST_ROOT}/install-default-card"
	local shim_dir="${case_dir}/shims"
	local state_dir="${case_dir}/state"
	local fake_home="${case_dir}/home"
	local bin_v1="${case_dir}/aura-v1"
	mkdir -p "${fake_home}"
	create_shims "${shim_dir}" "${state_dir}"

	# Default with no source flag should resolve to latest
	local dry_out=""
	dry_out="$(HOME="${fake_home}" AURA_OS=Linux AURA_ARCH=x86_64 \
		bash "${INSTALL_SCRIPT}" --dry-run)"
	assert_contains "${dry_out}" "Aura latest (linux/amd64)" "default install should target latest"

	# Setup Card printed when journalctl contains AURA UNCLAIMED SETUP MODE + SSH hint when SSH_CONNECTION is set
	cat >"${shim_dir}/journalctl" <<'EOF'
#!/usr/bin/env bash
cat <<'CARD'
+------------------------------------------------------------------+
| AURA UNCLAIMED SETUP MODE (Single-Use, 15m TTL)                  |
| Local URL:   http://127.0.0.1:8285/setup?token=testtoken123      |
+------------------------------------------------------------------+
CARD
EOF
	chmod 0755 "${shim_dir}/journalctl"

	make_fake_aura "${bin_v1}" "v1.0.0" "healthy"
	local install_out=""
	install_out="$(HOME="${fake_home}" PATH="${shim_dir}:${PATH}" \
		AURA_OS=Linux AURA_ARCH=x86_64 AURA_POLL_INTERVAL=0 \
		SSH_CONNECTION="192.0.2.1 54321 192.0.2.2 22" \
		bash "${INSTALL_SCRIPT}" --binary "${bin_v1}")"
	assert_contains "${install_out}" "http://127.0.0.1:8285/setup?token=testtoken123" "should print Setup Card URL after ready"
	assert_contains "${install_out}" "ssh -L 8285:127.0.0.1:8285" "should print SSH port-forward hint over SSH"
}

test_install_auto_rollback_and_manual_rollback() {
	local case_dir="${TEST_ROOT}/install-rollback"
	local shim_dir="${case_dir}/shims"
	local state_dir="${case_dir}/state"
	local fake_home="${case_dir}/home"
	local bin_v1="${case_dir}/aura-v1"
	local bin_bad="${case_dir}/aura-bad"
	local bin_v2="${case_dir}/aura-v2"
	mkdir -p "${fake_home}"
	create_shims "${shim_dir}" "${state_dir}"
	make_fake_aura "${bin_v1}" "v1.0.0" "healthy"
	make_fake_aura "${bin_bad}" "v2.0.0-bad" "unhealthy"
	make_fake_aura "${bin_v2}" "v2.1.0" "healthy"

	# Initial healthy v1
	HOME="${fake_home}" PATH="${shim_dir}:${PATH}" \
		AURA_OS=Linux AURA_ARCH=x86_64 AURA_POLL_INTERVAL=0 \
		bash "${INSTALL_SCRIPT}" --binary "${bin_v1}" >/dev/null
	assert_eq "$("${fake_home}/.local/bin/aura" version)" "aura v1.0.0" "initial v1 should be active"

	# Upgrade to unhealthy binary -> must fail and auto-rollback to v1
	local err_out=""
	local rc=0
	err_out="$(HOME="${fake_home}" PATH="${shim_dir}:${PATH}" \
		AURA_OS=Linux AURA_ARCH=x86_64 AURA_POLL_INTERVAL=0 \
		bash "${INSTALL_SCRIPT}" --binary "${bin_bad}" --ready-timeout 2 2>&1)" || rc=$?
	[ "$rc" -ne 0 ] || fail "unhealthy upgrade MUST exit non-zero"
	assert_contains "${err_out}" "Automatic rollback succeeded" "should report successful automatic rollback"
	assert_eq "$("${fake_home}/.local/bin/aura" version)" "aura v1.0.0" "must restore v1 after failed readiness"

	# Healthy upgrade to v2.1.0, then explicit --rollback restores v1.0.0
	HOME="${fake_home}" PATH="${shim_dir}:${PATH}" \
		AURA_OS=Linux AURA_ARCH=x86_64 AURA_POLL_INTERVAL=0 \
		bash "${INSTALL_SCRIPT}" --binary "${bin_v2}" >/dev/null
	assert_eq "$("${fake_home}/.local/bin/aura" version)" "aura v2.1.0" "v2.1.0 should be active"

	HOME="${fake_home}" PATH="${shim_dir}:${PATH}" \
		AURA_OS=Linux AURA_ARCH=x86_64 AURA_POLL_INTERVAL=0 \
		bash "${INSTALL_SCRIPT}" --rollback >/dev/null
	assert_eq "$("${fake_home}/.local/bin/aura" version)" "aura v1.0.0" "explicit --rollback should restore v1.0.0"
}

test_install_battery_included_provisioning_and_minimal_opt_out() {
	local case_dir="${TEST_ROOT}/install-provision"
	local shim_dir="${case_dir}/shims"
	local state_dir="${case_dir}/state"
	local fake_home="${case_dir}/home"
	mkdir -p "${fake_home}"
	create_shims "${shim_dir}" "${state_dir}"

	local bin_v1="${case_dir}/aura-v1"
	make_fake_aura "${bin_v1}" "v2.0.0" "healthy"

	# Default install provisions browser, interpreter all, and initial storage backup
	HOME="${fake_home}" PATH="${shim_dir}:${PATH}" AURA_OS=Linux AURA_ARCH=x86_64 AURA_POLL_INTERVAL=0 \
		FAKE_AURA_PROVISION_LOG="${state_dir}/provision-default.log" \
		bash "${INSTALL_SCRIPT}" --binary "${bin_v1}" >/dev/null
	local default_log
	default_log="$(cat "${state_dir}/provision-default.log")"
	assert_contains "${default_log}" "browser install" "default install must run browser install"
	assert_contains "${default_log}" "interpreter install all" "default install must run interpreter install all"
	assert_contains "${default_log}" "storage backup" "default install must create initial backup"

	# --minimal skips browser and interpreter downloads while still creating initial backup
	HOME="${fake_home}" PATH="${shim_dir}:${PATH}" AURA_OS=Linux AURA_ARCH=x86_64 AURA_POLL_INTERVAL=0 \
		FAKE_AURA_PROVISION_LOG="${state_dir}/provision-minimal.log" \
		bash "${INSTALL_SCRIPT}" --binary "${bin_v1}" --minimal >/dev/null
	local minimal_log
	minimal_log="$(cat "${state_dir}/provision-minimal.log")"
	assert_not_contains "${minimal_log}" "browser install" "--minimal must skip browser install"
	assert_not_contains "${minimal_log}" "interpreter install" "--minimal must skip interpreter install"
	assert_contains "${minimal_log}" "storage backup" "--minimal should still run initial backup"

	# Upstream runtime download failure emits warning without rolling back healthy binary
	local warn_out=""
	warn_out="$(HOME="${fake_home}" PATH="${shim_dir}:${PATH}" AURA_OS=Linux AURA_ARCH=x86_64 AURA_POLL_INTERVAL=0 \
		FAKE_AURA_PROVISION_FAIL=1 \
		bash "${INSTALL_SCRIPT}" --binary "${bin_v1}" 2>&1)"
	assert_contains "${warn_out}" "Browser runtime install skipped" "must warn when browser install fails"
	assert_contains "${warn_out}" "Code Interpreter runtime install skipped" "must warn when interpreter install fails"
	assert_eq "$("${fake_home}/.local/bin/aura" version)" "aura v2.0.0" "must keep healthy binary on runtime download failure"
}

run_test "bash -n syntax check" test_syntax
run_test "install-aura-server.sh --dry-run" test_install_dry_run
run_test "install-aura-server.sh local install, unit hardening & config preservation" test_install_local_binary_and_idempotency
run_test "install-aura-server.sh release SHA-256 pass & fail-closed mismatch" test_install_release_checksum_pass_and_fail_closed
run_test "install-aura-server.sh default latest, Setup Card & SSH hint" test_install_default_version_and_setup_card
run_test "install-aura-server.sh automatic rollback & explicit --rollback" test_install_auto_rollback_and_manual_rollback
run_test "install-aura-server.sh battery-included provisioning & --minimal opt-out" test_install_battery_included_provisioning_and_minimal_opt_out
run_test "deploy-station.sh happy path, ldflags, SHA-256 mismatch & backup pruning" test_deploy_happy_path_checksum_and_pruning
run_test "deploy-station.sh automatic rollback on failure & explicit --rollback" test_deploy_auto_rollback_and_manual_rollback
run_test "deploy-station.sh profile normalization & validation" test_deploy_profile_validation
run_test "deploy-station.sh staged smoke-test failure & empty rollback fail-closed" test_deploy_smoke_fail_and_no_backup_rollback
run_test "input validation & option-injection negative cases" test_input_validation_negative_cases

printf 'All %d deploy script test suites passed.\n' "${PASS_COUNT}"
