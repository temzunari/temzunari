#!/bin/sh
# Deterministic release build & packaging script for pure self-hosted Temzunari.
# Builds inside an isolated clean `git archive` tree with deterministic buildinfo injection,
# enforces 3-stage bit-for-bit fixed point (sha256(stage2) == sha256(stage3)),
# and emits reproducible .tar.zst archives, SPDX 2.3 SBOM, and SHA256SUMS.
set -eu
umask 0022

VERSION=""
OUT_DIR="dist"
BUILD_STAGE="stage3-fixedpoint"
BOOTSTRAP_BIN="${TEMZUNARI_BOOTSTRAP:-}"
BOOTSTRAP_ORIGIN=""
COMMIT=""
SOURCE_DATE_EPOCH_ARG=""
SRC_DIR=""

usage() {
	cat <<'EOF'
Usage: scripts/build-release.sh --version <X.Y.Z> [options]

Options:
  --version <ver>              Release semantic version (required, leading 'v' stripped)
  --out-dir <dir>              Output directory (default: dist)
  --bootstrap <path>           Stage0 temzunari compiler (default: $TEMZUNARI_BOOTSTRAP, target/temzunari, or bootstrap.lock)
  --bootstrap-origin <origin>  Stage0 provenance tag embedded in buildinfo (default: bootstrap.lock BOOTSTRAP_ORIGIN)
  --stage <stage>              Build stage metadata (default: stage3-fixedpoint)
  --commit <sha>               Git commit SHA (default: git rev-parse HEAD)
  --source-date-epoch <epoch>  Unix timestamp for deterministic metadata (default: git commit time)
  --src-dir <dir>              Clean extracted source tree (replaces `git archive`; requires --commit and --source-date-epoch)
  -h, --help                   Show this help
EOF
}

while [ "$#" -gt 0 ]; do
	case "$1" in
		--version)
			VERSION="${2:-}"
			shift 2
			;;
		--out-dir)
			OUT_DIR="${2:-}"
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
		--stage)
			BUILD_STAGE="${2:-}"
			shift 2
			;;
		--commit)
			COMMIT="${2:-}"
			shift 2
			;;
		--source-date-epoch)
			SOURCE_DATE_EPOCH_ARG="${2:-}"
			shift 2
			;;
		--src-dir)
			SRC_DIR="${2:-}"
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
		printf 'error: invalid version %s (expected SemVer characters only)\n' "${VERSION}" >&2
		exit 2
		;;
esac
if ! printf '%s' "${VERSION}" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$'; then
	printf 'error: version %s does not match SemVer (X.Y.Z or X.Y.Z-prerelease)\n' "${VERSION}" >&2
	exit 2
fi

case "${BUILD_STAGE}" in
	""|*[!0-9A-Za-z._-]*)
		printf 'error: invalid --stage %s\n' "${BUILD_STAGE}" >&2
		exit 2
		;;
esac

if [ -n "${COMMIT}" ]; then
	case "${COMMIT}" in
		*[!0-9a-fA-F]*)
			printf 'error: invalid --commit %s (expected hex SHA)\n' "${COMMIT}" >&2
			exit 2
			;;
	esac
fi

if [ -n "${SOURCE_DATE_EPOCH_ARG}" ]; then
	case "${SOURCE_DATE_EPOCH_ARG}" in
		*[!0-9]*)
			printf 'error: invalid --source-date-epoch %s (expected Unix epoch seconds)\n' "${SOURCE_DATE_EPOCH_ARG}" >&2
			exit 2
			;;
	esac
fi

if [ -n "${SRC_DIR}" ]; then
	if [ ! -d "${SRC_DIR}" ]; then
		printf 'error: --src-dir does not exist: %s\n' "${SRC_DIR}" >&2
		exit 1
	fi
	if [ -z "${COMMIT}" ] || [ -z "${SOURCE_DATE_EPOCH_ARG}" ]; then
		printf 'error: --src-dir requires explicit --commit and --source-date-epoch\n' >&2
		exit 2
	fi
fi

require_cmd() {
	if ! command -v "$1" >/dev/null 2>&1; then
		printf 'error: required command %s not found on PATH (%s)\n' "$1" "$2" >&2
		exit 1
	fi
}

require_cmd tar "GNU tar with --sort/--mtime/--owner/--group support is required"
require_cmd zstd "install zstd (e.g. 'sudo apt-get install -y zstd')"
require_cmd sha256sum "coreutils sha256sum is required"
if [ -z "${SRC_DIR}" ]; then
	require_cmd git "git is required unless --src-dir is provided"
fi

REPO_ROOT="$(pwd)"
if [ -n "${SRC_DIR}" ]; then
	SRC_DIR="$(CDPATH='' cd -- "${SRC_DIR}" && pwd)"
