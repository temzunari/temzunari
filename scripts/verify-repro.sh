#!/bin/sh
# Verifies bit-for-bit reproducibility of pure self-hosted Temzunari release builds by running
# two independent builds from distinct directory depths and noisy environment variables.
set -eu

VERSION=""
BOOTSTRAP_BIN="${TEMZUNARI_BOOTSTRAP:-}"
BOOTSTRAP_ORIGIN=""
KEEP_TMP="0"
OUT_DIR=""

usage() {
	cat <<'EOF'
Usage: scripts/verify-repro.sh --version <X.Y.Z> [--bootstrap <path>] [--bootstrap-origin <origin>] [--out-dir <dir>] [--keep-tmp]

Runs two isolated self-hosted builds in different directory structures and verifies 100%
SHA-256 bit-exact equality of all binaries, archives, SPDX SBOM, and SHA256SUMS.
EOF
}

while [ "$#" -gt 0 ]; do
	case "$1" in
		--version)
			VERSION="${2:-}"
			shift 2
			;;
		--bootstrap)
			BOOTSTRAP_BIN="${2:-}"
			shift 2
			;;
		--bootstrap-origin)
			BOOTSTRAP_ORIGIN="${2:-}"
			shift 2
			;;
		--out-dir)
			OUT_DIR="${2:-}"
			shift 2
			;;
		--keep-tmp)
			KEEP_TMP="1"
			shift
			;;
		-h|--help)
			usage
			exit 0
			;;
		*)
			printf 'error: unknown argument: %s\n' "$1" >&2
			usage >&2
			exit 2
			;;
	esac
done

VERSION="${VERSION#v}"
if [ -z "${VERSION}" ]; then
	printf 'error: --version is required\n' >&2
	usage >&2
	exit 2
fi

REPO_ROOT="$(git rev-parse --show-toplevel)"
COMMIT="$(git rev-parse HEAD)"
EPOCH="$(git log -1 --pretty=%ct)"

if [ -z "${BOOTSTRAP_BIN}" ]; then
	if [ -x "${REPO_ROOT}/target/temzunari" ]; then
		BOOTSTRAP_BIN="${REPO_ROOT}/target/temzunari"
	elif command -v temzunari >/dev/null 2>&1; then
		BOOTSTRAP_BIN="$(command -v temzunari)"
	else
		BOOTSTRAP_BIN="$("${REPO_ROOT}/scripts/fetch-bootstrap.sh")"
	fi
fi

BASE_TMP="$(mktemp -d "${TMPDIR:-/tmp}/temzunari-repro-XXXXXX")"
cleanup() {
	if [ "${KEEP_TMP}" = "0" ]; then
		rm -rf "${BASE_TMP}"
	else
		printf '==> Preserved reproducibility workspaces at %s\n' "${BASE_TMP}"
	fi
}
trap cleanup EXIT INT TERM

# Intentionally use distinct directory depths and names to verify --remap-path-prefix independence.
SRC_A="${BASE_TMP}/alpha/src"
SRC_B="${BASE_TMP}/beta/nested/checkout/src"
OUT_A="${BASE_TMP}/out-a"
OUT_B="${BASE_TMP}/out-b"
mkdir -p "$(dirname "${SRC_A}")" "$(dirname "${SRC_B}")" "${OUT_A}" "${OUT_B}"

git clone --quiet --no-hardlinks "${REPO_ROOT}" "${SRC_A}"
git -C "${SRC_A}" checkout --quiet "${COMMIT}"
git clone --quiet --no-hardlinks "${REPO_ROOT}" "${SRC_B}"
git -C "${SRC_B}" checkout --quiet "${COMMIT}"

ORIGIN_FLAG=""
if [ -n "${BOOTSTRAP_ORIGIN}" ]; then
	ORIGIN_FLAG="${BOOTSTRAP_ORIGIN}"
fi

HOST_NPROC="$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null || echo 4)"
TOTAL_BUDGET="${TEMZUNARI_JOBS:-${HOST_NPROC}}"
case "${TOTAL_BUDGET}" in
	''|*[!0-9]*|0) TOTAL_BUDGET=4 ;;
esac
HALF_JOBS=$((TOTAL_BUDGET / 2))
if [ "${HALF_JOBS}" -lt 1 ]; then
	HALF_JOBS=1
fi

printf '==> Repro Build A & B (parallel, 2x%s jobs, distinct dir depths and noisy envs)\n' "${HALF_JOBS}"
(
	cd "${SRC_A}"
	TZ="Asia/Tokyo" \
	LANG="C" \
	USER="repro-alpha" \
	TMPDIR="${BASE_TMP}/tmp-a" \
	TEMZUNARI_JOBS="${HALF_JOBS}" \
	TEMZUNARI_NO_CACHE="1" \
	BUILD_NOISE="build-alpha-1" \
		sh -c 'umask 0022 && mkdir -p "$TMPDIR" && exec ./scripts/build-release.sh "$@"' _ \
			--version "${VERSION}" \
			--bootstrap "${BOOTSTRAP_BIN}" \
			${ORIGIN_FLAG:+--bootstrap-origin "${ORIGIN_FLAG}"} \
			--out-dir "${OUT_A}" \
			--commit "${COMMIT}" \
			--source-date-epoch "${EPOCH}"
) > "${BASE_TMP}/build-a.log" 2>&1 &
PID_A=$!

