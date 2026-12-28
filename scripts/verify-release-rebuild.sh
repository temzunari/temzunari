#!/bin/sh
# Independent clean-room release rebuilder & attestation generator for Temzunari.
# Designed to run on any external Linux x86-64 host or container outside GitHub Actions:
#   1. Downloads a published release (or reads --release-dir)
#   2. Verifies offline Minisign signature against keys/minisign/keyring.json (rejecting revoked keys)
#   3. Optionally verifies GitHub SLSA Build Level 2 provenance (`gh attestation verify`)
#   4. Verifies SHA256SUMS across binary, source, and SPDX SBOM artifacts
#   5. Extracts ONLY the clean source tarball (`temzunari-<ver>-src.tar.zst`) into a randomized
#      nested clean-room directory (no git checkout trusted or required)
#   6. Fetches & verifies the pinned N-1 stage0 seed and runs a full 3-stage fixed-point rebuild
#   7. Verifies bit-for-bit SHA-256 equality of SHA256SUMS and extracted binaries
#   8. Emits a JSON rebuild attestation (and optionally signs it with an independent Minisign key)
set -eu
umask 0022

VERSION=""
REPO="temzunari/temzunari"
RELEASE_DIR=""
BOOTSTRAP_BIN="${TEMZUNARI_BOOTSTRAP:-}"
SKIP_MINISIGN="0"
VERIFY_SLSA="0"
ATTESTATION_OUT=""
SIGN_MINISIGN_KEY=""

usage() {
	cat <<'EOF'
Usage: scripts/verify-release-rebuild.sh --version <X.Y.Z> [options]

Options:
  --version <ver>            Release version to verify & rebuild (required, leading 'v' stripped)
  --repo <owner/repo>        GitHub repository (default: temzunari/temzunari)
  --release-dir <dir>        Verify local release artifacts in <dir> instead of downloading from GitHub
  --bootstrap <path>         Pre-verified stage0 temzunari binary (default: verified fetch via bootstrap.lock)
  --skip-minisign            Skip SHA256SUMS.minisig check (only for pre-signature draft / local dry-run testing)
  --verify-slsa              Require `gh attestation verify` against `.github/workflows/_build-release.yml`
  --attestation-out <file>   Write machine-readable JSON rebuild attestation to <file>
  --sign-minisign-key <key>  Sign `--attestation-out` with an independent rebuilder Minisign secret key (`-H`)
  -h, --help                 Show this help
EOF
}

while [ "$#" -gt 0 ]; do
	case "$1" in
		--version)
			VERSION="${2:-}"
			shift 2
			;;
		--repo)
			REPO="${2:-}"
			shift 2
			;;
		--release-dir)
			RELEASE_DIR="${2:-}"
			shift 2
			;;
		--bootstrap)
			BOOTSTRAP_BIN="${2:-}"
			shift 2
			;;
		--skip-minisign)
			SKIP_MINISIGN="1"
			shift
			;;
		--verify-slsa)
			VERIFY_SLSA="1"
			shift
			;;
		--attestation-out)
			ATTESTATION_OUT="${2:-}"
			shift 2
			;;
		--sign-minisign-key)
			SIGN_MINISIGN_KEY="${2:-}"
			shift 2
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
case "${VERSION}" in
	*[!0-9A-Za-z.-]*)
		printf 'error: invalid version %s\n' "${VERSION}" >&2
		exit 2
		;;
esac

for cmd in sha256sum tar zstd python3; do
	if ! command -v "${cmd}" >/dev/null 2>&1; then
		printf 'error: required command not found: %s\n' "${cmd}" >&2
		exit 1
	fi
done

SCRIPT_DIR="$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)"
DEFAULT_KEYRING="${SCRIPT_DIR}/../keys/minisign/keyring.json"

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/tmz-ext-rebuild-XXXXXX")"
trap 'rm -rf "${WORK_DIR}"' EXIT INT TERM

OFFICIAL_DIR="${WORK_DIR}/official"
mkdir -p "${OFFICIAL_DIR}"

PKG_NAME="temzunari-${VERSION}-linux-x86_64"
BIN_TAR="${PKG_NAME}.tar.zst"
SRC_TAR="temzunari-${VERSION}-src.tar.zst"
SBOM_JSON="temzunari-${VERSION}-sbom.spdx.json"

