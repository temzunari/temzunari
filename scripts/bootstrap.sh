#!/bin/sh
# Pure self-hosted 3-stage bootstrap & bit-for-bit fixed-point verifier for Temzunari.
# Uses a pinned stage0 seed compiler (via --seed, TEMZUNARI_BOOTSTRAP, local target/temzunari,
# or automatic verified fetch via scripts/fetch-bootstrap.sh).
set -eu

SEED="${TEMZUNARI_BOOTSTRAP:-}"
FROM_LOCK="0"
OUT_DIR="target"
MODE="release-safe"
STD_DIR=""

usage() {
	cat <<'EOF'
Usage: scripts/bootstrap.sh [--seed <path/to/temzunari>] [--from-lock] [--out-dir <dir>] [--mode <mode>] [--std-dir <dir>]

Runs a full 3-stage self-hosting bootstrap:
  Stage 1: seed   -> stage1/temzunari
  Stage 2: stage1 -> stage2/temzunari  + stage2/temzunari-lsp
  Stage 3: stage2 -> stage3/temzunari  + stage3/temzunari-lsp
Verifies sha256(stage2) == sha256(stage3) bit-for-bit for both binaries,
then installs the verified fixed-point binaries and lib/std sysroot into <out-dir> (default: target/).
EOF
}

while [ "$#" -gt 0 ]; do
	case "$1" in
		--seed)
			SEED="${2:-}"
			shift 2
			;;
		--from-lock)
			FROM_LOCK="1"
			shift
			;;
		--out-dir)
			OUT_DIR="${2:-}"
			shift 2
			;;
		--mode)
			MODE="${2:-}"
			shift 2
			;;
		--std-dir)
			STD_DIR="${2:-}"
			shift 2
			;;
		--std-dir=*)
			STD_DIR="${1#*=}"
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

REPO_ROOT="$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)"
cd "${REPO_ROOT}"

if [ "${FROM_LOCK}" = "1" ]; then
	SEED="$("${REPO_ROOT}/scripts/fetch-bootstrap.sh")"
elif [ -z "${SEED}" ]; then
	if [ -x "${OUT_DIR}/temzunari" ]; then
		SEED="${OUT_DIR}/temzunari"
	elif command -v temzunari >/dev/null 2>&1; then
		SEED="$(command -v temzunari)"
	else
		SEED="$("${REPO_ROOT}/scripts/fetch-bootstrap.sh")"
	fi
fi

if [ ! -x "${SEED}" ]; then
	printf 'error: seed compiler is not executable: %s\n' "${SEED}" >&2
	exit 1
fi

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/temzunari-bootstrap-XXXXXX")"
trap 'rm -rf "${WORK_DIR}"' EXIT INT TERM

if [ -z "${STD_DIR}" ]; then
	STD_DIR="${REPO_ROOT}/std"
fi
STD_DIR="$(CDPATH='' cd -- "${STD_DIR}" && pwd)"
if [ ! -f "${STD_DIR}/core.tmznr" ]; then
	printf 'error: invalid --std-dir (missing core.tmznr): %s\n' "${STD_DIR}" >&2
	exit 1
fi

mkdir -p \
	"${WORK_DIR}/stage1/lib" \
	"${WORK_DIR}/stage2/lib" \
	"${WORK_DIR}/stage3/lib" \
	"${OUT_DIR}/lib"
cp -a "${STD_DIR}" "${WORK_DIR}/stage1/lib/std"
cp -a "${STD_DIR}" "${WORK_DIR}/stage2/lib/std"
cp -a "${STD_DIR}" "${WORK_DIR}/stage3/lib/std"

# Always disable artifact caching during 3-stage fixed-point verification so every stage
# genuinely recompiles from source, and partition worker threads so (processes * jobs) <= nproc.
export TEMZUNARI_NO_CACHE=1
export TEMZUNARI_STD_DIR="${STD_DIR}"
HOST_NPROC="$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null || echo 4)"
BUDGET_JOBS="${TEMZUNARI_JOBS:-${HOST_NPROC}}"
case "${BUDGET_JOBS}" in
	''|*[!0-9]*|0) BUDGET_JOBS=4 ;;
esac

printf '==> [Stage 1] Building temzunari with seed (%s, jobs=%s, std=%s)\n' "${SEED}" "${BUDGET_JOBS}" "${STD_DIR}"
TEMZUNARI_JOBS="${BUDGET_JOBS}" "${SEED}" build packages/tmz_cli -o "${WORK_DIR}/stage1/temzunari" --mode="${MODE}" --remap-path-prefix="${REPO_ROOT}=/temzunari"