(
	cd "${SRC_B}"
	TZ="America/New_York" \
	LANG="C.UTF-8" \
	USER="repro-beta" \
	TMPDIR="${BASE_TMP}/tmp-b" \
	TEMZUNARI_JOBS="${HALF_JOBS}" \
	TEMZUNARI_NO_CACHE="1" \
	BUILD_NOISE="build-beta-2" \
		sh -c 'umask 0002 && mkdir -p "$TMPDIR" && exec ./scripts/build-release.sh "$@"' _ \
			--version "${VERSION}" \
			--bootstrap "${BOOTSTRAP_BIN}" \
			${ORIGIN_FLAG:+--bootstrap-origin "${ORIGIN_FLAG}"} \
			--out-dir "${OUT_B}" \
			--commit "${COMMIT}" \
			--source-date-epoch "${EPOCH}"
) > "${BASE_TMP}/build-b.log" 2>&1 &
PID_B=$!

RC_A=0
RC_B=0
wait "${PID_A}" || RC_A=$?
wait "${PID_B}" || RC_B=$?
printf '%s\n' '--- Build A log ---'
cat "${BASE_TMP}/build-a.log"
printf '%s\n' '--- Build B log ---'
cat "${BASE_TMP}/build-b.log"
if [ "${RC_A}" -ne 0 ] || [ "${RC_B}" -ne 0 ]; then
	printf 'ERROR: repro build failed (A=%s, B=%s)\n' "${RC_A}" "${RC_B}" >&2
	exit 1
fi

if ! diff -u "${OUT_A}/SHA256SUMS" "${OUT_B}/SHA256SUMS"; then
	printf 'ERROR: SHA256SUMS mismatch between Build A and Build B!\n' >&2
	exit 1
fi

EXT_A="${BASE_TMP}/ext-a"
EXT_B="${BASE_TMP}/ext-b"
mkdir -p "${EXT_A}" "${EXT_B}"
PKG_NAME="temzunari-${VERSION}-linux-x86_64"
zstd -d -q -c "${OUT_A}/${PKG_NAME}.tar.zst" | tar -xf - -C "${EXT_A}"
zstd -d -q -c "${OUT_B}/${PKG_NAME}.tar.zst" | tar -xf - -C "${EXT_B}"

for bin in temzunari temzunari-lsp; do
	HASH_A="$(sha256sum "${EXT_A}/${PKG_NAME}/bin/${bin}" | awk '{print $1}')"
	HASH_B="$(sha256sum "${EXT_B}/${PKG_NAME}/bin/${bin}" | awk '{print $1}')"
	if [ "${HASH_A}" != "${HASH_B}" ]; then
		printf 'ERROR: binary %s mismatch: A=%s B=%s\n' "${bin}" "${HASH_A}" "${HASH_B}" >&2
		exit 1
	fi
	printf '  [OK] %s bit-for-bit identical: %s\n' "${bin}" "${HASH_A}"
done

if [ ! -f "${EXT_A}/${PKG_NAME}/lib/std/core.tmznr" ] || [ ! -f "${EXT_A}/${PKG_NAME}/lib/std/syscall_x86_64.s" ]; then
	printf 'ERROR: release archive missing bundled lib/std sysroot files!\n' >&2
	exit 1
fi
printf '  [OK] lib/std sysroot bundled identically in release archives\n'

if [ "$(uname -s)" = "Linux" ] && [ "$(uname -m)" = "x86_64" ]; then
	VER_A="$("${EXT_A}/${PKG_NAME}/bin/temzunari" version --json)"
	VER_B="$("${EXT_B}/${PKG_NAME}/bin/temzunari" version --json)"
	if [ "${VER_A}" != "${VER_B}" ]; then
		printf 'ERROR: version --json mismatch between Build A and Build B!\n' >&2
		exit 1
	fi
	printf '  [OK] version --json identical: %s\n' "${VER_A}"

	STANDALONE_DIR="${BASE_TMP}/standalone-sysroot-check"
	mkdir -p "${STANDALONE_DIR}"
	printf 'import std.io;\nfunction main(): Int32 { _ = io.write_all_checked(to: io.stdout(), data: "sysroot-ok\\n"); return 0i32; }\n' > "${STANDALONE_DIR}/app.tmznr"
	STANDALONE_OUT="$(
		cd "${STANDALONE_DIR}"
		unset TEMZUNARI_STD_DIR || true
		"${EXT_A}/${PKG_NAME}/bin/temzunari" compile "${STANDALONE_DIR}/app.tmznr" -o "${STANDALONE_DIR}/app" --mode=release-safe --jobs=1
		"${STANDALONE_DIR}/app"
	)"
	if [ "${STANDALONE_OUT}" != "sysroot-ok" ]; then
		printf 'ERROR: standalone sysroot compile/run failed: got %s\n' "${STANDALONE_OUT}" >&2
		exit 1
	fi
	printf '  [OK] standalone tarball ../lib/std sysroot compile & run verified\n'
fi

if [ -n "${OUT_DIR}" ]; then
	mkdir -p "${OUT_DIR}"
	cp -f "${OUT_A}"/* "${OUT_DIR}/"
	printf '==> Installed verified reproducible release artifacts to %s\n' "${OUT_DIR}"
fi

printf '==> SUCCESS: Bit-for-bit reproducibility verified!\n'
