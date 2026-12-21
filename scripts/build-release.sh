#!/bin/sh
# Deterministic release build & packaging script for Temzunari (Go bootstrap phase).
# Produces bit-for-bit reproducible .tar.zst archives, SPDX 2.3 SBOM, and SHA256SUMS.
set -eu

VERSION=""
OUT_DIR="dist"
BUILD_STAGE="stage0-go"
COMMIT=""
SOURCE_DATE_EPOCH_ARG=""

usage() {
	cat <<'EOF'
Usage: scripts/build-release.sh --version <X.Y.Z> [options]

Options:
  --version <ver>              Release semantic version (required, leading 'v' stripped)
  --out-dir <dir>              Output directory (default: dist)
  --stage <stage>              Build stage metadata (default: stage0-go)
  --commit <sha>               Git commit SHA (default: git rev-parse HEAD)
  --source-date-epoch <epoch>  Unix timestamp for deterministic metadata (default: git commit time)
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

# Reject newlines or unsafe characters before interpolating into ldflags, filenames, or SPDX JSON.
case "${VERSION}" in
	*[!0-9A-Za-z.-]*)
		printf 'error: invalid version %q (expected SemVer characters only)\n' "${VERSION}" >&2
		exit 2
		;;
esac
if ! printf '%s' "${VERSION}" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$'; then
	printf 'error: version %q does not match SemVer (X.Y.Z or X.Y.Z-prerelease)\n' "${VERSION}" >&2
	exit 2
fi

case "${BUILD_STAGE}" in
	""|*[!0-9A-Za-z._-]*)
		printf 'error: invalid --stage %q\n' "${BUILD_STAGE}" >&2
		exit 2
		;;
esac

if [ -n "${COMMIT}" ]; then
	case "${COMMIT}" in
		*[!0-9a-fA-F]*)
			printf 'error: invalid --commit %q (expected hex SHA)\n' "${COMMIT}" >&2
			exit 2
			;;
	esac
fi

if [ -n "${SOURCE_DATE_EPOCH_ARG}" ]; then
	case "${SOURCE_DATE_EPOCH_ARG}" in
		*[!0-9]*)
			printf 'error: invalid --source-date-epoch %q (expected Unix epoch seconds)\n' "${SOURCE_DATE_EPOCH_ARG}" >&2
			exit 2
			;;
	esac
fi

require_cmd() {
	if ! command -v "$1" >/dev/null 2>&1; then
		printf 'error: required command %q not found on PATH (%s)\n' "$1" "$2" >&2
		exit 1
	fi
}

require_cmd go "install Go matching go.mod or run via 'mise exec -- ...'"
require_cmd tar "GNU tar with --sort/--mtime/--owner/--group support is required"
require_cmd zstd "install zstd (e.g. 'sudo apt-get install -y zstd' or 'brew install zstd')"
require_cmd sha256sum "coreutils sha256sum is required"
require_cmd git "git is required"

# Enforce deterministic locale & timezone.
export TZ="UTC"
export LC_ALL="C"
export LANG="C"
export CGO_ENABLED="0"
export GOOS="linux"
export GOARCH="amd64"

if [ -z "${COMMIT}" ]; then
	COMMIT="$(git rev-parse HEAD)"
fi

if [ -n "${SOURCE_DATE_EPOCH_ARG}" ]; then
	SOURCE_DATE_EPOCH="${SOURCE_DATE_EPOCH_ARG}"
elif [ -z "${SOURCE_DATE_EPOCH:-}" ]; then
	SOURCE_DATE_EPOCH="$(git log -1 --pretty=%ct)"
fi
export SOURCE_DATE_EPOCH

BUILD_DATE="$(date -u -d "@${SOURCE_DATE_EPOCH}" +%Y-%m-%dT%H:%M:%SZ)"
GO_VERSION="$(go env GOVERSION)"
VERSION_SPEC="${VERSION}|commit=${COMMIT}|date=${BUILD_DATE}|stage=${BUILD_STAGE}|origin=${GO_VERSION}"
LDFLAGS="-s -w -buildid= -X github.com/temzunari/temzunari/internal/buildinfo.version=${VERSION_SPEC}"

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/temzunari-release-XXXXXX")"
trap 'rm -rf "${WORK_DIR}"' EXIT INT TERM

