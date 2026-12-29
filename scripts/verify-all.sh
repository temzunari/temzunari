#!/bin/sh
# Comprehensive pure-Temzunari self-hosted verification suite (zero Go required).
# Verifies:
#   1. Zero Go files in worktree
#   2. 3-stage bit-for-bit fixed point for both `temzunari` and `temzunari-lsp`
#      (or exact SHA-256-locked `--prebuilt-bin` / `--prebuilt-lsp`, or `--stage1-only`)
#   3. All 13 workspace package unit tests (LPT-scheduled, zero thread oversubscription,
#      including SSA IR translation validation in `tmz_middle`)
#   4. All E2E tests across debug, release-safe, and release-fast + cross-mode differential checks
#   5. Security, DWARF 5, .eh_frame, .sframe V3, --gc-sections, --split-debug,
#      --remap-path-prefix, deterministic .a archive, E0325 escape check,
#      cross-mode optimizer differential stress gate, 50k LOC compile speed (<= 60s),
#      std 3-layer boundary, and LSP JSON-RPC smoke
#   6. examples/tmz-kvs tests (all 3 modes), benchmarks, parallel compiler/middle/kvs fuzz smoke,
#      editor grammar hygiene, and live TCP/HTTP/RESP smoke
set -eu

PREBUILT_BIN="${TEMZUNARI_PREBUILT_BIN:-}"
PREBUILT_LSP="${TEMZUNARI_PREBUILT_LSP:-}"
STAGE1_ONLY="${VERIFY_STAGE1_ONLY:-0}"
E2E_MODES="${VERIFY_E2E_MODES:-debug,release-safe,release-fast}"
SKIP_FUZZ="${SKIP_FUZZ:-0}"
ONLY_FUZZ="${ONLY_FUZZ:-0}"
FUZZ_ITERS="${VERIFY_FUZZ_ITERS:-200}"
SKIP_PACKAGE_TESTS="${SKIP_PACKAGE_TESTS:-${SKIP_CRATE_TESTS:-0}}"

usage() {
	cat <<'EOF'
Usage: scripts/verify-all.sh [options]

Options:
  --prebuilt-bin <path>   Verify an existing `temzunari` binary directly (skips bootstrap)
  --prebuilt-lsp <path>   Verify an existing `temzunari-lsp` binary directly
  --stage1-only           Build Stage 1 toolchain from seed instead of 3-stage fixed point
  --e2e-modes <csv>       Comma-separated E2E modes (default: debug,release-safe,release-fast)
  --skip-fuzz             Skip fuzz smoke (used when CI runs fuzz in a parallel job)
  --only-fuzz             Run only the parallel compiler + tmz-kvs fuzz smoke suite
  --fuzz-iters <n>        Fuzz iterations per target (default: 200)
  -h, --help              Show this help text
EOF
}

while [ "$#" -gt 0 ]; do
	case "$1" in
		--prebuilt-bin)
			PREBUILT_BIN="${2:-}"
			shift 2
			;;
		--prebuilt-bin=*)
			PREBUILT_BIN="${1#*=}"
			shift
			;;
		--prebuilt-lsp)
			PREBUILT_LSP="${2:-}"
			shift 2
			;;
		--prebuilt-lsp=*)
			PREBUILT_LSP="${1#*=}"
			shift
			;;
		--stage1-only)
			STAGE1_ONLY="1"
			shift
			;;
		--e2e-modes)
			E2E_MODES="${2:-}"
			shift 2
			;;
		--e2e-modes=*)
			E2E_MODES="${1#*=}"
			shift
			;;
		--skip-fuzz)
			SKIP_FUZZ="1"
			shift
			;;
		--only-fuzz)
			ONLY_FUZZ="1"
			shift
			;;
		--fuzz-iters)
			FUZZ_ITERS="${2:-}"
			shift 2
			;;
		--fuzz-iters=*)
			FUZZ_ITERS="${1#*=}"
			shift
			;;
		-h|--help)
			usage
			exit 0
			;;
		*)
			printf 'error: unknown argument for verify-all.sh: %s\n' "$1" >&2
			usage >&2
			exit 2
			;;
	esac
done

REPO_ROOT="$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)"
cd "${REPO_ROOT}"

HOST_NPROC="$(nproc 2>/dev/null || getconf _NPROCESSORS_ONLN 2>/dev/null || echo 4)"
BUDGET_JOBS="${TEMZUNARI_JOBS:-${HOST_NPROC}}"
case "${BUDGET_JOBS}" in
	''|*[!0-9]*|0) BUDGET_JOBS=4 ;;
esac

