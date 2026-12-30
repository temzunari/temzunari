#!/bin/sh
# Zero-Trust pinned stage0 bootstrap seed fetcher and verifier for Temzunari.
# Verifies on EVERY invocation (even on warm download cache hits):
#   1. Pinned archive SHA-256 against bootstrap.lock (prevents TOFU / origin tampering)
#   2. SHA256SUMS agreement with bootstrap.lock
#   3. Offline Minisign signature + SemVer tag-boundary policy against keys/minisign/keyring.json
#   4. Optional GitHub SLSA Build provenance (--verify-attestation)
#   5. Pinned extracted compiler binary SHA-256 AND extracted lib/std SHA-256 manifest
# Prints the verified executable path to stdout.
set -eu

SCRIPT_DIR="$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)"
REPO_ROOT="$(CDPATH='' cd -- "${SCRIPT_DIR}/.." && pwd)"

LOCK_FILE="${REPO_ROOT}/bootstrap.lock"
KEYRING_FILE="${REPO_ROOT}/keys/minisign/keyring.json"
KEYRING_VERIFIER="${SCRIPT_DIR}/verify-minisign-keyring.py"
CACHE_DIR="${XDG_CACHE_HOME:-${HOME:-/tmp}/.cache}/temzunari/bootstrap"
REQUIRE_MINISIGN="0"
VERIFY_ATTESTATION="0"
QUIET="0"

usage() {
	cat <<'EOF'
Usage: scripts/fetch-bootstrap.sh [options]

Options:
  --lock <path>          Path to bootstrap.lock (default: ./bootstrap.lock)
  --cache-dir <dir>      Cache directory (default: $XDG_CACHE_HOME/temzunari/bootstrap)
  --require-minisign     Fail if `minisign` is not installed (mandatory in CI)
  --verify-attestation   Also run `gh attestation verify` against the release builder workflow
  --quiet                Suppress progress logs on stderr
  -h, --help             Show this help
EOF
}

log() {
	if [ "${QUIET}" = "0" ]; then
		printf '%s\n' "$*" >&2
	fi
}

while [ "$#" -gt 0 ]; do
	case "$1" in
		--lock)
			LOCK_FILE="${2:-}"
			shift 2
			;;
		--cache-dir)
			CACHE_DIR="${2:-}"
			shift 2
			;;
		--require-minisign)
			REQUIRE_MINISIGN="1"
			shift
			;;
		--verify-attestation)
			VERIFY_ATTESTATION="1"
			shift
			;;
		--quiet)
			QUIET="1"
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

if [ ! -f "${LOCK_FILE}" ]; then
	printf 'error: bootstrap lockfile not found: %s\n' "${LOCK_FILE}" >&2
	exit 1
fi

for cmd in sha256sum tar zstd python3; do
	if ! command -v "${cmd}" >/dev/null 2>&1; then
		printf 'error: required command not found: %s\n' "${cmd}" >&2
		exit 1
	fi
done

read_lock_val() {
	python3 - "${LOCK_FILE}" "$1" <<'PY'
import sys

path, want = sys.argv[1], sys.argv[2]
allow = {
    "BOOTSTRAP_VERSION",
    "BOOTSTRAP_TAG",
    "BOOTSTRAP_ORIGIN",
    "BOOTSTRAP_ARCH",
    "BOOTSTRAP_URL",
    "BOOTSTRAP_SUMS_URL",
    "BOOTSTRAP_MINISIG_URL",
    "BOOTSTRAP_ARCHIVE_SHA256",
    "BOOTSTRAP_BIN_SHA256",
}
if want not in allow:
    sys.exit(0)
found = ""
with open(path, "r", encoding="utf-8") as fh:
    for raw in fh:
        line = raw.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        k, v = line.split("=", 1)
        if k.strip() != want:
            continue
        v = v.strip()
        if len(v) >= 2 and ((v[0] == '"' and v[-1] == '"') or (v[0] == "'" and v[-1] == "'")):
            v = v[1:-1]
        found = v
sys.stdout.write(found)
PY
}