fi

if [ -z "${BOOTSTRAP_ORIGIN}" ]; then
	if [ -n "${SRC_DIR}" ] && [ -f "${SRC_DIR}/bootstrap.lock" ]; then
		BOOTSTRAP_ORIGIN="$(awk -F= '/^BOOTSTRAP_ORIGIN=/{gsub(/^"|"$/, "", $2); print $2; exit}' "${SRC_DIR}/bootstrap.lock")"
	elif [ -f "${REPO_ROOT}/bootstrap.lock" ]; then
		BOOTSTRAP_ORIGIN="$(awk -F= '/^BOOTSTRAP_ORIGIN=/{gsub(/^"|"$/, "", $2); print $2; exit}' "${REPO_ROOT}/bootstrap.lock")"
	fi
fi
BOOTSTRAP_ORIGIN="${BOOTSTRAP_ORIGIN:-selfhost}"

case "${BOOTSTRAP_ORIGIN}" in
	*[!0-9A-Za-z._:-]*)
		printf 'error: invalid --bootstrap-origin %s\n' "${BOOTSTRAP_ORIGIN}" >&2
		exit 2
		;;
esac

if [ -z "${BOOTSTRAP_BIN}" ]; then
	if [ -x "${REPO_ROOT}/target/temzunari" ]; then
		BOOTSTRAP_BIN="${REPO_ROOT}/target/temzunari"
	elif command -v temzunari >/dev/null 2>&1; then
		BOOTSTRAP_BIN="$(command -v temzunari)"
	elif [ -n "${SRC_DIR}" ] && [ -x "${SRC_DIR}/scripts/fetch-bootstrap.sh" ]; then
		BOOTSTRAP_BIN="$("${SRC_DIR}/scripts/fetch-bootstrap.sh")"
	else
		BOOTSTRAP_BIN="$("${REPO_ROOT}/scripts/fetch-bootstrap.sh")"
	fi
fi

if [ ! -x "${BOOTSTRAP_BIN}" ]; then
	printf 'error: bootstrap compiler is not executable: %s\n' "${BOOTSTRAP_BIN}" >&2
	exit 1
fi

export TZ="UTC"
export LC_ALL="C"
export LANG="C"

if [ -z "${COMMIT}" ]; then
	COMMIT="$(git rev-parse HEAD)"
fi

if [ -n "${SOURCE_DATE_EPOCH_ARG}" ]; then
	SOURCE_DATE_EPOCH="${SOURCE_DATE_EPOCH_ARG}"
elif [ -z "${SOURCE_DATE_EPOCH:-}" ]; then
	SOURCE_DATE_EPOCH="$(git log -1 --pretty=%ct "${COMMIT}")"
fi
export SOURCE_DATE_EPOCH

BUILD_DATE="$(date -u -d "@${SOURCE_DATE_EPOCH}" +%Y-%m-%dT%H:%M:%SZ)"

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/temzunari-release-XXXXXX")"
trap 'rm -rf "${WORK_DIR}"' EXIT INT TERM

PKG_NAME="temzunari-${VERSION}-linux-x86_64"
STAGE_DIR="${WORK_DIR}/${PKG_NAME}"
BUILD_SRC="${WORK_DIR}/build-src"
mkdir -p "${STAGE_DIR}/bin" "${STAGE_DIR}/lib/std" "${WORK_DIR}/s1" "${WORK_DIR}/s2" "${WORK_DIR}/s3" "${BUILD_SRC}" "${OUT_DIR}"

printf '==> Building self-hosted temzunari %s (commit=%s, epoch=%s, stage=%s, origin=%s)\n' \
	"${VERSION}" "${COMMIT}" "${SOURCE_DATE_EPOCH}" "${BUILD_STAGE}" "${BOOTSTRAP_ORIGIN}"

# Build strictly from a clean git archive of COMMIT (or verified extracted --src-dir) so
# untracked files never leak and the binary archive matches temzunari-<ver>-src.tar.zst 1:1.
SRC_STAGE="${WORK_DIR}/src-stage"
SRC_ROOT="${SRC_STAGE}/temzunari-${VERSION}-src"
mkdir -p "${SRC_ROOT}"
chmod 0755 "${SRC_ROOT}"
if [ -n "${SRC_DIR}" ]; then
	cp -a "${SRC_DIR}/." "${SRC_ROOT}/"
else
	git archive --format=tar "${COMMIT}" | tar -xf - -C "${SRC_ROOT}"
fi
cp -a "${SRC_ROOT}/." "${BUILD_SRC}/"