if [ -n "${RELEASE_DIR}" ]; then
	printf '==> [1/5] Loading release artifacts from %s\n' "${RELEASE_DIR}"
	for f in SHA256SUMS "${BIN_TAR}" "${SRC_TAR}" "${SBOM_JSON}"; do
		if [ ! -f "${RELEASE_DIR}/${f}" ]; then
			printf 'error: missing %s in %s\n' "${f}" "${RELEASE_DIR}" >&2
			exit 1
		fi
		cp "${RELEASE_DIR}/${f}" "${OFFICIAL_DIR}/${f}"
	done
	if [ -f "${RELEASE_DIR}/SHA256SUMS.minisig" ]; then
		cp "${RELEASE_DIR}/SHA256SUMS.minisig" "${OFFICIAL_DIR}/SHA256SUMS.minisig"
	fi
else
	if ! command -v curl >/dev/null 2>&1; then
		printf 'error: curl is required to download release artifacts\n' >&2
		exit 1
	fi
	BASE_URL="https://github.com/${REPO}/releases/download/v${VERSION}"
	printf '==> [1/5] Downloading official v%s artifacts from %s\n' "${VERSION}" "${BASE_URL}"
	for f in SHA256SUMS "${BIN_TAR}" "${SRC_TAR}" "${SBOM_JSON}"; do
		curl -fsSL "${BASE_URL}/${f}" -o "${OFFICIAL_DIR}/${f}"
	done
	if [ "${SKIP_MINISIGN}" = "0" ]; then
		curl -fsSL "${BASE_URL}/SHA256SUMS.minisig" -o "${OFFICIAL_DIR}/SHA256SUMS.minisig"
	fi
fi

printf '==> [2/5] Verifying cryptographic signatures, provenance, and SHA256SUMS\n'
(
	cd "${OFFICIAL_DIR}"
	sha256sum -c SHA256SUMS
)

# Extract clean source archive into an isolated deep directory so we can also read keyring.json if run standalone.
CLEAN_TREE="${WORK_DIR}/cleanroom/independent/nested/extract"
mkdir -p "${CLEAN_TREE}"
zstd -d -q -c "${OFFICIAL_DIR}/${SRC_TAR}" | tar -xf - -C "${CLEAN_TREE}"
EXTRACTED_SRC="${CLEAN_TREE}/temzunari-${VERSION}-src"
if [ ! -d "${EXTRACTED_SRC}" ]; then
	printf 'error: source archive did not unpack temzunari-%s-src\n' "${VERSION}" >&2
	exit 1
fi

KEYRING_PATH="${DEFAULT_KEYRING}"
if [ ! -f "${KEYRING_PATH}" ] && [ -f "${EXTRACTED_SRC}/keys/minisign/keyring.json" ]; then
	KEYRING_PATH="${EXTRACTED_SRC}/keys/minisign/keyring.json"
fi

if [ "${SKIP_MINISIGN}" = "0" ]; then
	if ! command -v minisign >/dev/null 2>&1; then
		printf 'error: minisign is required (or pass --skip-minisign for local dry-runs)\n' >&2
		exit 1
	fi
	if [ ! -f "${OFFICIAL_DIR}/SHA256SUMS.minisig" ]; then
		printf 'error: SHA256SUMS.minisig is missing (pass --skip-minisign for unsigned draft artifacts)\n' >&2
		exit 1
	fi
	python3 - "${KEYRING_PATH}" "${OFFICIAL_DIR}/SHA256SUMS" "${OFFICIAL_DIR}/SHA256SUMS.minisig" <<'PY'
import json, subprocess, sys
keyring_path, sums_path, sig_path = sys.argv[1], sys.argv[2], sys.argv[3]
data = json.load(open(keyring_path, "r", encoding="utf-8"))
verified = None
for entry in data.get("keys", []):
    pub = entry.get("public_key", "").strip()
    status = entry.get("status", "").strip()
    kid = entry.get("key_id", "")
    if not pub:
        continue
    r = subprocess.run(["minisign", "-Vm", sums_path, "-H", "-P", pub, "-x", sig_path], capture_output=True, text=True)
    if r.returncode == 0:
        if status == "revoked":
            sys.stderr.write(f"error: release signed by REVOKED key {kid}\n")
            sys.exit(1)
        if status in ("active", "retired"):
            verified = f"{kid} ({status})"
            break
if not verified:
    sys.stderr.write("error: Minisign verification failed against keyring.json\n")
    sys.exit(1)
print(f"  [OK] Offline Minisign signature verified ({verified})")
PY
else
	printf '  [SKIP] Minisign signature check skipped (--skip-minisign)\n'
fi

