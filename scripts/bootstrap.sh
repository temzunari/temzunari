#!/bin/sh
set -eu

SEED="${TEMZUNARI_BOOTSTRAP:-}"
FROM_LOCK="0"
OUT_DIR="target"
MODE="release-safe"
STD_DIR=""
SRC_DIR=""
STAGES="3"

usage() {
	cat <<'EOF'
Usage: scripts/bootstrap.sh [options]

Options:
  --seed <path>        Stage0 temzunari binary (default: $TEMZUNARI_BOOTSTRAP, <out-dir>/temzunari, PATH, or bootstrap.lock)
  --from-lock          Always resolve stage0 strictly from pinned bootstrap.lock via fetch-bootstrap.sh
  --out-dir <dir>      Output directory for built binaries and lib/std (default: target)
  --src-dir <dir>      Source workspace directory to compile (default: repository root)
  --std-dir <dir>      Sysroot std directory (default: <src-dir>/std)
  --mode <mode>        Build mode (default: release-safe)
  --stages <1|3>       Number of bootstrap stages: 3 = bit-for-bit fixed-point (default), 1 = Stage 1 only
  -h, --help           Show this help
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
		--src-dir)
			SRC_DIR="${2:-}"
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
		--stages)
			STAGES="${2:-}"
			shift 2
			;;
		--stages=*)
			STAGES="${1#*=}"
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

if [ "${STAGES}" != "1" ] && [ "${STAGES}" != "3" ]; then
	printf 'error: invalid --stages %s (expected 1 or 3)\n' "${STAGES}" >&2
	exit 2
fi

REPO_ROOT="$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)"
mkdir -p "${OUT_DIR}"
OUT_DIR="$(CDPATH='' cd -- "${OUT_DIR}" && pwd)"

if [ -z "${SRC_DIR}" ]; then
	SRC_DIR="${REPO_ROOT}"
fi
SRC_DIR="$(CDPATH='' cd -- "${SRC_DIR}" && pwd)"

if [ "${FROM_LOCK}" = "1" ]; then
	SEED="$("${REPO_ROOT}/scripts/fetch-bootstrap.sh" --require-minisign)"
elif [ -z "${SEED}" ]; then
	if [ -x "${OUT_DIR}/temzunari" ]; then
		SEED="${OUT_DIR}/temzunari"
	elif command -v temzunari >/dev/null 2>&1; then
		SEED="$(command -v temzunari)"
	elif [ -x "${SRC_DIR}/scripts/fetch-bootstrap.sh" ]; then
		SEED="$("${SRC_DIR}/scripts/fetch-bootstrap.sh" --require-minisign)"
	else
		SEED="$("${REPO_ROOT}/scripts/fetch-bootstrap.sh" --require-minisign)"
	fi
fi