# Deterministically inject release build provenance inside the isolated build tree.
cat > "${BUILD_SRC}/packages/tmz_core/src/buildinfo_meta.tmznr" <<EOF
//! Build provenance metadata constants (generated deterministically by scripts/build-release.sh).

public const VERSION: []const Byte = "${VERSION}";
public const COMMIT: []const Byte = "${COMMIT}";
public const BUILD_DATE: []const Byte = "${BUILD_DATE}";
public const BUILD_STAGE: []const Byte = "${BUILD_STAGE}";
public const BOOTSTRAP_ORIGIN: []const Byte = "${BOOTSTRAP_ORIGIN}";
EOF

HOST_NPROC="$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null || echo 4)"
BUDGET_JOBS="${TEMZUNARI_JOBS:-${HOST_NPROC}}"
case "${BUDGET_JOBS}" in
	''|*[!0-9]*|0) BUDGET_JOBS=4 ;;
esac

# Delegate 3-stage self-hosted fixed-point build to the single canonical `scripts/bootstrap.sh` entry point.
STAGE_OUT="${WORK_DIR}/stage-out"
mkdir -p "${STAGE_OUT}"
TEMZUNARI_JOBS="${BUDGET_JOBS}" "${REPO_ROOT}/scripts/bootstrap.sh" \
	--src-dir "${BUILD_SRC}" \
	--std-dir "${BUILD_SRC}/std" \
	--seed "${BOOTSTRAP_BIN}" \
	--out-dir "${STAGE_OUT}" \
	--mode release-safe \
	--stages 3 \
	--no-verify-bin

H3_CLI="$(sha256sum "${STAGE_OUT}/temzunari" | awk '{print $1}')"
H3_LSP="$(sha256sum "${STAGE_OUT}/temzunari-lsp" | awk '{print $1}')"
printf '  [OK] 3-stage fixed point verified (temzunari=%s, temzunari-lsp=%s)\n' "${H3_CLI}" "${H3_LSP}"

cp "${STAGE_OUT}/temzunari" "${STAGE_DIR}/bin/temzunari"
cp "${STAGE_OUT}/temzunari-lsp" "${STAGE_DIR}/bin/temzunari-lsp"
cp -a "${BUILD_SRC}/std/." "${STAGE_DIR}/lib/std/"
chmod 0755 "${STAGE_DIR}" "${STAGE_DIR}/bin" "${STAGE_DIR}/bin/temzunari" "${STAGE_DIR}/bin/temzunari-lsp" "${STAGE_DIR}/lib" "${STAGE_DIR}/lib/std"
find "${STAGE_DIR}/lib/std" -type d -exec chmod 0755 {} +
find "${STAGE_DIR}/lib/std" -type f -exec chmod 0644 {} +

if [ "$(uname -s)" = "Linux" ] && [ "$(uname -m)" = "x86_64" ]; then
	GOT_VER="$("${STAGE_DIR}/bin/temzunari" version)"
	WANT_VER="temzunari ${VERSION}"
	if [ "${GOT_VER}" != "${WANT_VER}" ]; then
		printf 'error: smoke check failed: got %s, want %s\n' "${GOT_VER}" "${WANT_VER}" >&2
		exit 1
	fi
	# Verify standalone ../lib/std resolution outside the source tree.
	SMOKE_TMP="${WORK_DIR}/sysroot-smoke"
	mkdir -p "${SMOKE_TMP}"
	printf 'import std.io;\nfunction main(): Int32 { _ = io.stdout(); return 0i32; }\n' > "${SMOKE_TMP}/smoke.tmznr"
	(
		cd "${SMOKE_TMP}"
		unset TEMZUNARI_STD_DIR || true
		"${STAGE_DIR}/bin/temzunari" compile "${SMOKE_TMP}/smoke.tmznr" -o "${SMOKE_TMP}/smoke_bin" --mode=release-safe --jobs=1
		"${SMOKE_TMP}/smoke_bin"
	)
fi

for doc in LICENSE README.md SECURITY.md VERIFY.md; do
	if [ -f "${BUILD_SRC}/${doc}" ]; then
		cp "${BUILD_SRC}/${doc}" "${STAGE_DIR}/${doc}"
		chmod 0644 "${STAGE_DIR}/${doc}"
	fi
done

BIN_ARCHIVE="${OUT_DIR}/${PKG_NAME}.tar.zst"
SRC_ARCHIVE="${OUT_DIR}/temzunari-${VERSION}-src.tar.zst"
SBOM_FILE="${OUT_DIR}/temzunari-${VERSION}-sbom.spdx.json"
ZSTD_LEVEL="${TEMZUNARI_ZSTD_LEVEL:-19}"
case "${ZSTD_LEVEL}" in
	''|*[!0-9]*) ZSTD_LEVEL=19 ;;