PKG_NAME="temzunari-${VERSION}-linux-x86_64"
STAGE_DIR="${WORK_DIR}/${PKG_NAME}"
mkdir -p "${STAGE_DIR}/bin" "${OUT_DIR}"

printf '==> Building temzunari %s (commit=%s, epoch=%s, stage=%s)\n' \
	"${VERSION}" "${COMMIT}" "${SOURCE_DATE_EPOCH}" "${BUILD_STAGE}"

go build -trimpath -buildvcs=true -ldflags="${LDFLAGS}" \
	-o "${STAGE_DIR}/bin/temzunari" ./cmd/temzunari
go build -trimpath -buildvcs=true -ldflags="${LDFLAGS}" \
	-o "${STAGE_DIR}/bin/temzunari-lsp" ./cmd/temzunari-lsp

chmod 0755 "${STAGE_DIR}/bin/temzunari" "${STAGE_DIR}/bin/temzunari-lsp"

# Smoke-check injected version contract on Linux x86-64 hosts.
if [ "$(uname -s)" = "Linux" ] && [ "$(uname -m)" = "x86_64" ]; then
	GOT_VER="$("${STAGE_DIR}/bin/temzunari" version)"
	if [ "${GOT_VER}" != "temzunari ${VERSION}" ]; then
		printf 'error: smoke check failed: got %q, want %q\n' "${GOT_VER}" "temzunari ${VERSION}" >&2
		exit 1
	fi
fi

for doc in LICENSE README.md SECURITY.md VERIFY.md; do
	if [ -f "${doc}" ]; then
		cp "${doc}" "${STAGE_DIR}/${doc}"
		chmod 0644 "${STAGE_DIR}/${doc}"
	fi
done

BIN_ARCHIVE="${OUT_DIR}/${PKG_NAME}.tar.zst"
SRC_ARCHIVE="${OUT_DIR}/temzunari-${VERSION}-src.tar.zst"
SBOM_FILE="${OUT_DIR}/temzunari-${VERSION}-sbom.spdx.json"

# Deterministic binary tarball (GNU tar + single-threaded zstd).
tar --sort=name \
	--mtime="@${SOURCE_DATE_EPOCH}" \
	--owner=0 --group=0 --numeric-owner \
	-cf - -C "${WORK_DIR}" "${PKG_NAME}" \
	| zstd -19 --no-check -T1 -q -f -o "${BIN_ARCHIVE}"

# Deterministic source tarball (re-packed from git archive with fixed mtime/owner).
SRC_STAGE="${WORK_DIR}/src-stage"
SRC_ROOT="${SRC_STAGE}/temzunari-${VERSION}-src"
mkdir -p "${SRC_ROOT}"
git archive --format=tar "${COMMIT}" | tar -xf - -C "${SRC_ROOT}"
tar --sort=name \
	--mtime="@${SOURCE_DATE_EPOCH}" \
	--owner=0 --group=0 --numeric-owner \
	-cf - -C "${SRC_STAGE}" "temzunari-${VERSION}-src" \
	| zstd -19 --no-check -T1 -q -f -o "${SRC_ARCHIVE}"

BIN_SHA="$(sha256sum "${BIN_ARCHIVE}" | awk '{print $1}')"
SRC_SHA="$(sha256sum "${SRC_ARCHIVE}" | awk '{print $1}')"

# Deterministic SPDX 2.3 SBOM (zero external Go module dependencies).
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
      "comment": "Statically linked pure-Go bootstrap compiler and LSP (zero external Go module dependencies; stage=${BUILD_STAGE}; runtime=${GO_VERSION}; commit=${COMMIT})."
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
      "comment": "Source archive for git commit ${COMMIT}."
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

(
	cd "${OUT_DIR}"
	LC_ALL=C sha256sum \
		"${PKG_NAME}.tar.zst" \
		"temzunari-${VERSION}-src.tar.zst" \
		"temzunari-${VERSION}-sbom.spdx.json" \
		| LC_ALL=C sort -k2 > SHA256SUMS
)

printf '==> Built release artifacts in %s:\n' "${OUT_DIR}"
cat "${OUT_DIR}/SHA256SUMS"