if [ "${BUDGET_JOBS}" -ge 2 ]; then
	PAR_JOBS=$((BUDGET_JOBS / 2))
	printf '==> [Stage 2] Building temzunari & temzunari-lsp with Stage 1 (parallel, 2x%s jobs)\n' "${PAR_JOBS}"
	TEMZUNARI_JOBS="${PAR_JOBS}" "${WORK_DIR}/stage1/temzunari" build packages/tmz_cli -o "${WORK_DIR}/stage2/temzunari" --mode="${MODE}" --std-dir="${STD_DIR}" --remap-path-prefix="${REPO_ROOT}=/temzunari" &
	P2_CLI=$!
	TEMZUNARI_JOBS="${PAR_JOBS}" "${WORK_DIR}/stage1/temzunari" build packages/tmz_lsp_bin -o "${WORK_DIR}/stage2/temzunari-lsp" --mode="${MODE}" --std-dir="${STD_DIR}" --remap-path-prefix="${REPO_ROOT}=/temzunari" &
	P2_LSP=$!
	wait "${P2_CLI}"
	wait "${P2_LSP}"

	printf '==> [Stage 3] Building temzunari & temzunari-lsp with Stage 2 (parallel, 2x%s jobs)\n' "${PAR_JOBS}"
	TEMZUNARI_JOBS="${PAR_JOBS}" "${WORK_DIR}/stage2/temzunari" build packages/tmz_cli -o "${WORK_DIR}/stage3/temzunari" --mode="${MODE}" --std-dir="${STD_DIR}" --remap-path-prefix="${REPO_ROOT}=/temzunari" &
	P3_CLI=$!
	TEMZUNARI_JOBS="${PAR_JOBS}" "${WORK_DIR}/stage2/temzunari" build packages/tmz_lsp_bin -o "${WORK_DIR}/stage3/temzunari-lsp" --mode="${MODE}" --std-dir="${STD_DIR}" --remap-path-prefix="${REPO_ROOT}=/temzunari" &
	P3_LSP=$!
	wait "${P3_CLI}"
	wait "${P3_LSP}"
else
	printf '==> [Stage 2] Building temzunari & temzunari-lsp with Stage 1 (sequential, jobs=1)\n'
	TEMZUNARI_JOBS=1 "${WORK_DIR}/stage1/temzunari" build packages/tmz_cli -o "${WORK_DIR}/stage2/temzunari" --mode="${MODE}" --std-dir="${STD_DIR}" --remap-path-prefix="${REPO_ROOT}=/temzunari"
	TEMZUNARI_JOBS=1 "${WORK_DIR}/stage1/temzunari" build packages/tmz_lsp_bin -o "${WORK_DIR}/stage2/temzunari-lsp" --mode="${MODE}" --std-dir="${STD_DIR}" --remap-path-prefix="${REPO_ROOT}=/temzunari"

	printf '==> [Stage 3] Building temzunari & temzunari-lsp with Stage 2 (sequential, jobs=1)\n'
	TEMZUNARI_JOBS=1 "${WORK_DIR}/stage2/temzunari" build packages/tmz_cli -o "${WORK_DIR}/stage3/temzunari" --mode="${MODE}" --std-dir="${STD_DIR}" --remap-path-prefix="${REPO_ROOT}=/temzunari"
	TEMZUNARI_JOBS=1 "${WORK_DIR}/stage2/temzunari" build packages/tmz_lsp_bin -o "${WORK_DIR}/stage3/temzunari-lsp" --mode="${MODE}" --std-dir="${STD_DIR}" --remap-path-prefix="${REPO_ROOT}=/temzunari"
fi

H2_CLI="$(sha256sum "${WORK_DIR}/stage2/temzunari" | awk '{print $1}')"
H3_CLI="$(sha256sum "${WORK_DIR}/stage3/temzunari" | awk '{print $1}')"
H2_LSP="$(sha256sum "${WORK_DIR}/stage2/temzunari-lsp" | awk '{print $1}')"
H3_LSP="$(sha256sum "${WORK_DIR}/stage3/temzunari-lsp" | awk '{print $1}')"

printf '  stage2 temzunari:     %s\n' "${H2_CLI}"
printf '  stage3 temzunari:     %s\n' "${H3_CLI}"
printf '  stage2 temzunari-lsp: %s\n' "${H2_LSP}"
printf '  stage3 temzunari-lsp: %s\n' "${H3_LSP}"

if [ "${H2_CLI}" != "${H3_CLI}" ]; then
	printf 'ERROR: temzunari fixed-point mismatch (stage2 != stage3)!\n' >&2
	exit 1
fi
if [ "${H2_LSP}" != "${H3_LSP}" ]; then
	printf 'ERROR: temzunari-lsp fixed-point mismatch (stage2 != stage3)!\n' >&2
	exit 1
fi

cp "${WORK_DIR}/stage3/temzunari" "${OUT_DIR}/temzunari"
cp "${WORK_DIR}/stage3/temzunari-lsp" "${OUT_DIR}/temzunari-lsp"
chmod 0755 "${OUT_DIR}/temzunari" "${OUT_DIR}/temzunari-lsp"
rm -rf "${OUT_DIR}/lib/std"
cp -a "${STD_DIR}" "${OUT_DIR}/lib/std"

printf '==> Bootstrap fixed-point verified & installed to %s/{temzunari,temzunari-lsp,lib/std}\n' "${OUT_DIR}"