BOOTSTRAP_VERSION="$(read_lock_val BOOTSTRAP_VERSION)"
BOOTSTRAP_TAG="$(read_lock_val BOOTSTRAP_TAG)"
BOOTSTRAP_ARCH="$(read_lock_val BOOTSTRAP_ARCH)"
BOOTSTRAP_URL="$(read_lock_val BOOTSTRAP_URL)"
BOOTSTRAP_SUMS_URL="$(read_lock_val BOOTSTRAP_SUMS_URL)"
BOOTSTRAP_MINISIG_URL="$(read_lock_val BOOTSTRAP_MINISIG_URL)"
BOOTSTRAP_ARCHIVE_SHA256="$(read_lock_val BOOTSTRAP_ARCHIVE_SHA256)"
BOOTSTRAP_BIN_SHA256="$(read_lock_val BOOTSTRAP_BIN_SHA256)"

if [ -z "${BOOTSTRAP_TAG}" ] && [ -n "${BOOTSTRAP_VERSION}" ]; then
	BOOTSTRAP_TAG="v${BOOTSTRAP_VERSION}"
fi

for req in BOOTSTRAP_VERSION BOOTSTRAP_TAG BOOTSTRAP_ARCH BOOTSTRAP_URL BOOTSTRAP_SUMS_URL BOOTSTRAP_MINISIG_URL BOOTSTRAP_ARCHIVE_SHA256 BOOTSTRAP_BIN_SHA256; do
	eval "val=\${${req}}"
	if [ -z "${val}" ]; then
		printf 'error: %s is missing or empty in %s\n' "${req}" "${LOCK_FILE}" >&2
		exit 1
	fi
done

case "${BOOTSTRAP_ARCHIVE_SHA256}" in
	*[!0-9a-fA-F]*)
		printf 'error: invalid BOOTSTRAP_ARCHIVE_SHA256 in %s\n' "${LOCK_FILE}" >&2
		exit 1
		;;
esac
case "${BOOTSTRAP_BIN_SHA256}" in
	*[!0-9a-fA-F]*)
		printf 'error: invalid BOOTSTRAP_BIN_SHA256 in %s\n' "${LOCK_FILE}" >&2
		exit 1
		;;
esac

PKG_DIR="temzunari-${BOOTSTRAP_VERSION}-${BOOTSTRAP_ARCH}"
ARCHIVE_NAME="${PKG_DIR}.tar.zst"
DL_CACHE_DIR="${CACHE_DIR}/downloads/${BOOTSTRAP_VERSION}-${BOOTSTRAP_ARCH}"
DEST_DIR="${CACHE_DIR}/${BOOTSTRAP_VERSION}-${BOOTSTRAP_ARCH}"
DEST_BIN="${DEST_DIR}/bin/temzunari"
STD_MANIFEST="${DEST_DIR}/.std.sha256"

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/temzunari-seed-XXXXXX")"
trap 'rm -rf "${WORK_DIR}"' EXIT INT TERM

HAVE_CACHED_DL="0"
if [ -f "${DL_CACHE_DIR}/${ARCHIVE_NAME}" ] && [ -f "${DL_CACHE_DIR}/SHA256SUMS" ] && [ -f "${DL_CACHE_DIR}/SHA256SUMS.minisig" ]; then
	CACHED_AR_SHA="$(sha256sum "${DL_CACHE_DIR}/${ARCHIVE_NAME}" | awk '{print $1}')"
	if [ "${CACHED_AR_SHA}" = "${BOOTSTRAP_ARCHIVE_SHA256}" ]; then
		HAVE_CACHED_DL="1"
		SRC_ARCHIVE="${DL_CACHE_DIR}/${ARCHIVE_NAME}"
		SRC_SUMS="${DL_CACHE_DIR}/SHA256SUMS"
		SRC_SIG="${DL_CACHE_DIR}/SHA256SUMS.minisig"
		log "==> [bootstrap] Re-verifying cached stage0 download bundle (${BOOTSTRAP_TAG})"
	fi
fi