run_parallel_fuzz_suite() {
	_fuzz_bin="$1"
	_fuzz_budget="$2"
	_fuzz_iters="$3"
	printf '  -> parallel fuzz smoke (iters=%s, cpu_budget=%s)\n' "${_fuzz_iters}" "${_fuzz_budget}"
	python3 - "${_fuzz_bin}" "${_fuzz_budget}" "${_fuzz_iters}" <<'PYEOF'
import concurrent.futures, subprocess, sys, time

BIN = sys.argv[1]
budget = max(1, int(sys.argv[2]))
iters = sys.argv[3]

# LPT order (heaviest compile targets first) to minimize critical-path tail latency.
targets = [
    "packages/tmz_middle",
    "packages/tmz_binfmt",
    "packages/tmz_tools",
    "packages/tmz_front",
    "packages/tmz_core",
    "examples/tmz-kvs",
    "packages/tmz_lsp",
]

outer = min(len(targets), max(1, budget // 2)) if budget >= 2 else 1
inner = max(1, budget // outer)

def run_fuzz_target(t):
    t0 = time.monotonic()
    r = subprocess.run(
        [BIN, "fuzz", t, f"--iters={iters}", f"--jobs={inner}"],
        capture_output=True,
        text=True,
    )
    dt = time.monotonic() - t0
    return (t, r.returncode, dt, (r.stdout + r.stderr).strip())

failed = []
with concurrent.futures.ThreadPoolExecutor(max_workers=outer) as ex:
    futs = [ex.submit(run_fuzz_target, t) for t in targets]
    for fut in futs:
        t, rc, dt, out = fut.result()
        if rc == 0:
            summary = "; ".join(line.strip() for line in out.splitlines() if line.strip())
            print(f"    [PASS] fuzz {t} ({dt:.2f}s): {summary}")
        else:
            print(f"    [FAIL] fuzz {t} (rc={rc}, {dt:.2f}s)\n{out}")
            failed.append(t)

if failed:
    sys.exit(1)
PYEOF
}

PRE_BIN_SHA=""
PRE_LSP_SHA=""

resolve_or_build_toolchain() {
	if [ -n "${PREBUILT_BIN}" ]; then
		if [ ! -x "${PREBUILT_BIN}" ]; then
			printf 'error: --prebuilt-bin is not executable: %s\n' "${PREBUILT_BIN}" >&2
			exit 1
		fi
		BIN="${PREBUILT_BIN}"
		PRE_BIN_SHA="$(sha256sum "${BIN}" | awk '{print $1}')"
		if [ -n "${PREBUILT_LSP}" ]; then
			if [ ! -x "${PREBUILT_LSP}" ]; then
				printf 'error: --prebuilt-lsp is not executable: %s\n' "${PREBUILT_LSP}" >&2
				exit 1
			fi
			LSP="${PREBUILT_LSP}"
			PRE_LSP_SHA="$(sha256sum "${LSP}" | awk '{print $1}')"
		elif [ "${ONLY_FUZZ}" = "1" ]; then
			LSP=""
		else
			printf 'error: --prebuilt-lsp is required when --prebuilt-bin is used outside --only-fuzz\n' >&2
			exit 1
		fi
		printf '==> [2/6] Using prebuilt toolchain (skipping bootstrap rebuild)\n'
		printf '  temzunari:     %s (sha256=%s)\n' "${BIN}" "${PRE_BIN_SHA}"
		if [ -n "${LSP}" ]; then
			printf '  temzunari-lsp: %s (sha256=%s)\n' "${LSP}" "${PRE_LSP_SHA}"
		fi
		return 0
	fi

	SEED="${TEMZUNARI_BOOTSTRAP:-}"
	if [ -z "${SEED}" ]; then
		if [ -x "${REPO_ROOT}/target/temzunari" ]; then
			SEED="${REPO_ROOT}/target/temzunari"
		else
			SEED="$("${REPO_ROOT}/scripts/fetch-bootstrap.sh")"
		fi
	fi

	if [ "${STAGE1_ONLY}" = "1" ]; then
		printf '==> [2/6] Building Stage 1 toolchain from seed (%s, cpu_budget=%s)\n' "${SEED}" "${BUDGET_JOBS}"
		mkdir -p "${REPO_ROOT}/target/lib"
		rm -rf "${REPO_ROOT}/target/lib/std"
		cp -a "${REPO_ROOT}/std" "${REPO_ROOT}/target/lib/std"
		if [ "${ONLY_FUZZ}" = "1" ]; then
			TEMZUNARI_NO_CACHE=1 TEMZUNARI_STD_DIR="${REPO_ROOT}/std" TEMZUNARI_JOBS="${BUDGET_JOBS}" "${SEED}" build packages/tmz_cli -o "${REPO_ROOT}/target/temzunari" --mode=release-safe --remap-path-prefix="${REPO_ROOT}=/temzunari"
		elif [ "${BUDGET_JOBS}" -ge 2 ]; then
			_s1_par=$((BUDGET_JOBS / 2))
			TEMZUNARI_NO_CACHE=1 TEMZUNARI_STD_DIR="${REPO_ROOT}/std" TEMZUNARI_JOBS="${_s1_par}" "${SEED}" build packages/tmz_cli -o "${REPO_ROOT}/target/temzunari" --mode=release-safe --remap-path-prefix="${REPO_ROOT}=/temzunari" &
			_p_cli=$!
			TEMZUNARI_NO_CACHE=1 TEMZUNARI_STD_DIR="${REPO_ROOT}/std" TEMZUNARI_JOBS="${_s1_par}" "${SEED}" build packages/tmz_lsp_bin -o "${REPO_ROOT}/target/temzunari-lsp" --mode=release-safe --remap-path-prefix="${REPO_ROOT}=/temzunari" &
			_p_lsp=$!
			wait "${_p_cli}"
			wait "${_p_lsp}"
		else
			TEMZUNARI_NO_CACHE=1 TEMZUNARI_STD_DIR="${REPO_ROOT}/std" TEMZUNARI_JOBS=1 "${SEED}" build packages/tmz_cli -o "${REPO_ROOT}/target/temzunari" --mode=release-safe --remap-path-prefix="${REPO_ROOT}=/temzunari"
			TEMZUNARI_NO_CACHE=1 TEMZUNARI_STD_DIR="${REPO_ROOT}/std" TEMZUNARI_JOBS=1 "${SEED}" build packages/tmz_lsp_bin -o "${REPO_ROOT}/target/temzunari-lsp" --mode=release-safe --remap-path-prefix="${REPO_ROOT}=/temzunari"
		fi
	else
		printf '==> [2/6] Running 3-stage self-hosting fixed-point bootstrap\n'
		./scripts/bootstrap.sh --seed "${SEED}" --out-dir "${REPO_ROOT}/target"
	fi
	BIN="${REPO_ROOT}/target/temzunari"
	LSP="${REPO_ROOT}/target/temzunari-lsp"
}

verify_prebuilt_unchanged() {
	if [ -n "${PRE_BIN_SHA}" ]; then
		_post_bin_sha="$(sha256sum "${BIN}" | awk '{print $1}')"
		if [ "${_post_bin_sha}" != "${PRE_BIN_SHA}" ]; then
			printf 'ERROR: prebuilt temzunari binary mutated during verification (%s != %s)\n' "${_post_bin_sha}" "${PRE_BIN_SHA}" >&2
			exit 1
		fi
	fi
	if [ -n "${PRE_LSP_SHA}" ] && [ -n "${LSP}" ]; then
		_post_lsp_sha="$(sha256sum "${LSP}" | awk '{print $1}')"
		if [ "${_post_lsp_sha}" != "${PRE_LSP_SHA}" ]; then
			printf 'ERROR: prebuilt temzunari-lsp binary mutated during verification (%s != %s)\n' "${_post_lsp_sha}" "${PRE_LSP_SHA}" >&2
			exit 1
		fi
	fi
}

if [ "${ONLY_FUZZ}" = "1" ]; then
	resolve_or_build_toolchain
	printf '==> [Fuzz] Running dedicated parallel fuzz smoke suite\n'
	run_parallel_fuzz_suite "${BIN}" "${BUDGET_JOBS}" "${FUZZ_ITERS}"
	verify_prebuilt_unchanged
	printf '==> DEDICATED FUZZ SMOKE GATES PASSED!\n'
	exit 0
fi

printf '==> [1/6] Checking zero-Go worktree hygiene\n'
GO_FOUND="$(find . -maxdepth 4 \( -name '*.go' -o -name 'go.mod' -o -name 'go.sum' -o -name '.golangci.yml' \) | sort)"
if [ -n "${GO_FOUND}" ]; then
	printf 'ERROR: unexpected Go files in self-hosted worktree:\n%s\n' "${GO_FOUND}" >&2
	exit 1
fi
printf '  [OK] Zero Go files in worktree\n'

resolve_or_build_toolchain

if [ "${SKIP_PACKAGE_TESTS}" != "1" ]; then
	printf '==> [3/6] Running all 13 workspace package unit test suites (LPT parallel, cpu_budget=%s)\n' "${BUDGET_JOBS}"
	python3 - "${BIN}" "${BUDGET_JOBS}" <<'PYEOF'
import concurrent.futures, glob, os, subprocess, sys, time

BIN = sys.argv[1]
budget = max(1, int(sys.argv[2]))

# Schedule heaviest packages first (LPT) so large codegen/CLI packages never straggle at the tail.
priority = {
    "packages/tmz_testrunner": 0,
    "packages/tmz_driver": 1,
    "packages/tmz_x86_64": 2,
    "packages/tmz_lsp": 3,
    "packages/tmz_middle": 4,
    "packages/tmz_sema": 5,
    "packages/tmz_binfmt": 6,
    "packages/tmz_tools": 7,
    "packages/tmz_front": 8,
    "packages/tmz_project": 9,
    "packages/tmz_cli": 10,
    "packages/tmz_core": 11,
    "packages/tmz_lsp_bin": 12,
}
all_pkgs = [p for p in glob.glob("packages/*") if os.path.isdir(p)]
pkgs = sorted(all_pkgs, key=lambda p: (priority.get(p, 50), p))

outer = min(len(pkgs), max(1, min(4, budget // 2))) if budget >= 2 else 1
inner = max(1, budget // outer)

def run_pkg(p):
    t0 = time.monotonic()
    r = subprocess.run(
        [BIN, "test", p, "--mode=release-safe", f"--jobs={inner}"],
        capture_output=True,
        text=True,
    )
    dt = time.monotonic() - t0
    return (p, r.returncode, dt, r.stdout + r.stderr)

results = {}
failed = []
with concurrent.futures.ThreadPoolExecutor(max_workers=outer) as ex:
    futs = [ex.submit(run_pkg, p) for p in pkgs]
    for fut in concurrent.futures.as_completed(futs):
        p, rc, dt, out = fut.result()
        results[p] = (rc, dt, out)

for p in sorted(all_pkgs):
    rc, dt, out = results[p]
    if rc == 0:
        print(f"  [PASS] {p} ({dt:.2f}s)")
    else:
        print(f"  [FAIL] {p} (rc={rc}, {dt:.2f}s)\n{out}")
        failed.append(p)

if failed:
    sys.exit(1)
PYEOF
else
	printf '==> [3/6] Skipping package unit tests (SKIP_PACKAGE_TESTS=1)\n'
fi

printf '==> [4/6] Running E2E tests (%s) + cross-mode differential equivalence\n' "${E2E_MODES}"
python3 - "${BIN}" "${BUDGET_JOBS}" "${E2E_MODES}" <<'PYEOF'
import concurrent.futures, glob, os, re, subprocess, sys, tempfile

BIN = sys.argv[1]
budget = max(1, int(sys.argv[2]))
modes = [m.strip() for m in sys.argv[3].split(",") if m.strip()]
if not modes:
    print("error: empty --e2e-modes", file=sys.stderr)
    sys.exit(2)

files = sorted(glob.glob("e2e/**/*.tmznr", recursive=True))

def parse_expect(path):
    lines = open(path).read().splitlines()
    kind, expected, trap_expected, has_trap = None, [], [], False
    i = 0
    while i < len(lines):
        m = re.match(r"^//\s*(Output|CompileError|Trap):(.*)$", lines[i])
        if m:
            k = m.group(1)
            if k == "Trap":
                has_trap = True
                if kind is None:
                    kind = "Trap"
                rest = m.group(2).strip()
                if rest:
                    trap_expected.append(rest)
                i += 1
                while i < len(lines) and lines[i].startswith("//"):
                    if re.match(r"^//\s*(Output|CompileError|Trap):", lines[i]):
                        break
                    body = lines[i][2:]
                    if body.startswith(" "):
                        body = body[1:]
                    if body.strip():
                        trap_expected.append(body.strip())
                    i += 1
                continue
            if kind is None:
                kind = k
            rest = m.group(2).strip()
            if rest:
                expected.append(rest)
            i += 1
            while i < len(lines) and lines[i].startswith("//"):
                if re.match(r"^//\s*(Output|CompileError|Trap):", lines[i]):
                    break
                body = lines[i][2:]
                if body.startswith(" "):
                    body = body[1:]
                expected.append(body)
                i += 1
            continue
        i += 1
    return kind, expected, trap_expected, has_trap

def run_one(args):
    path, mode = args
    kind, exp, trap_exp, has_trap = parse_expect(path)
    if kind is None:
        return ("skip_nodir", path, mode, "", None)
    if has_trap and mode == "release-fast":
        return ("skip", path, mode, "", None)
    with tempfile.NamedTemporaryFile(prefix="e2e_", delete=False) as tf:
        outp = tf.name
    try:
        # Bound each single-file E2E compile to --jobs=1 so `budget` parallel E2E workers never oversubscribe.
        r = subprocess.run(
            [BIN, "compile", path, "-o", outp, f"--mode={mode}", "--jobs=1"],
            capture_output=True,
            text=True,
            timeout=30,
        )
        if kind == "CompileError":
            if r.returncode == 0:
                return ("fail", path, mode, f"expected compile error {exp}, got success", None)
            combined = r.stdout + r.stderr
            for want in exp:
                if want not in combined:
                    return ("fail", path, mode, f"missing {want!r} in {combined!r}", None)
            return ("pass", path, mode, "", None)
        if r.returncode != 0:
            return ("fail", path, mode, f"compile failed rc={r.returncode}: {(r.stdout+r.stderr)[:200]}", None)
        rr = subprocess.run([outp], capture_output=True, text=True, timeout=20)
        if has_trap:
            if rr.returncode not in (-4, -8):
                return ("fail", path, mode, f"expected trap signal (SIGILL=-4 or SIGFPE=-8), got rc={rr.returncode}", None)
            if exp:
                want = "\n".join(exp) + "\n"
                if rr.stdout != want:
                    return ("fail", path, mode, f"trap stdout got={rr.stdout!r} want={want!r}", None)
            return ("pass", path, mode, "", None)
        want = "\n".join(exp) + ("\n" if exp else "")
        if rr.returncode != 0 or rr.stdout != want:
            return ("fail", path, mode, f"rc={rr.returncode} got={rr.stdout!r} want={want!r}", None)
        return ("pass", path, mode, "", (rr.returncode, rr.stdout))
    finally:
        if os.path.exists(outp):
            os.unlink(outp)

jobs = [(f, m) for m in modes for f in files]
with concurrent.futures.ThreadPoolExecutor(max_workers=budget) as ex:
    res = list(ex.map(run_one, jobs))

for mode in modes:
    mres = [r for r in res if r[2] == mode]
    passed = sum(1 for s, *_ in mres if s == "pass")
    skipped = sum(1 for s, *_ in mres if s == "skip")
    failed = [(p, msg) for s, p, _, msg, _ in mres if s == "fail"]
    nodir = [p for s, p, _, _, _ in mres if s == "skip_nodir"]
    note = f" ({len(nodir)} helper/no-directive files)" if nodir else ""
    print(f"  [{mode}] {passed}/{passed+len(failed)} PASS, {len(failed)} FAIL{note}")
    if failed:
        for p, msg in failed:
            print(f"    FAIL {p}: {msg}")
        sys.exit(1)
    min_pass = 135 if mode == "release-fast" else 160
    if passed < min_pass or (passed + skipped) < 160:
        print(f"    FAIL [{mode}]: expected >=160 active E2E specs (passed={passed}, skipped={skipped})", file=sys.stderr)
        sys.exit(1)

if len(modes) >= 2:
    by_path = {}
    for status, path, mode, _, obs in res:
        if status == "pass" and obs is not None:
            by_path.setdefault(path, {})[mode] = obs
    diff_checked = 0
    diff_mismatches = []
    for path, mode_map in sorted(by_path.items()):
        if len(mode_map) >= 2:
            vals = list(mode_map.values())
            diff_checked += 1
            if any(v != vals[0] for v in vals[1:]):
                diff_mismatches.append((path, mode_map))
    if diff_mismatches:
        for path, mm in diff_mismatches:
            print(f"    DIFF MISMATCH {path}: {mm}")
        sys.exit(1)
    print(f"  [DIFF] {diff_checked}/{diff_checked} runnable E2E programs matched identically across {','.join(modes)}")
PYEOF

printf '==> [5/6] Running security, DWARF 5, .eh_frame, .sframe V3, GC, diff-stress, 50k LOC, and LSP gates\n'
python3 - "${BIN}" "${LSP}" "${BUDGET_JOBS}" <<'PYEOF'
import json, os, re, shutil, subprocess, sys, tempfile, time

BIN, LSP, BUDGET = sys.argv[1], sys.argv[2], str(max(1, int(sys.argv[3])))
TMP = tempfile.mkdtemp(prefix="tmz_verify_gates_")
fails = []

def check(name, cond, detail=""):
    if cond:
        print(f"  [PASS] {name}" + (f" ({detail})" if detail else ""))
    else:
        print(f"  [FAIL] {name}: {detail}")
        fails.append((name, detail))

def run(cmd, input_bytes=None, timeout=60):
    return subprocess.run(cmd, input=input_bytes, capture_output=True, timeout=timeout)

try:
    sec_src = os.path.join(TMP, "sec.tmznr")
    open(sec_src, "w").write("""@thread_local var tl_val: Int64 = 0i64;
var dyn_selector: Int32 = 0i32;
trait Greeter { function code(self: *const Self): Int32; }
type Impl struct { n: Int32 }
type AltImpl struct { n: Int32 }
implement Greeter for Impl { function code(self: *const Self): Int32 { return self.n; } }
implement Greeter for AltImpl { function code(self: *const Self): Int32 { return self.n + 1i32; } }
function run_dyn(g: *const dyn Greeter): Int32 {
    var buf: [4usize]Int32 = [4usize]Int32{1i32, 2i32, 3i32, 4i32};
    return g.code() + buf[0usize];
}
function main(): Int32 {
    tl_val = 40i64;
    var imp = Impl(n: 1i32);
    var alt = AltImpl(n: 2i32);
    var g: *const dyn Greeter = &imp;
    if (dyn_selector != 0i32) { g = &alt; }
    const r = run_dyn(g: g);
    return Int32.truncate(value: tl_val) + r;
}
""")
    pie_bin = os.path.join(TMP, "sec_pie")
    r = run([BIN, "compile", sec_src, "-o", pie_bin, "--mode=release-safe", "-g", "--sframe", f"--jobs={BUDGET}"])
    check("Static-PIE + DWARF5 + SFrame compile", r.returncode == 0)
    check("Static-PIE exit==42", run([pie_bin]).returncode == 42)
    hdr_r = run(["readelf", "-hW", pie_bin])
    ph_r = run(["readelf", "-lW", pie_bin])
    sh_r = run(["readelf", "-SW", pie_bin])
    notes_r = run(["readelf", "-nW", pie_bin])
    hdr, ph, sh, notes = hdr_r.stdout.decode(), ph_r.stdout.decode(), sh_r.stdout.decode(), notes_r.stdout.decode()
    check("readelf exit==0", hdr_r.returncode == 0 and ph_r.returncode == 0 and sh_r.returncode == 0 and notes_r.returncode == 0)
    check("Static-PIE ET_DYN & no PT_INTERP", "DYN" in hdr and "INTERP" not in ph)
    check("PT_PHDR + PT_TLS + PT_GNU_RELRO + PT_GNU_PROPERTY + NX",
          all(k in ph for k in ["PHDR", "TLS", "GNU_RELRO", "GNU_PROPERTY", "GNU_STACK"]) and "RWE" not in ph)
    check("CET IBT+SHSTK note", "IBT" in notes and "SHSTK" in notes)
    check("DWARF 5 + .eh_frame + .sframe V3 sections",
          all(s in sh for s in [".debug_info", ".debug_line", ".debug_abbrev", ".eh_frame", ".sframe"]))
    dw_r = run(["readelf", "--debug-dump=info", pie_bin])
    fr_r = run(["readelf", "--debug-dump=frames", pie_bin])
    check("readelf DW_TAG_subprogram + CIE/FDE",
          dw_r.returncode == 0 and "DW_TAG_subprogram" in dw_r.stdout.decode()
          and fr_r.returncode == 0 and "CIE" in fr_r.stdout.decode())

    # Strict binary structure checks for SFrame V3 (`sframe_func_desc_attr` 5B + signed PC-rel sorted FDEs)
    # and DWARF 5 `.debug_names` (`augmentation_string_size % 4 == 0`).
    def find_section_bytes(elf_path, target_name):
        import struct
        data = open(elf_path, "rb").read()
        e_shoff = struct.unpack_from("<Q", data, 40)[0]
        e_shentsize, e_shnum, e_shstrndx = struct.unpack_from("<HHH", data, 58)
        sh_str_off = struct.unpack_from("<Q", data, e_shoff + e_shstrndx * e_shentsize + 24)[0]
        for i in range(e_shnum):
            base = e_shoff + i * e_shentsize
            name_off = struct.unpack_from("<I", data, base)[0]
            end = data.index(b"\0", sh_str_off + name_off)
            nm = data[sh_str_off + name_off:end].decode("ascii", "replace")
            if nm == target_name:
                sh_addr = struct.unpack_from("<Q", data, base + 16)[0]
                sh_off = struct.unpack_from("<Q", data, base + 24)[0]
                sh_size = struct.unpack_from("<Q", data, base + 32)[0]
                return sh_addr, data[sh_off:sh_off + sh_size]
        return None, None

    sf_addr, sf_bytes = find_section_bytes(pie_bin, ".sframe")
    sf_ok = False
    sf_detail = "missing .sframe"
    if sf_bytes is not None and len(sf_bytes) >= 28:
        import struct
        magic, ver, flags, abi, fixed_fp, fixed_ra, aux_len = struct.unpack_from("<HBBBBBB", sf_bytes, 0)
        num_fdes, num_fres, fre_len, fde_off, fre_off = struct.unpack_from("<IIIII", sf_bytes, 8)
        hdr_end = 28 + aux_len
        fde_start = hdr_end + fde_off
        fre_start = hdr_end + fre_off
        fde_end = fde_start + num_fdes * 16
        fre_end = fre_start + fre_len
        disjoint = (fde_end <= fre_start or fre_end <= fde_start)
        pcs = []
        attr_sum = 0
        attrs_ok = True
        for i in range(num_fdes):
            fo = fde_start + i * 16
            rel_pc, fsz, func_fre_off = struct.unpack_from("<qII", sf_bytes, fo)
            fn_pc = (sf_addr + fo + rel_pc) if (flags & 0x04) else (sf_addr + rel_pc)
            pcs.append(fn_pc)
            ao = fre_start + func_fre_off
            if ao + 5 > fre_end:
                attrs_ok = False
                break
            nfre, info, info2, rep_sz = struct.unpack_from("<HBBB", sf_bytes, ao)
            attr_sum += nfre
        sorted_ok = all(pcs[i] <= pcs[i + 1] for i in range(len(pcs) - 1))
        sf_ok = (magic == 0xdee2 and ver == 3 and num_fdes > 0 and disjoint and attrs_ok and attr_sum == num_fres and sorted_ok and (flags & 0x01) != 0 and (flags & 0x04) != 0)
        sf_detail = f"magic={magic:#x} ver={ver} fdes={num_fdes} fres={num_fres} attr_sum={attr_sum} sorted={sorted_ok} disjoint={disjoint}"
    check("SFrame V3 structural decode (attr5 + signed PC-rel sorted)", sf_ok, sf_detail)

    # Check `.debug_names` augmentation_string_size alignment (offset 32 in DWARF 5 §6.1.1.4.1 header)
    _, dn_bytes = find_section_bytes(pie_bin, ".debug_names")
    dn_ok = False
    dn_detail = "missing .debug_names"
    if dn_bytes is not None and len(dn_bytes) >= 36:
        import struct
        aug_sz = struct.unpack_from("<I", dn_bytes, 32)[0]
        dn_ok = (aug_sz % 4 == 0 and 36 + aug_sz <= len(dn_bytes))
        dn_detail = f"augmentation_string_size={aug_sz}"
    check("DWARF 5 .debug_names augmentation_string_size % 4 == 0", dn_ok, dn_detail)

    nopie_bin = os.path.join(TMP, "sec_nopie")
    r = run([BIN, "compile", sec_src, "-o", nopie_bin, "--mode=debug", "--no-pie", f"--jobs={BUDGET}"])
    check("--no-pie ET_EXEC & exit==42",
          r.returncode == 0 and "EXEC" in run(["readelf", "-hW", nopie_bin]).stdout.decode() and run([nopie_bin]).returncode == 42)

    sc_src = os.path.join(TMP, "sc.tmznr")
    open(sc_src, "w").write("function big_frame(x: Int64): Int64 { var buf: [2048usize]Int64; buf[0usize] = x; buf[2047usize] = x + 1i64; return buf[0usize] + buf[2047usize]; }\nfunction main(): Int32 { return Int32.truncate(value: big_frame(x: 20i64)); }\n")
    sc_bin = os.path.join(TMP, "sc_bin")
    r = run([BIN, "compile", sc_src, "-o", sc_bin, "--mode=release-safe", f"--jobs={BUDGET}"])
    check("Stack Clash 4 KiB probe + exit==41",
          r.returncode == 0 and re.search(r"\bsub\s+\$0x1000,%rsp\b", run(["objdump", "-d", sc_bin]).stdout.decode()) is not None and run([sc_bin]).returncode == 41)

    can_src = os.path.join(TMP, "canary.tmznr")
    open(can_src, "w").write("import builtin;\nfunction smash_canary(): Int32 { var buf: [8usize]UInt64; buf[0usize] = 1u64; const mp = builtin.ptr_from_addr<UInt64>(addr: builtin.slice_ptr<UInt64>(slice: buf[0usize:8usize])); var i = 0usize; for (i < 16usize) { mp[i] = 0xdeadbeefcafebabeu64; i++; } return 0i32; }\nfunction main(): Int32 { return smash_canary(); }\n")
    # Verify Stack Canary is enabled BY DEFAULT (without --stack-protector) in debug and release-safe,
    # and omitted in release-fast and when --no-stack-protector is passed!
    for cmode in ["debug", "release-safe"]:
        cbin = os.path.join(TMP, f"can_def_{cmode}")
        rc_can = run([BIN, "compile", can_src, "-o", cbin, f"--mode={cmode}", f"--jobs={BUDGET}"])
        cdis = run(["objdump", "-d", cbin]).stdout.decode() if rc_can.returncode == 0 else ""
        check(f"Default Stack Canary ({cmode}: %fs:0x28 + __stack_chk_fail + rc==134)",
              rc_can.returncode == 0 and "%fs:0x28" in cdis and "__stack_chk_fail" in cdis and run([cbin]).returncode == 134)
    cbin_fast = os.path.join(TMP, "can_fast")
    rc_fast = run([BIN, "compile", can_src, "-o", cbin_fast, "--mode=release-fast", f"--jobs={BUDGET}"])
    cbin_off = os.path.join(TMP, "can_off")
    rc_off = run([BIN, "compile", can_src, "-o", cbin_off, "--mode=release-safe", "--no-stack-protector", f"--jobs={BUDGET}"])
    def fn_disasm(elf_p, sym_sub):
        lines = run(["objdump", "-d", elf_p]).stdout.decode().splitlines()
        out_l, active = [], False
        for ln in lines:
            if ln.endswith(">:"):
                active = sym_sub in ln
            if active:
                out_l.append(ln)
        return "\n".join(out_l)
    check("Stack Canary omitted in release-fast & --no-stack-protector",
          rc_fast.returncode == 0 and rc_off.returncode == 0
          and "%fs:0x28" not in fn_disasm(cbin_fast, "smash_ucanary")
          and "%fs:0x28" not in fn_disasm(cbin_off, "smash_ucanary"))

    gc_src = os.path.join(TMP, "gc.tmznr")
    open(gc_src, "w").write('function dead_func(): Int32 { const s = "DEAD_PAYLOAD_SHOULD_BE_STRIPPED_99999"; return Int32.truncate(value: len(value: s)); }\nfunction live_func(): Int32 { return 7i32; }\nfunction main(): Int32 { return live_func() - 7i32; }\n')
    gc_bin = os.path.join(TMP, "gc_bin")
    r = run([BIN, "compile", gc_src, "-o", gc_bin, "--mode=release-safe", "--gc-sections", f"--jobs={BUDGET}"])
    gc_syms = run(["readelf", "-sW", gc_bin]).stdout.decode()
    check("--gc-sections strips dead rodata & dead_func code",
          r.returncode == 0
          and b"DEAD_PAYLOAD_SHOULD_BE_STRIPPED_99999" not in open(gc_bin, "rb").read()
          and "dead_func" not in gc_syms
          and run([gc_bin]).returncode == 0)

    # Safe ICF + SHF_MERGE string tail-merging + .eh_frame CIE deduplication gate
    icf_src = os.path.join(TMP, "icf_merge.tmznr")
    open(icf_src, "w").write(
        '@noinline\nfunction icf_fold_a(x: Int32): Int32 { return x * 13i32 + 7i32; }\n'
        '@noinline\nfunction icf_fold_b(x: Int32): Int32 { return x * 13i32 + 7i32; }\n'
        '@noinline\nfunction icf_addr_a(x: Int32): Int32 { return x * 19i32 + 3i32; }\n'
        '@noinline\nfunction icf_addr_b(x: Int32): Int32 { return x * 19i32 + 3i32; }\n'
        'function call_fn(f: function(x: Int32): Int32, v: Int32): Int32 { return f(x: v); }\n'
        'function main(): Int32 {\n'
        '    const s1 = "temzunari_tail_merge_anchor";\n'
        '    const s2 = "tail_merge_anchor";\n'
        '    const r = icf_fold_a(x: 1i32) + icf_fold_b(x: 1i32) + call_fn(f: icf_addr_a, v: 1i32) - call_fn(f: icf_addr_b, v: 1i32);\n'
        '    return r + Int32.truncate(value: len(value: s1) - len(value: s2)) - 50i32;\n'
        '}\n'
    )
    icf_bin = os.path.join(TMP, "icf_bin")
    r_icf = run([BIN, "compile", icf_src, "-o", icf_bin, "--mode=release-safe", "--sframe", f"--jobs={BUDGET}"])
    icf_syms_txt = run(["readelf", "-sW", icf_bin]).stdout.decode() if r_icf.returncode == 0 else ""
    def find_sym_va(txt, sub):
        for ln in txt.splitlines():
            parts = ln.split()
            if len(parts) >= 8 and sub in parts[-1]:
                try:
                    return int(parts[1], 16)
                except ValueError:
                    pass
        return None
    va_fa = find_sym_va(icf_syms_txt, "icf_ufold_ua")
    va_fb = find_sym_va(icf_syms_txt, "icf_ufold_ub")
    va_aa = find_sym_va(icf_syms_txt, "icf_uaddr_ua")
    va_ab = find_sym_va(icf_syms_txt, "icf_uaddr_ub")
    icf_frames = run(["readelf", "--debug-dump=frames", icf_bin]).stdout.decode() if r_icf.returncode == 0 else ""
    cie_headers = [ln for ln in icf_frames.splitlines() if " CIE" in ln and ln.strip().endswith("CIE")]
    icf_raw = open(icf_bin, "rb").read() if r_icf.returncode == 0 else b""
    tail_count = icf_raw.count(b"tail_merge_anchor")
    check("Safe ICF (non-addr folded, addr distinct) + SHF_MERGE tail-merge + 1 CIE",
          r_icf.returncode == 0
          and va_fa is not None and va_fa == va_fb
          and va_aa is not None and va_ab is not None and va_aa != va_ab
          and len(cie_headers) == 1
          and tail_count == 1
          and run([icf_bin]).returncode == 0,
          f"fold=({va_fa},{va_fb}) addr=({va_aa},{va_ab}) cies={len(cie_headers)} tail_count={tail_count}")

    sd_bin = os.path.join(TMP, "sd_bin")
    sd_dbg = os.path.join(TMP, "sd_bin.debug")
    r = run([BIN, "compile", sec_src, "-o", sd_bin, "--mode=release-safe", "-g", f"--split-debug={sd_dbg}", f"--remap-path-prefix={TMP}=/remapped", f"--jobs={BUDGET}"])
    check("--split-debug + .gnu_debuglink + --remap-path-prefix",
          r.returncode == 0
          and ".gnu_debuglink" in run(["readelf", "-SW", sd_bin]).stdout.decode()
          and ".debug_info" not in run(["readelf", "-SW", sd_bin]).stdout.decode()
          and os.path.exists(sd_dbg)
          and TMP.encode() not in open(sd_dbg, "rb").read()
          and b"/remapped" in open(sd_dbg, "rb").read())

    ar1, ar2 = os.path.join(TMP, "a1.a"), os.path.join(TMP, "a2.a")
    r1 = run([BIN, "compile", sec_src, "-o", ar1, "--emit=archive", "--mode=release-safe", f"--jobs={BUDGET}"])
    r2 = run([BIN, "compile", sec_src, "-o", ar2, "--emit=archive", "--mode=release-safe", "--jobs=1"])
    check("Deterministic .a archive (--jobs=N == --jobs=1)", r1.returncode == 0 and r2.returncode == 0 and open(ar1, "rb").read() == open(ar2, "rb").read())

    esc_src = os.path.join(TMP, "esc.tmznr")
    open(esc_src, "w").write("public function bad_escape(): *const Int32 { var x: Int32 = 42i32; return &x; }\n")
    r = run([BIN, "check", esc_src])
    check("Library check E0325 escape analysis", r.returncode != 0 and "E0325" in (r.stdout + r.stderr).decode())

    # Cross-mode optimizer & codegen differential stress gate (debug vs release-safe vs release-fast)
    diff_src = os.path.join(TMP, "diff_stress.tmznr")
    open(diff_src, "w").write("""type Pair struct {
    a: UInt64
    b: Int64
}
@inline
function mix_step(p: *Pair, k: UInt64, flag: Bool): UInt64 {
    const inv = (k ^ 0x9e3779b97f4a7c15u64).wrapping_add(other: 0x1020304050607080u64);
    if (flag) {
        p.a = (p.a ^ inv).wrapping_mul(other: 0x2545f4914f6cdd1du64);
        p.b = p.b + Int64.truncate(value: k & 15u64) - 7i64;
    } else {
        p.a = (p.a.wrapping_add(other: inv >> 3u64)) ^ (p.a << 7u64);
        p.b = (p.b * 3i64) - Int64.truncate(value: (k >> 1u64) & 7u64);
    }
    if (p.b > 100000i64 || p.b < -100000i64) {
        p.b = p.b / 7i64;
    }
    return p.a ^ UInt64.bit_cast(value: p.b);
}
@noinline
function outer_kernel(seed: UInt64): UInt64 {
    var ring: [16usize]UInt64;
    var i = 0usize;
    for (i < 16usize) {
        ring[i] = seed.wrapping_add(other: UInt64(value: i) * 131u64);
        i++;
    }
    var st = Pair(a: seed ^ 0xfeedfacecafebeefu64, b: 17i64);
    var round = 0usize;
    var acc = 0u64;
    for (round < 24usize) {
        var j = 0usize;
        for (j < 16usize) {
            const v = mix_step(p: &st, k: ring[j] ^ UInt64(value: round), flag: ((round + j) & 1usize) == 0usize);
            ring[j] = v ^ (ring[(j + 5usize) & 15usize] >> 5u64);
            acc = acc.wrapping_add(other: ring[j]);
            j++;
        }
        round++;
    }
    return acc ^ st.a ^ UInt64.bit_cast(value: st.b);
}
function main(): Int32 {
    const h1 = outer_kernel(seed: 1u64);
    const h2 = outer_kernel(seed: 0x123456789abcdef0u64);
    const combined = h1 ^ h2.wrapping_mul(other: 31u64);
    return Int32.truncate(value: combined & 0x3fu64);
}
""")
    diff_rcs = {}
    diff_err = ""
    diff_ok = True
    for dm in ["debug", "release-safe", "release-fast"]:
        dbin = os.path.join(TMP, f"diff_{dm}")
        rc_c = run([BIN, "compile", diff_src, "-o", dbin, f"--mode={dm}", f"--jobs={BUDGET}"])
        if rc_c.returncode != 0:
            diff_ok = False
            diff_err = (rc_c.stdout + rc_c.stderr).decode("utf-8", "replace")[:240]
            break
        rr_d = run([dbin])
        diff_rcs[dm] = (rr_d.returncode, rr_d.stdout)
    vals_d = list(diff_rcs.values())
    diff_ok = diff_ok and len(vals_d) == 3 and vals_d[0] == vals_d[1] == vals_d[2] and 0 <= vals_d[0][0] < 64
    check("Cross-mode optimizer differential stress gate (debug == release-safe == release-fast)", diff_ok, diff_err or str({k: v[0] for k, v in diff_rcs.items()}))

    loc_src = os.path.join(TMP, "big50k.tmznr")
    with open(loc_src, "w") as f:
        for i in range(2500):
            f.write(f"function f_{i}(x: Int64): Int64 {{\n")
            for k in range(17):
                f.write(f"    var v{k} = x + {i + k}i64;\n")
            f.write("    return (v0 + v16) & 0xffi64;\n}\n")
        f.write("function main(): Int32 {\n    var acc: Int64 = 0i64;\n")
        for i in range(0, 2500, 25):
            f.write(f"    acc += f_{i}(x: {i}i64);\n")
        f.write("    return if (acc >= 0i64) { 0i32 } else { 1i32 };\n}\n")
    big_bin = os.path.join(TMP, "big50k_bin")
    t0 = time.monotonic()
    r = run([BIN, "compile", loc_src, "-o", big_bin, "--mode=release-safe", f"--jobs={BUDGET}"])
    dt = time.monotonic() - t0
    check("50k LOC compile <= 60s + exit==0", r.returncode == 0 and dt <= 60.0 and run([big_bin]).returncode == 0, f"{dt:.2f}s")

    # 5,000-function synthetic compile + link scalability & peak RSS regression gate
    fn5k_src = os.path.join(TMP, "synth5k.tmznr")
    with open(fn5k_src, "w") as f:
        for i in range(5000):
            prev_call = f"fn_{i - 1}(x: x ^ {i}i64)" if (i > 0 and i % 5 != 0) else f"(x + {i}i64)"
            f.write(
                f"function fn_{i}(x: Int64): Int64 {{\n"
                f"    var a = {prev_call};\n"
                f"    var b = (a ^ 0x55i64) + {(i & 31) + 1}i64;\n"
                f"    return (a + b) & 0x7fffi64;\n"
                f"}}\n"
            )
        f.write("function main(): Int32 {\n    var acc: Int64 = 0i64;\n")
        for i in range(4, 5000, 25):
            f.write(f"    acc = (acc + fn_{i}(x: {i}i64)) & 0xffffi64;\n")
        f.write("    return if (acc >= 0i64) { 0i32 } else { 1i32 };\n}\n")
    fn5k_bin = os.path.join(TMP, "synth5k_bin")
    import threading
    t0_5k = time.monotonic()
    p5k = subprocess.Popen([BIN, "compile", fn5k_src, "-o", fn5k_bin, "--mode=release-safe", "-g", "--sframe", f"--jobs={BUDGET}"],
                           stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    peak_kb = [0]
    def poll_rss():
        st_path = f"/proc/{p5k.pid}/status"
        while p5k.poll() is None:
            try:
                for ln in open(st_path):
                    if ln.startswith(("VmHWM:", "VmRSS:")):
                        kb = int(ln.split()[1])
                        if kb > peak_kb[0]:
                            peak_kb[0] = kb
            except OSError:
                break
            time.sleep(0.02)
    mon = threading.Thread(target=poll_rss, daemon=True)
    mon.start()
    out5k, err5k = p5k.communicate(timeout=90)
    mon.join(timeout=1.0)
    dt_5k = time.monotonic() - t0_5k
    peak_mib = peak_kb[0] / 1024.0
    check("5,000-function compile+link (-g --sframe) <= 60s & peak RSS <= 2048 MiB",
          p5k.returncode == 0 and dt_5k <= 60.0 and peak_mib <= 2048.0 and run([fn5k_bin]).returncode == 0,
          f"{dt_5k:.2f}s, peak_rss={peak_mib:.1f} MiB")

    # Full 34-module `std/*.tmznr` 3-layer dependency boundary verification (Core 16, Alloc 4, OS/IO 14)
    import glob as _glob
    CORE_MODS = {
        "atomic", "bits", "core", "encoding", "hash", "iter", "macro", "math",
        "mmio", "option", "parse", "rand", "range", "result", "toml", "utf8",
    }
    ALLOC_MODS = {"mem", "path", "slices", "collections"}
    OS_MODS = {
        "cli", "fmt", "fs", "heap", "io", "json", "net", "os",
        "process", "start", "sync", "testing", "thread", "time",
    }
    ALL_KNOWN_MODS = CORE_MODS | ALLOC_MODS | OS_MODS
    discovered_mods = {os.path.splitext(os.path.basename(p))[0] for p in _glob.glob("std/*.tmznr")}
    unclassified = sorted(discovered_mods ^ ALL_KNOWN_MODS)
    layer_violations = []
    if unclassified:
        layer_violations.append(("unclassified_or_missing_std_mods", unclassified))
    for mod in sorted(discovered_mods):
        src_txt = open(f"std/{mod}.tmznr", encoding="utf-8").read()
        imps = re.findall(r"^\s*import\s+([A-Za-z0-9_.]+)\s*;", src_txt, flags=re.MULTILINE)
        for imp in imps:
            if imp == "builtin":
                continue
            if not imp.startswith("std."):
                layer_violations.append((mod, f"non-std import {imp}"))
                continue
            dep = imp.split(".", 1)[1]
            if mod in CORE_MODS and dep not in CORE_MODS:
                layer_violations.append((mod, f"Core Layer imported non-Core {imp}"))
            elif mod in ALLOC_MODS and dep not in (CORE_MODS | ALLOC_MODS):
                layer_violations.append((mod, f"Alloc Layer imported OS/IO {imp}"))
            elif dep not in ALL_KNOWN_MODS:
                layer_violations.append((mod, f"unknown std dependency {imp}"))
    check("Full 34-module std 3-layer boundary (Core 16 / Alloc 4 / OS 14)",
          len(layer_violations) == 0,
          f"{len(discovered_mods)} modules verified" if not layer_violations else str(layer_violations))

    def frame(obj):
        b = json.dumps(obj).encode("utf-8")
        return f"Content-Length: {len(b)}\r\n\r\n".encode("ascii") + b
    lsp_doc_uri = "file:///tmp/lsp_verify.tmznr"
    lsp_doc_txt = (
        "import std.io;\n"
        "function add(a: Int32, b: Int32): Int32 { return a + b; }\n"
        "function broken(): Int32 { return missing_ident_xyz; }\n"
    )
    msgs = b"".join([
        frame({"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {"processId": None, "rootUri": None, "capabilities": {}}}),
        frame({"jsonrpc": "2.0", "method": "initialized", "params": {}}),
        frame({"jsonrpc": "2.0", "method": "textDocument/didOpen", "params": {"textDocument": {"uri": lsp_doc_uri, "languageId": "temzunari", "version": 1, "text": lsp_doc_txt}}}),
        frame({"jsonrpc": "2.0", "id": 2, "method": "textDocument/hover", "params": {"textDocument": {"uri": lsp_doc_uri}, "position": {"line": 1, "character": 10}}}),
        frame({"jsonrpc": "2.0", "id": 3, "method": "textDocument/completion", "params": {"textDocument": {"uri": lsp_doc_uri}, "position": {"line": 1, "character": 50}}}),
        frame({"jsonrpc": "2.0", "id": 4, "method": "textDocument/definition", "params": {"textDocument": {"uri": lsp_doc_uri}, "position": {"line": 0, "character": 11}}}),
        frame({"jsonrpc": "2.0", "id": 5, "method": "textDocument/documentSymbol", "params": {"textDocument": {"uri": lsp_doc_uri}}}),
        frame({"jsonrpc": "2.0", "method": "$/cancelRequest", "params": {"id": 999}}),
        frame({"jsonrpc": "2.0", "id": 6, "method": "shutdown", "params": None}),
        frame({"jsonrpc": "2.0", "method": "exit", "params": None}),
    ])
    lr = run([LSP], input_bytes=msgs)
    lraw = lr.stdout
    lsp_msgs = {}
    lsp_notifs = []
    pos = 0
    while pos < len(lraw):
        hdr_end = lraw.find(b"\r\n\r\n", pos)
        if hdr_end == -1:
            break
        hdr_txt = lraw[pos:hdr_end].decode("ascii", errors="replace")
        cl = 0
        for line in hdr_txt.splitlines():
            if line.lower().startswith("content-length:"):
                cl = int(line.split(":", 1)[1].strip())
        body_start = hdr_end + 4
        body_end = body_start + cl
        if body_end > len(lraw):
            break
        obj = json.loads(lraw[body_start:body_end].decode("utf-8"))
        if "id" in obj:
            lsp_msgs[obj["id"]] = obj
        else:
            lsp_notifs.append(obj)
        pos = body_end

    pub_diags = [n for n in lsp_notifs if n.get("method") == "textDocument/publishDiagnostics"]
    diag_has_err = any(len(n.get("params", {}).get("diagnostics", [])) >= 1 for n in pub_diags)
    hover_txt = json.dumps(lsp_msgs.get(2, {}).get("result", {}))
    comp_res = lsp_msgs.get(3, {}).get("result")
    comp_items = comp_res.get("items", []) if isinstance(comp_res, dict) else (comp_res if isinstance(comp_res, list) else [])
    def_res = lsp_msgs.get(4, {}).get("result")
    def_uri = ""
    if isinstance(def_res, dict):
        def_uri = def_res.get("uri", "")
    elif isinstance(def_res, list) and def_res:
        def_uri = def_res[0].get("uri", "")
    def_path = def_uri[len("file://"):] if def_uri.startswith("file://") else ""
    def_disk_ok = def_path.endswith("/std/io.tmznr") and os.path.isfile(def_path)
    syms_txt = json.dumps(lsp_msgs.get(5, {}).get("result", []))

    lsp_ok = (
        lr.returncode == 0
        and all(i in lsp_msgs and "error" not in lsp_msgs[i] for i in (1, 2, 3, 4, 5, 6))
        and diag_has_err
        and "add" in hover_txt and "Int32" in hover_txt
        and len(comp_items) >= 1
        and def_disk_ok
        and "add" in syms_txt and "broken" in syms_txt
    )
    check("temzunari-lsp expanded JSON-RPC E2E (diagnostics, hover, completion, std definition, symbols, cancel)",
          lsp_ok,
          f"def_uri={def_uri} comp={len(comp_items)}" if lsp_ok else f"notifs={pub_diags} msgs={lsp_msgs}")

    if fails:
        sys.exit(1)
finally:
    shutil.rmtree(TMP, ignore_errors=True)
PYEOF

printf '==> [6/6] Verifying examples/tmz-kvs (tests across 3 modes in parallel, benchmarks, live server smoke)\n'
python3 - "${BIN}" "${BUDGET_JOBS}" <<'PYEOF'
import concurrent.futures, subprocess, sys

BIN = sys.argv[1]
budget = max(1, int(sys.argv[2]))
modes = ["debug", "release-safe", "release-fast"]
outer = min(3, budget)
inner = max(1, budget // outer)

def run_mode(m):
    r = subprocess.run([BIN, "test", "examples/tmz-kvs", f"--mode={m}", f"--jobs={inner}"], capture_output=True, text=True)
    return (m, r.returncode, r.stdout + r.stderr)

with concurrent.futures.ThreadPoolExecutor(max_workers=outer) as ex:
    for m, rc, out in ex.map(run_mode, modes):
        if rc == 0:
            print(f"  [PASS] tmz-kvs tests ({m})")
        else:
            print(f"  [FAIL] tmz-kvs tests ({m}) rc={rc}\n{out}")
            sys.exit(1)
PYEOF

printf '  -> tmz-kvs benchmarks\n'
"${BIN}" bench examples/tmz-kvs --jobs="${BUDGET_JOBS}"

if [ "${SKIP_FUZZ}" != "1" ]; then
	run_parallel_fuzz_suite "${BIN}" "${BUDGET_JOBS}" "${FUZZ_ITERS}"
else
	printf '  -> skipping fuzz smoke (--skip-fuzz / SKIP_FUZZ=1)\n'
fi

printf '  -> editors JSON & Tree-sitter query hygiene\n'
python3 - <<'PYEOF'
import json, os, sys
for path, req_keys in [
    ("editors/vscode/syntaxes/temzunari.tmLanguage.json", ["scopeName", "patterns", "repository"]),
    ("editors/vscode/language-configuration.json", ["comments", "brackets"]),
]:
    with open(path, "r", encoding="utf-8") as f:
        obj = json.load(f)
    for k in req_keys:
        if k not in obj:
            print(f"  [FAIL] {path} missing key {k}")
            sys.exit(1)
for scm in ["highlights.scm", "locals.scm", "indents.scm", "folds.scm", "textobjects.scm"]:
    p = os.path.join("editors/tree-sitter-temzunari/queries", scm)
    with open(p, "r", encoding="utf-8") as f:
        text = f.read()
    depth = 0
    in_str = False
    esc = False
    in_cmt = False
    for ch in text:
        if in_cmt:
            if ch == "\n": in_cmt = False
            continue
        if in_str:
            if esc: esc = False
            elif ch == "\\": esc = True
            elif ch == '"': in_str = False
            continue
        if ch == ";": in_cmt = True
        elif ch == '"': in_str = True
        elif ch == "(": depth += 1
        elif ch == ")":
            depth -= 1
            if depth < 0:
                print(f"  [FAIL] unbalanced ')' in {p}")
                sys.exit(1)
    if depth != 0 or in_str:
        print(f"  [FAIL] unbalanced parens/string in {p} depth={depth} in_str={in_str}")
        sys.exit(1)
print("  [OK] editors JSON & Tree-sitter query checks passed")
PYEOF

KVS_TMP="$(mktemp -d "${TMPDIR:-/tmp}/tmz-kvs-smoke-XXXXXX")"
trap 'rm -rf "${KVS_TMP}"' EXIT INT TERM
"${BIN}" build examples/tmz-kvs/packages/server -o "${KVS_TMP}/tmz-kvs-server" --mode=release-fast --jobs="${BUDGET_JOBS}"
python3 - "${KVS_TMP}/tmz-kvs-server" "${KVS_TMP}/test.wal" <<'PYEOF'
import os, socket, subprocess, sys, time
srv, wal = sys.argv[1], sys.argv[2]
s = socket.socket()
s.bind(("127.0.0.1", 0))
port = s.getsockname()[1]
s.close()
proc = subprocess.Popen([srv, "--host", "127.0.0.1", "--port", str(port), "--wal", wal, "--workers", "2"],
                        stdout=subprocess.PIPE, stderr=subprocess.PIPE)
try:
    ready = False
    for _ in range(50):
        assert proc.poll() is None, f"tmz-kvs exited early rc={proc.returncode} err={proc.stderr.read()!r}"
        try:
            c = socket.create_connection(("127.0.0.1", port), timeout=0.2)
            c.close()
            ready = True
            break
        except OSError:
            time.sleep(0.05)
    assert ready, "tmz-kvs failed to accept connections within timeout"
    c = socket.create_connection(("127.0.0.1", port), timeout=2)
    c.sendall(b"*3\r\n$3\r\nSET\r\n$4\r\nping\r\n$4\r\npong\r\n")
    r1 = c.recv(4096)
    c.sendall(b"*2\r\n$3\r\nGET\r\n$4\r\nping\r\n")
    r2 = c.recv(4096)
    c.close()
    assert b"+OK" in r1 and b"pong" in r2, f"RESP failed: {r1} {r2}"
    c = socket.create_connection(("127.0.0.1", port), timeout=2)
    c.sendall(b"GET /kv/ping HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n")
    chunks = []
    while True:
        ch = c.recv(4096)
        if not ch:
            break
        chunks.append(ch)
    hr = b"".join(chunks)
    c.close()
    assert b"200 OK" in hr and b"pong" in hr, f"HTTP failed: {hr}"
    assert os.path.exists(wal) and os.path.getsize(wal) > 0
    print("  [PASS] live tmz-kvs RESP2 + HTTP/1.1 + WAL smoke")
finally:
    proc.terminate()
    try: proc.wait(timeout=3)
    except subprocess.TimeoutExpired: proc.kill()
PYEOF

verify_prebuilt_unchanged
printf '==> ALL SELF-HOSTED VERIFICATION GATES PASSED!\n'