if [ "${VERIFY_SLSA}" = "1" ]; then
	if ! command -v gh >/dev/null 2>&1; then
		printf 'error: --verify-slsa requires GitHub CLI (`gh`)\n' >&2
		exit 1
	fi
	gh attestation verify "${OFFICIAL_DIR}/${BIN_TAR}" \
		-R "${REPO}" \
		--signer-workflow "${REPO}/.github/workflows/_build-release.yml"
	gh attestation verify "${OFFICIAL_DIR}/SHA256SUMS" \
		-R "${REPO}" \
		--signer-workflow "${REPO}/.github/workflows/_build-release.yml"
	printf '  [OK] GitHub SLSA Build Level 2 provenance verified\n'
fi

# Parse commit, stage, origin, and SOURCE_DATE_EPOCH directly from the official SPDX SBOM
# so clean-room rebuilding from the source tarball requires zero `.git` metadata.
META_LINE="$(python3 - "${OFFICIAL_DIR}/${SBOM_JSON}" <<'PY'
import datetime, json, re, sys
sbom = json.load(open(sys.argv[1], "r", encoding="utf-8"))
created = sbom["creationInfo"]["created"]
dt = datetime.datetime.strptime(created, "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=datetime.timezone.utc)
epoch = int(dt.timestamp())
comment = ""
for p in sbom.get("packages", []):
    if p.get("SPDXID") == "SPDXRef-Package-temzunari-bin":
        comment = p.get("comment", "")
        break
m_commit = re.search(r"commit=([0-9a-fA-F]{7,64})", comment)
m_stage = re.search(r"stage=([0-9A-Za-z._-]+)", comment)
m_origin = re.search(r"origin=([0-9A-Za-z._:-]+)", comment)
if not m_commit:
    sys.stderr.write(f"error: could not extract commit SHA from SBOM comment: {comment!r}\n")
    sys.exit(1)
print(f"{m_commit.group(1)} {epoch} {m_stage.group(1) if m_stage else 'stage3-fixedpoint'} {m_origin.group(1) if m_origin else 'selfhost'}")
PY
)"
COMMIT_SHA="$(printf '%s' "${META_LINE}" | awk '{print $1}')"
EPOCH_SEC="$(printf '%s' "${META_LINE}" | awk '{print $2}')"
STAGE_TAG="$(printf '%s' "${META_LINE}" | awk '{print $3}')"
ORIGIN_TAG="$(printf '%s' "${META_LINE}" | awk '{print $4}')"

printf '==> [3/5] Resolving verified stage0 bootstrap seed (commit=%s, epoch=%s)\n' "${COMMIT_SHA}" "${EPOCH_SEC}"
if [ -z "${BOOTSTRAP_BIN}" ]; then
	MINISIGN_ARG=""
	if command -v minisign >/dev/null 2>&1; then
		MINISIGN_ARG="--require-minisign"
	fi
	BOOTSTRAP_BIN="$("${EXTRACTED_SRC}/scripts/fetch-bootstrap.sh" ${MINISIGN_ARG})"
fi
if [ ! -x "${BOOTSTRAP_BIN}" ]; then
	printf 'error: stage0 bootstrap binary is not executable: %s\n' "${BOOTSTRAP_BIN}" >&2
	exit 1
fi
SEED_SHA="$(sha256sum "${BOOTSTRAP_BIN}" | awk '{print $1}')"

printf '==> [4/5] Running clean-room 3-stage rebuild under perturbed environment\n'
REBUILD_OUT="${WORK_DIR}/rebuilt-dist"
REBUILD_TMP="${WORK_DIR}/perturbed-tmp"
mkdir -p "${REBUILD_OUT}" "${REBUILD_TMP}"
(
	cd "${EXTRACTED_SRC}"
	TZ="Pacific/Auckland" \
	LANG="C.UTF-8" \
	USER="independent-rebuilder" \
	TMPDIR="${REBUILD_TMP}" \
	TEMZUNARI_NO_CACHE="1" \
	BUILD_NOISE="external-cleanroom-rebuild" \
		sh -c 'umask 0007 && exec ./scripts/build-release.sh "$@"' _ \
			--version "${VERSION}" \
			--src-dir "${EXTRACTED_SRC}" \
			--bootstrap "${BOOTSTRAP_BIN}" \
			--bootstrap-origin "${ORIGIN_TAG}" \
			--stage "${STAGE_TAG}" \
			--commit "${COMMIT_SHA}" \
			--source-date-epoch "${EPOCH_SEC}" \
			--out-dir "${REBUILD_OUT}"
)