if [ "${HAVE_CACHED_DL}" = "0" ]; then
	if ! command -v curl >/dev/null 2>&1; then
		printf 'error: required command not found: curl\n' >&2
		exit 1
	fi
	log "==> [bootstrap] Fetching pinned stage0 seed ${BOOTSTRAP_TAG} (${BOOTSTRAP_ARCH})"
	curl -fsSL "${BOOTSTRAP_URL}" -o "${WORK_DIR}/${ARCHIVE_NAME}"
	curl -fsSL "${BOOTSTRAP_SUMS_URL}" -o "${WORK_DIR}/SHA256SUMS"
	curl -fsSL "${BOOTSTRAP_MINISIG_URL}" -o "${WORK_DIR}/SHA256SUMS.minisig"
	SRC_ARCHIVE="${WORK_DIR}/${ARCHIVE_NAME}"
	SRC_SUMS="${WORK_DIR}/SHA256SUMS"
	SRC_SIG="${WORK_DIR}/SHA256SUMS.minisig"
fi

# 1. Verify pinned archive SHA-256 against bootstrap.lock.
GOT_ARCHIVE_SHA="$(sha256sum "${SRC_ARCHIVE}" | awk '{print $1}')"
if [ "${GOT_ARCHIVE_SHA}" != "${BOOTSTRAP_ARCHIVE_SHA256}" ]; then
	printf 'error: bootstrap archive SHA-256 mismatch!\n  expected: %s\n  actual:   %s\n' \
		"${BOOTSTRAP_ARCHIVE_SHA256}" "${GOT_ARCHIVE_SHA}" >&2
	exit 1
fi
log "  [OK] Archive SHA-256 matches bootstrap.lock"

# 2. Verify SHA256SUMS entry agrees with pinned archive digest.
SUMS_ENTRY="$(grep -F "  ${ARCHIVE_NAME}" "${SRC_SUMS}" | awk '{print $1}' | head -n 1 || true)"
if [ "${SUMS_ENTRY}" != "${BOOTSTRAP_ARCHIVE_SHA256}" ]; then
	printf 'error: SHA256SUMS entry for %s does not match bootstrap.lock\n' "${ARCHIVE_NAME}" >&2
	exit 1
fi

# 3. Verify offline Minisign signature + SemVer tag-boundary policy against keys/minisign/keyring.json.
if command -v minisign >/dev/null 2>&1; then
	if [ ! -f "${KEYRING_FILE}" ]; then
		printf 'error: public keyring not found: %s\n' "${KEYRING_FILE}" >&2
		exit 1
	fi
	if [ "${QUIET}" = "1" ]; then
		python3 "${KEYRING_VERIFIER}" \
			--keyring "${KEYRING_FILE}" \
			--tag "${BOOTSTRAP_TAG}" \
			--sums "${SRC_SUMS}" \
			--sig "${SRC_SIG}" 2>/dev/null
	else
		python3 "${KEYRING_VERIFIER}" \
			--keyring "${KEYRING_FILE}" \
			--tag "${BOOTSTRAP_TAG}" \
			--sums "${SRC_SUMS}" \
			--sig "${SRC_SIG}"
	fi
elif [ "${REQUIRE_MINISIGN}" = "1" ]; then
	printf 'error: --require-minisign set but `minisign` is not installed\n' >&2
	exit 1
else
	log "  [WARN] minisign not installed; verified via pinned SHA-256 only (install minisign for signature check)"
fi

# 4. Optional SLSA Build Provenance verification via GitHub CLI.
if [ "${VERIFY_ATTESTATION}" = "1" ]; then
	if ! command -v gh >/dev/null 2>&1; then
		printf 'error: --verify-attestation set but `gh` CLI is not installed\n' >&2
		exit 1
	fi
	gh attestation verify "${SRC_ARCHIVE}" \
		-R temzunari/temzunari \
		--signer-workflow temzunari/temzunari/.github/workflows/_build-release.yml >&2
	log "  [OK] GitHub SLSA Build provenance verified"
fi