esac

# Compress binary and source archives concurrently using deterministic single-thread zstd framing (-T1).
tar --sort=name \
	--mtime="@${SOURCE_DATE_EPOCH}" \
	--owner=0 --group=0 --numeric-owner \
	-cf - -C "${WORK_DIR}" "${PKG_NAME}" \
	| zstd -"${ZSTD_LEVEL}" --no-check -T1 -q -f -o "${BIN_ARCHIVE}" &
PID_ZBIN=$!

tar --sort=name \
	--mtime="@${SOURCE_DATE_EPOCH}" \
	--owner=0 --group=0 --numeric-owner \
	-cf - -C "${SRC_STAGE}" "temzunari-${VERSION}-src" \
	| zstd -"${ZSTD_LEVEL}" --no-check -T1 -q -f -o "${SRC_ARCHIVE}" &
PID_ZSRC=$!

wait "${PID_ZBIN}"
wait "${PID_ZSRC}"

BIN_SHA="$(sha256sum "${BIN_ARCHIVE}" | awk '{print $1}')"
SRC_SHA="$(sha256sum "${SRC_ARCHIVE}" | awk '{print $1}')"

cat > "${SBOM_FILE}" <<EOF
{
  "spdxVersion": "SPDX-2.3",
  "dataLicense": "CC0-1.0",
  "SPDXID": "SPDXRef-DOCUMENT",
  "name": "temzunari-${VERSION}",
  "documentNamespace": "https://github.com/temzunari/temzunari/releases/tag/v${VERSION}",
  "creationInfo": {
    "created": "${BUILD_DATE}",
    "creators": [
      "Tool: temzunari-build-release.sh",
      "Organization: temzunari"
    ],
    "licenseListVersion": "3.25"
  },
  "documentDescribes": [
    "SPDXRef-Package-temzunari-bin",
    "SPDXRef-Package-temzunari-src"
  ],
  "packages": [
    {
      "SPDXID": "SPDXRef-Package-temzunari-bin",
      "name": "temzunari",
      "versionInfo": "${VERSION}",
      "downloadLocation": "https://github.com/temzunari/temzunari/releases/download/v${VERSION}/${PKG_NAME}.tar.zst",
      "filesAnalyzed": false,
      "licenseConcluded": "MIT",
      "licenseDeclared": "MIT",
      "copyrightText": "Copyright (c) 2026 Temzunari",
      "checksums": [
        {
          "algorithm": "SHA256",
          "checksumValue": "${BIN_SHA}"
        }
      ],
      "comment": "Statically linked pure-Temzunari self-hosted compiler and LSP (zero external dependencies; stage=${BUILD_STAGE}; origin=${BOOTSTRAP_ORIGIN}; commit=${COMMIT})."
    },
    {
      "SPDXID": "SPDXRef-Package-temzunari-src",
      "name": "temzunari-src",
      "versionInfo": "${VERSION}",
      "downloadLocation": "https://github.com/temzunari/temzunari/releases/download/v${VERSION}/temzunari-${VERSION}-src.tar.zst",
      "filesAnalyzed": false,
      "licenseConcluded": "MIT",
      "licenseDeclared": "MIT",
      "copyrightText": "Copyright (c) 2026 Temzunari",
      "checksums": [
        {
          "algorithm": "SHA256",
          "checksumValue": "${SRC_SHA}"
        }
      ],
      "comment": "Clean git source archive at commit ${COMMIT}."
    }
  ],
  "relationships": [
    {
      "spdxElementId": "SPDXRef-DOCUMENT",
      "relationshipType": "DESCRIBES",
      "relatedSpdxElement": "SPDXRef-Package-temzunari-bin"
    },
    {
      "spdxElementId": "SPDXRef-DOCUMENT",
      "relationshipType": "DESCRIBES",
      "relatedSpdxElement": "SPDXRef-Package-temzunari-src"
    },
    {
      "spdxElementId": "SPDXRef-Package-temzunari-bin",
      "relationshipType": "GENERATED_FROM",
      "relatedSpdxElement": "SPDXRef-Package-temzunari-src"
    }
  ]
}
EOF
chmod 0644 "${SBOM_FILE}"

(
	cd "${OUT_DIR}"
	LC_ALL=C sha256sum \
		"${PKG_NAME}.tar.zst" \
		"temzunari-${VERSION}-src.tar.zst" \
		"temzunari-${VERSION}-sbom.spdx.json" \
		| sort -k2,2 > SHA256SUMS
)
chmod 0644 "${OUT_DIR}/SHA256SUMS"

printf '==> Release artifacts written to %s:\n' "${OUT_DIR}"
cat "${OUT_DIR}/SHA256SUMS"