printf '==> [5/5] Comparing clean-room rebuild against official release bit-for-bit\n'
if ! diff -u "${OFFICIAL_DIR}/SHA256SUMS" "${REBUILD_OUT}/SHA256SUMS"; then
	printf 'ERROR: Clean-room rebuild SHA256SUMS did NOT match official release!\n' >&2
	exit 1
fi

EXT_OFF="${WORK_DIR}/ext-official"
EXT_REB="${WORK_DIR}/ext-rebuilt"
mkdir -p "${EXT_OFF}" "${EXT_REB}"
zstd -d -q -c "${OFFICIAL_DIR}/${BIN_TAR}" | tar -xf - -C "${EXT_OFF}"
zstd -d -q -c "${REBUILD_OUT}/${BIN_TAR}" | tar -xf - -C "${EXT_REB}"

CLI_SHA="$(sha256sum "${EXT_REB}/${PKG_NAME}/bin/temzunari" | awk '{print $1}')"
LSP_SHA="$(sha256sum "${EXT_REB}/${PKG_NAME}/bin/temzunari-lsp" | awk '{print $1}')"
OFF_CLI_SHA="$(sha256sum "${EXT_OFF}/${PKG_NAME}/bin/temzunari" | awk '{print $1}')"
OFF_LSP_SHA="$(sha256sum "${EXT_OFF}/${PKG_NAME}/bin/temzunari-lsp" | awk '{print $1}')"
if [ "${CLI_SHA}" != "${OFF_CLI_SHA}" ] || [ "${LSP_SHA}" != "${OFF_LSP_SHA}" ]; then
	printf 'ERROR: Extracted binary SHA-256 mismatch despite archive check!\n' >&2
	exit 1
fi
printf '  [OK] temzunari bit-for-bit identical:     %s\n' "${CLI_SHA}"
printf '  [OK] temzunari-lsp bit-for-bit identical: %s\n' "${LSP_SHA}"

if [ -n "${ATTESTATION_OUT}" ]; then
	mkdir -p "$(dirname -- "${ATTESTATION_OUT}")"
	python3 - "${ATTESTATION_OUT}" "${VERSION}" "${REPO}" "${COMMIT_SHA}" "${EPOCH_SEC}" "${SEED_SHA}" "${CLI_SHA}" "${LSP_SHA}" "${REBUILD_OUT}/SHA256SUMS" <<'PY'
import datetime, hashlib, json, platform, sys
out_p, ver, repo, commit, epoch, seed_sha, cli_sha, lsp_sha, sums_p = sys.argv[1:10]
sums_bytes = open(sums_p, "rb").read()
sums_sha = hashlib.sha256(sums_bytes).hexdigest()
artifacts = {}
for line in sums_bytes.decode("utf-8").splitlines():
    parts = line.strip().split()
    if len(parts) == 2:
        artifacts[parts[1].lstrip("*")] = parts[0]
doc = {
    "schema_version": 1,
    "predicate_type": "https://temzunari.dev/attestations/independent-rebuild/v1",
    "repository": repo,
    "version": ver,
    "commit": commit,
    "source_date_epoch": int(epoch),
    "bootstrap_seed_sha256": seed_sha,
    "sha256sums_sha256": sums_sha,
    "artifacts": artifacts,
    "binaries": {
        "temzunari": cli_sha,
        "temzunari-lsp": lsp_sha,
    },
    "rebuilder_environment": {
        "os": platform.system(),
        "arch": platform.machine(),
        "kernel_release": platform.release(),
    },
    "verified_at": datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
}
with open(out_p, "w", encoding="utf-8") as fh:
    json.dump(doc, fh, indent=2, sort_keys=True)
    fh.write("\n")
PY
	printf '  [OK] Wrote independent rebuild attestation to %s\n' "${ATTESTATION_OUT}"
	if [ -n "${SIGN_MINISIGN_KEY}" ]; then
		if ! command -v minisign >/dev/null 2>&1; then
			printf 'error: --sign-minisign-key requires minisign\n' >&2
			exit 1
		fi
		minisign -Sm "${ATTESTATION_OUT}" -H -s "${SIGN_MINISIGN_KEY}"
		printf '  [OK] Signed rebuild attestation (%s.minisig)\n' "${ATTESTATION_OUT}"
	fi
fi

printf '==> SUCCESS: Official release v%s independently reproduced bit-for-bit!\n' "${VERSION}"