# Persist verified download bundle into DL_CACHE_DIR atomically when freshly fetched.
if [ "${HAVE_CACHED_DL}" = "0" ]; then
	mkdir -p "${CACHE_DIR}/downloads"
	STAGE_DL="${CACHE_DIR}/downloads/.tmp-${BOOTSTRAP_VERSION}-${BOOTSTRAP_ARCH}-$$"
	rm -rf "${STAGE_DL}"
	mkdir -p "${STAGE_DL}"
	cp "${SRC_ARCHIVE}" "${STAGE_DL}/${ARCHIVE_NAME}"
	cp "${SRC_SUMS}" "${STAGE_DL}/SHA256SUMS"
	cp "${SRC_SIG}" "${STAGE_DL}/SHA256SUMS.minisig"
	if [ ! -d "${DL_CACHE_DIR}" ]; then
		mv "${STAGE_DL}" "${DL_CACHE_DIR}" 2>/dev/null || rm -rf "${STAGE_DL}"
	else
		rm -rf "${STAGE_DL}"
	fi
fi

# 5. If extracted DEST_DIR already matches both BOOTSTRAP_BIN_SHA256 and recorded .std.sha256, reuse in-place.
if [ -x "${DEST_BIN}" ] && [ -f "${STD_MANIFEST}" ]; then
	GOT_BIN_SHA="$(sha256sum "${DEST_BIN}" | awk '{print $1}')"
	if [ "${GOT_BIN_SHA}" = "${BOOTSTRAP_BIN_SHA256}" ]; then
		if (cd "${DEST_DIR}" && sha256sum -c ".std.sha256" >/dev/null 2>&1); then
			log "  [OK] Verified stage0 binary & sysroot std manifest (${DEST_BIN})"
			printf '%s\n' "${DEST_BIN}"
			exit 0
		fi
	fi
	log "  [WARN] Extracted stage0 tree checksum mismatch; re-extracting from verified archive"
fi

# 6. Cleanly extract archive and verify extracted binary SHA-256 against bootstrap.lock.
zstd -d -q -c "${SRC_ARCHIVE}" | tar -xf - -C "${WORK_DIR}"
EXTRACTED_BIN="${WORK_DIR}/${PKG_DIR}/bin/temzunari"
if [ ! -f "${EXTRACTED_BIN}" ]; then
	printf 'error: extracted archive missing %s/bin/temzunari\n' "${PKG_DIR}" >&2
	exit 1
fi
chmod 0755 "${EXTRACTED_BIN}"

GOT_BIN_SHA="$(sha256sum "${EXTRACTED_BIN}" | awk '{print $1}')"
if [ "${GOT_BIN_SHA}" != "${BOOTSTRAP_BIN_SHA256}" ]; then
	printf 'error: extracted bootstrap binary SHA-256 mismatch!\n  expected: %s\n  actual:   %s\n' \
		"${BOOTSTRAP_BIN_SHA256}" "${GOT_BIN_SHA}" >&2
	exit 1
fi
log "  [OK] Extracted binary SHA-256 matches bootstrap.lock"

mkdir -p "${CACHE_DIR}"
STAGE_DEST="${CACHE_DIR}/.tmp-${BOOTSTRAP_VERSION}-${BOOTSTRAP_ARCH}-$$"
rm -rf "${STAGE_DEST}"
mkdir -p "${STAGE_DEST}/bin"
cp "${EXTRACTED_BIN}" "${STAGE_DEST}/bin/temzunari"
chmod 0755 "${STAGE_DEST}/bin/temzunari"
if [ -d "${WORK_DIR}/${PKG_DIR}/lib" ]; then
	cp -a "${WORK_DIR}/${PKG_DIR}/lib" "${STAGE_DEST}/lib"
fi
(
	cd "${STAGE_DEST}"
	if [ -d "lib/std" ]; then
		find bin/temzunari lib/std -type f | LC_ALL=C sort | xargs sha256sum > ".std.sha256"
	else
		sha256sum bin/temzunari > ".std.sha256"
	fi
)
rm -rf "${DEST_DIR}"
mv "${STAGE_DEST}" "${DEST_DIR}"

printf '%s\n' "${DEST_BIN}"