case "${SEED}" in
	/*) ;;
	*)
		SEED_DIR="$(CDPATH='' cd -- "$(dirname -- "${SEED}")" && pwd)"
		SEED="${SEED_DIR}/$(basename -- "${SEED}")"
		;;
esac

if [ ! -x "${SEED}" ]; then
	printf 'error: seed compiler is not executable: %s\n' "${SEED}" >&2
	exit 1
fi

if [ -z "${STD_DIR}" ]; then
	STD_DIR="${SRC_DIR}/std"
fi
STD_DIR="$(CDPATH='' cd -- "${STD_DIR}" && pwd)"
if [ ! -f "${STD_DIR}/core.tmznr" ]; then
	printf 'error: invalid --std-dir (missing core.tmznr): %s\n' "${STD_DIR}" >&2
	exit 1
fi

WORK_DIR="$(mktemp -d "${TMPDIR:-/tmp}/temzunari-bootstrap-XXXXXX")"
trap 'rm -rf "${WORK_DIR}"' EXIT INT TERM

export TEMZUNARI_NO_CACHE=1
export TEMZUNARI_STD_DIR="${STD_DIR}"
HOST_NPROC="$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null || echo 4)"
BUDGET_JOBS="${TEMZUNARI_JOBS:-${HOST_NPROC}}"
case "${BUDGET_JOBS}" in
	''|*[!0-9]*|0) BUDGET_JOBS=4 ;;
esac

build_stage_binaries() {
	COMPILER_BIN="$1"
	DEST_DIR="$2"
	STAGE_LABEL="$3"
	EXTRA_STD_FLAG="$4"

	mkdir -p "${DEST_DIR}/lib"
	rm -rf "${DEST_DIR}/lib/std"
	cp -a "${STD_DIR}" "${DEST_DIR}/lib/std"

	(
		cd "${SRC_DIR}"
		if [ "${BUDGET_JOBS}" -ge 2 ]; then
			PAR_JOBS=$((BUDGET_JOBS / 2))
			printf '==> [%s] Building toolchain binaries with %s (parallel, 2x%s jobs)\n' "${STAGE_LABEL}" "${COMPILER_BIN}" "${PAR_JOBS}"
			if [ -n "${EXTRA_STD_FLAG}" ]; then
				TEMZUNARI_JOBS="${PAR_JOBS}" "${COMPILER_BIN}" build packages/tmz_cli -o "${DEST_DIR}/temzunari" --mode="${MODE}" --std-dir="${STD_DIR}" --remap-path-prefix="${SRC_DIR}=/temzunari" &
				P_CLI=$!
				TEMZUNARI_JOBS="${PAR_JOBS}" "${COMPILER_BIN}" build packages/tmz_lsp_bin -o "${DEST_DIR}/temzunari-lsp" --mode="${MODE}" --std-dir="${STD_DIR}" --remap-path-prefix="${SRC_DIR}=/temzunari" &
				P_LSP=$!
			else
				TEMZUNARI_JOBS="${PAR_JOBS}" "${COMPILER_BIN}" build packages/tmz_cli -o "${DEST_DIR}/temzunari" --mode="${MODE}" --remap-path-prefix="${SRC_DIR}=/temzunari" &
				P_CLI=$!
				TEMZUNARI_JOBS="${PAR_JOBS}" "${COMPILER_BIN}" build packages/tmz_lsp_bin -o "${DEST_DIR}/temzunari-lsp" --mode="${MODE}" --remap-path-prefix="${SRC_DIR}=/temzunari" &
				P_LSP=$!
			fi
			wait "${P_CLI}"
			wait "${P_LSP}"
		else
			printf '==> [%s] Building toolchain binaries with %s (sequential, jobs=1)\n' "${STAGE_LABEL}" "${COMPILER_BIN}"
			if [ -n "${EXTRA_STD_FLAG}" ]; then
				TEMZUNARI_JOBS=1 "${COMPILER_BIN}" build packages/tmz_cli -o "${DEST_DIR}/temzunari" --mode="${MODE}" --std-dir="${STD_DIR}" --remap-path-prefix="${SRC_DIR}=/temzunari"
				TEMZUNARI_JOBS=1 "${COMPILER_BIN}" build packages/tmz_lsp_bin -o "${DEST_DIR}/temzunari-lsp" --mode="${MODE}" --std-dir="${STD_DIR}" --remap-path-prefix="${SRC_DIR}=/temzunari"
			else
				TEMZUNARI_JOBS=1 "${COMPILER_BIN}" build packages/tmz_cli -o "${DEST_DIR}/temzunari" --mode="${MODE}" --remap-path-prefix="${SRC_DIR}=/temzunari"
				TEMZUNARI_JOBS=1 "${COMPILER_BIN}" build packages/tmz_lsp_bin -o "${DEST_DIR}/temzunari-lsp" --mode="${MODE}" --remap-path-prefix="${SRC_DIR}=/temzunari"
			fi
		fi
	)
}

if [ "${STAGES}" = "1" ]; then
	build_stage_binaries "${SEED}" "${WORK_DIR}/stage1" "Stage 1" ""
	FINAL_DIR="${WORK_DIR}/stage1"
else
	mkdir -p "${WORK_DIR}/stage1/lib"
	cp -a "${STD_DIR}" "${WORK_DIR}/stage1/lib/std"
	printf '==> [Stage 1] Building temzunari with seed (%s, jobs=%s, std=%s)\n' "${SEED}" "${BUDGET_JOBS}" "${STD_DIR}"
	(
		cd "${SRC_DIR}"
		TEMZUNARI_JOBS="${BUDGET_JOBS}" "${SEED}" build packages/tmz_cli -o "${WORK_DIR}/stage1/temzunari" --mode="${MODE}" --remap-path-prefix="${SRC_DIR}=/temzunari"
	)

	build_stage_binaries "${WORK_DIR}/stage1/temzunari" "${WORK_DIR}/stage2" "Stage 2" "use-std-flag"
	build_stage_binaries "${WORK_DIR}/stage2/temzunari" "${WORK_DIR}/stage3" "Stage 3" "use-std-flag"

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
	FINAL_DIR="${WORK_DIR}/stage3"
fi

mkdir -p "${OUT_DIR}/lib"
cp "${FINAL_DIR}/temzunari" "${OUT_DIR}/temzunari"
cp "${FINAL_DIR}/temzunari-lsp" "${OUT_DIR}/temzunari-lsp"
chmod 0755 "${OUT_DIR}/temzunari" "${OUT_DIR}/temzunari-lsp"
rm -rf "${OUT_DIR}/lib/std"
cp -a "${STD_DIR}" "${OUT_DIR}/lib/std"

printf '==> Bootstrap (%s-stage) verified & installed to %s\n' "${STAGES}" "${OUT_DIR}"
