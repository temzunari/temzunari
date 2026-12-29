#!/bin/sh
# Zero-Trust pinned stage0 bootstrap seed fetcher and verifier for Temzunari.
# Verifies:
#   1. Pinned archive SHA-256 against bootstrap.lock (prevents TOFU / origin tampering)
#   2. Offline Minisign signature against non-revoked keys in keys/minisign/keyring.json
#   3. Optional GitHub SLSA Build provenance (--verify-attestation)
#   4. Pinned extracted compiler binary SHA-256 against bootstrap.lock
# Prints the verified executable path to stdout.
set -eu

SCRIPT_DIR="$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)"
REPO_ROOT="$(CDPATH='' cd -- "${SCRIPT_DIR}/.." && pwd)"

LOCK_FILE="${REPO_ROOT}/bootstrap.lock"
KEYRING_FILE="${REPO_ROOT}/keys/minisign/keyring.json"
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
BOOTSTRAP_ARCH="$(read_lock_val BOOTSTRAP_ARCH)"
BOOTSTRAP_URL="$(read_lock_val BOOTSTRAP_URL)"
BOOTSTRAP_SUMS_URL="$(read_lock_val BOOTSTRAP_SUMS_URL)"
BOOTSTRAP_MINISIG_URL="$(read_lock_val BOOTSTRAP_MINISIG_URL)"
BOOTSTRAP_ARCHIVE_SHA256="$(read_lock_val BOOTSTRAP_ARCHIVE_SHA256)"
BOOTSTRAP_BIN_SHA256="$(read_lock_val BOOTSTRAP_BIN_SHA256)"

for req in BOOTSTRAP_VERSION BOOTSTRAP_ARCH BOOTSTRAP_URL BOOTSTRAP_SUMS_URL BOOTSTRAP_MINISIG_URL BOOTSTRAP_ARCHIVE_SHA256 BOOTSTRAP_BIN_SHA256; do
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
DEST_DIR="${CACHE_DIR}/${BOOTSTRAP_VERSION}-${BOOTSTRAP_ARCH}"
DEST_BIN="${DEST_DIR}/bin/temzunari"

if [ -x "${DEST_BIN}" ]; then
	GOT_BIN_SHA="$(sha256sum "${DEST_BIN}" | awk '{print $1}')"
	if [ "${GOT_BIN_SHA}" = "${BOOTSTRAP_BIN_SHA256}" ]; then
		log "==> [bootstrap] Using verified cached stage0 seed (${BOOTSTRAP_VERSION}): ${DEST_BIN}"
		printf '%s\n' "${DEST_BIN}"
		exit 0
	fi
	log "==> [bootstrap] Cached seed checksum mismatch; re-fetching verified seed"
	rm -rf "${DEST_DIR}"
fi

for cmd in curl sha256sum tar zstd python3; do
	if ! command -v "${cmd}" >/dev/null 2>&1; then
		printf 'error: required command not found: %s\n' "${cmd}" >&2
		exit 1
	fi
done

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/temzunari-seed-XXXXXX")"
trap 'rm -rf "${WORK_DIR}"' EXIT INT TERM

log "==> [bootstrap] Fetching pinned stage0 seed v${BOOTSTRAP_VERSION} (${BOOTSTRAP_ARCH})"
curl -fsSL "${BOOTSTRAP_URL}" -o "${WORK_DIR}/${ARCHIVE_NAME}"
curl -fsSL "${BOOTSTRAP_SUMS_URL}" -o "${WORK_DIR}/SHA256SUMS"
curl -fsSL "${BOOTSTRAP_MINISIG_URL}" -o "${WORK_DIR}/SHA256SUMS.minisig"

# 1. Verify pinned archive SHA-256 against bootstrap.lock.
GOT_ARCHIVE_SHA="$(sha256sum "${WORK_DIR}/${ARCHIVE_NAME}" | awk '{print $1}')"
if [ "${GOT_ARCHIVE_SHA}" != "${BOOTSTRAP_ARCHIVE_SHA256}" ]; then
	printf 'error: bootstrap archive SHA-256 mismatch!\n  expected: %s\n  actual:   %s\n' \
		"${BOOTSTRAP_ARCHIVE_SHA256}" "${GOT_ARCHIVE_SHA}" >&2
	exit 1
fi
log "  [OK] Archive SHA-256 matches bootstrap.lock"

# 2. Verify SHA256SUMS entry agrees with pinned archive digest.
SUMS_ENTRY="$(grep -F "  ${ARCHIVE_NAME}" "${WORK_DIR}/SHA256SUMS" | awk '{print $1}' | head -n 1 || true)"
if [ "${SUMS_ENTRY}" != "${BOOTSTRAP_ARCHIVE_SHA256}" ]; then
	printf 'error: SHA256SUMS entry for %s does not match bootstrap.lock\n' "${ARCHIVE_NAME}" >&2
	exit 1
fi

# 3. Verify offline Minisign signature against non-revoked keys in keys/minisign/keyring.json.
if command -v minisign >/dev/null 2>&1; then
	if [ ! -f "${KEYRING_FILE}" ]; then
		printf 'error: public keyring not found: %s\n' "${KEYRING_FILE}" >&2
		exit 1
	fi
	python3 - "${KEYRING_FILE}" "${WORK_DIR}/SHA256SUMS" "${WORK_DIR}/SHA256SUMS.minisig" <<'PY'
import json, subprocess, sys

keyring_path, sums_path, sig_path = sys.argv[1], sys.argv[2], sys.argv[3]
with open(keyring_path, "r", encoding="utf-8") as fh:
    data = json.load(fh)

keys = data.get("keys", [])
revoked_matched = False
verified_key = None

for entry in keys:
    pub = entry.get("public_key", "").strip()
    status = entry.get("status", "").strip()
    key_id = entry.get("key_id", "")
    if not pub:
        continue
    r = subprocess.run(
        ["minisign", "-Vm", sums_path, "-H", "-P", pub, "-x", sig_path],
        capture_output=True,
        text=True,
    )
    if r.returncode == 0:
        if status == "revoked":
            revoked_matched = True
            sys.stderr.write(f"error: bootstrap seed signed by REVOKED key {key_id}\n")
            sys.exit(1)
        if status in ("active", "retired"):
            verified_key = f"{key_id} ({status})"
            break

if not verified_key:
    sys.stderr.write("error: offline Minisign signature verification failed against keyring.json\n")
    sys.exit(1)

sys.stderr.write(f"  [OK] Offline Minisign signature verified by key {verified_key}\n")
PY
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
	gh attestation verify "${WORK_DIR}/${ARCHIVE_NAME}" \
		-R temzunari/temzunari \
		--signer-workflow temzunari/temzunari/.github/workflows/_build-release.yml >&2
	log "  [OK] GitHub SLSA Build provenance verified"
fi

# 5. Extract and verify extracted binary SHA-256 against bootstrap.lock.
zstd -d -q -c "${WORK_DIR}/${ARCHIVE_NAME}" | tar -xf - -C "${WORK_DIR}"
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
rm -rf "${STAGE_DEST}" "${DEST_DIR}"
mkdir -p "${STAGE_DEST}/bin"
cp "${EXTRACTED_BIN}" "${STAGE_DEST}/bin/temzunari"
chmod 0755 "${STAGE_DEST}/bin/temzunari"
if [ -d "${WORK_DIR}/${PKG_DIR}/lib" ]; then
	cp -a "${WORK_DIR}/${PKG_DIR}/lib" "${STAGE_DEST}/lib"
fi
mv "${STAGE_DEST}" "${DEST_DIR}"

printf '%s\n' "${DEST_BIN}"
