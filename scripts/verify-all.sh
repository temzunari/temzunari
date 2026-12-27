#!/bin/sh
# Comprehensive pure-Temzunari self-hosted verification suite (zero Go required).
# Verifies:
#   1. Zero Go files in worktree
#   2. 3-stage bit-for-bit fixed point for both `temzunari` and `temzunari-lsp`
#   3. All 14 workspace package unit tests
#   4. All 116 E2E tests across debug, release-safe, and release-fast
#   5. Security, DWARF 5, .eh_frame, .sframe V3, --gc-sections, --split-debug,
#      --remap-path-prefix, deterministic .a archive, E0325 escape check,
#      50k LOC compile speed (<= 60s), std 3-layer boundary, and LSP JSON-RPC smoke
#   6. examples/tmz-kvs 14/14 tests (all 3 modes), benchmarks, and live TCP/HTTP/RESP smoke
set -eu

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "${REPO_ROOT}"

SEED="${TEMZUNARI_BOOTSTRAP:-}"
if [ -z "${SEED}" ]; then
	if [ -x "${REPO_ROOT}/target/temzunari" ]; then
		SEED="${REPO_ROOT}/target/temzunari"
	else
		SEED="$("${REPO_ROOT}/scripts/fetch-bootstrap.sh")"
	fi
fi
SKIP_PACKAGE_TESTS="${SKIP_PACKAGE_TESTS:-${SKIP_CRATE_TESTS:-0}}"

printf '==> [1/6] Checking zero-Go worktree hygiene\n'
GO_FOUND="$(find . -maxdepth 4 \( -name '*.go' -o -name 'go.mod' -o -name 'go.sum' -o -name '.golangci.yml' \) | sort)"
if [ -n "${GO_FOUND}" ]; then
	printf 'ERROR: unexpected Go files in self-hosted worktree:\n%s\n' "${GO_FOUND}" >&2
	exit 1
fi
printf '  [OK] Zero Go files in worktree\n'

printf '==> [2/6] Running 3-stage self-hosting fixed-point bootstrap\n'
./scripts/bootstrap.sh --seed "${SEED}" --out-dir "${REPO_ROOT}/target"
BIN="${REPO_ROOT}/target/temzunari"
LSP="${REPO_ROOT}/target/temzunari-lsp"

if [ "${SKIP_PACKAGE_TESTS}" != "1" ]; then
	printf '==> [3/6] Running all 14 workspace package unit test suites (parallel)\n'
	python3 - "${BIN}" <<'PYEOF'
import concurrent.futures, glob, os, subprocess, sys
BIN = sys.argv[1]
pkgs = sorted(p for p in glob.glob("packages/*") if os.path.isdir(p))
workers = max(1, min(os.cpu_count() or 4, len(pkgs)))
def run_pkg(p):
    r = subprocess.run([BIN, "test", p, "--mode=release-safe"], capture_output=True, text=True)
    return (p, r.returncode, r.stdout + r.stderr)
failed = []
with concurrent.futures.ThreadPoolExecutor(max_workers=workers) as ex:
    for p, rc, out in ex.map(run_pkg, pkgs):
        if rc == 0:
            print(f"  [PASS] {p}")
        else:
            print(f"  [FAIL] {p} (rc={rc})\n{out}")
            failed.append(p)
if failed:
    sys.exit(1)
PYEOF
else
	printf '==> [3/6] Skipping package unit tests (SKIP_PACKAGE_TESTS=1)\n'
fi

printf '==> [4/6] Running all E2E tests across debug, release-safe, release-fast\n'
python3 - "${BIN}" <<'PYEOF'
import concurrent.futures, glob, os, re, subprocess, sys, tempfile

BIN = sys.argv[1]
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
        return ("skip_nodir", path, mode, "")
    if has_trap and mode == "release-fast":
        return ("skip", path, mode, "")
    with tempfile.NamedTemporaryFile(prefix="e2e_", delete=False) as tf:
        outp = tf.name
    try:
        r = subprocess.run([BIN, "compile", path, "-o", outp, f"--mode={mode}"],
                           capture_output=True, text=True, timeout=30)
        if kind == "CompileError":
            if r.returncode == 0:
                return ("fail", path, mode, f"expected compile error {exp}, got success")
            combined = r.stdout + r.stderr
            for want in exp:
                if want not in combined:
                    return ("fail", path, mode, f"missing {want!r} in {combined!r}")
            return ("pass", path, mode, "")
        if r.returncode != 0:
            return ("fail", path, mode, f"compile failed rc={r.returncode}: {(r.stdout+r.stderr)[:200]}")
        rr = subprocess.run([outp], capture_output=True, text=True, timeout=20)
        if has_trap:
            if rr.returncode not in (-4, -8):
                return ("fail", path, mode, f"expected trap signal (SIGILL=-4 or SIGFPE=-8), got rc={rr.returncode}")
            if exp:
                want = "\n".join(exp) + "\n"
                if rr.stdout != want:
                    return ("fail", path, mode, f"trap stdout got={rr.stdout!r} want={want!r}")
            return ("pass", path, mode, "")
        want = "\n".join(exp) + ("\n" if exp else "")
        if rr.returncode != 0 or rr.stdout != want:
            return ("fail", path, mode, f"rc={rr.returncode} got={rr.stdout!r} want={want!r}")
        return ("pass", path, mode, "")
    finally:
        if os.path.exists(outp):
            os.unlink(outp)

modes = ["debug", "release-safe", "release-fast"]
jobs = [(f, m) for m in modes for f in files]
workers = max(1, os.cpu_count() or 4)
with concurrent.futures.ThreadPoolExecutor(max_workers=workers) as ex:
    res = list(ex.map(run_one, jobs))
for mode in modes:
    mres = [r for r in res if r[2] == mode]
    passed = sum(1 for s, *_ in mres if s == "pass")
    failed = [(p, msg) for s, p, _, msg in mres if s == "fail"]
    nodir = [p for s, p, _, _ in mres if s == "skip_nodir"]
    note = f" ({len(nodir)} helper/no-directive files)" if nodir else ""
    print(f"  [{mode}] {passed}/{passed+len(failed)} PASS, {len(failed)} FAIL{note}")
    if failed:
        for p, msg in failed:
            print(f"    FAIL {p}: {msg}")
        sys.exit(1)
PYEOF

printf '==> [5/6] Running security, DWARF 5, .eh_frame, .sframe V3, GC, 50k LOC, and LSP gates\n'
python3 - "${BIN}" "${LSP}" <<'PYEOF'
import json, os, re, shutil, subprocess, sys, tempfile, time

BIN, LSP = sys.argv[1], sys.argv[2]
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
    r = run([BIN, "compile", sec_src, "-o", pie_bin, "--mode=release-safe", "-g", "--sframe"])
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
    r = run([BIN, "compile", sec_src, "-o", nopie_bin, "--mode=debug", "--no-pie"])
    check("--no-pie ET_EXEC & exit==42",
          r.returncode == 0 and "EXEC" in run(["readelf", "-hW", nopie_bin]).stdout.decode() and run([nopie_bin]).returncode == 42)

    sc_src = os.path.join(TMP, "sc.tmznr")
    open(sc_src, "w").write("function big_frame(x: Int64): Int64 { var buf: [2048usize]Int64; buf[0usize] = x; buf[2047usize] = x + 1i64; return buf[0usize] + buf[2047usize]; }\nfunction main(): Int32 { return Int32.truncate(value: big_frame(x: 20i64)); }\n")
    sc_bin = os.path.join(TMP, "sc_bin")
    r = run([BIN, "compile", sc_src, "-o", sc_bin, "--mode=release-safe"])
    check("Stack Clash 4 KiB probe + exit==41",
          r.returncode == 0 and re.search(r"\bsub\s+\$0x1000,%rsp\b", run(["objdump", "-d", sc_bin]).stdout.decode()) is not None and run([sc_bin]).returncode == 41)

    can_src = os.path.join(TMP, "canary.tmznr")
    open(can_src, "w").write("import builtin;\nfunction smash_canary(): Int32 { var buf: [8usize]UInt64; buf[0usize] = 1u64; const mp = builtin.ptr_from_addr<UInt64>(addr: builtin.slice_ptr<UInt64>(slice: buf[0usize:8usize])); var i = 0usize; for (i < 16usize) { mp[i] = 0xdeadbeefcafebabeu64; i++; } return 0i32; }\nfunction main(): Int32 { return smash_canary(); }\n")
    can_bin = os.path.join(TMP, "can_bin")
    r = run([BIN, "compile", can_src, "-o", can_bin, "--mode=release-safe", "--stack-protector"])
    check("Stack Protector Canary smash abort (rc==134)", r.returncode == 0 and run([can_bin]).returncode == 134)

    gc_src = os.path.join(TMP, "gc.tmznr")
    open(gc_src, "w").write('function dead_func(): Int32 { const s = "DEAD_PAYLOAD_SHOULD_BE_STRIPPED_99999"; return Int32.truncate(value: len(value: s)); }\nfunction live_func(): Int32 { return 7i32; }\nfunction main(): Int32 { return live_func() - 7i32; }\n')
    gc_bin = os.path.join(TMP, "gc_bin")
    r = run([BIN, "compile", gc_src, "-o", gc_bin, "--mode=release-safe", "--gc-sections"])
    gc_syms = run(["readelf", "-sW", gc_bin]).stdout.decode()
    check("--gc-sections strips dead rodata & dead_func code",
          r.returncode == 0
          and b"DEAD_PAYLOAD_SHOULD_BE_STRIPPED_99999" not in open(gc_bin, "rb").read()
          and "dead_func" not in gc_syms
          and run([gc_bin]).returncode == 0)

    sd_bin = os.path.join(TMP, "sd_bin")
    sd_dbg = os.path.join(TMP, "sd_bin.debug")
    r = run([BIN, "compile", sec_src, "-o", sd_bin, "--mode=release-safe", "-g", f"--split-debug={sd_dbg}", f"--remap-path-prefix={TMP}=/remapped"])
    check("--split-debug + .gnu_debuglink + --remap-path-prefix",
          r.returncode == 0
          and ".gnu_debuglink" in run(["readelf", "-SW", sd_bin]).stdout.decode()
          and ".debug_info" not in run(["readelf", "-SW", sd_bin]).stdout.decode()
          and os.path.exists(sd_dbg)
          and TMP.encode() not in open(sd_dbg, "rb").read()
          and b"/remapped" in open(sd_dbg, "rb").read())

    ar1, ar2 = os.path.join(TMP, "a1.a"), os.path.join(TMP, "a2.a")
    r1 = run([BIN, "compile", sec_src, "-o", ar1, "--emit=archive", "--mode=release-safe"])
    r2 = run([BIN, "compile", sec_src, "-o", ar2, "--emit=archive", "--mode=release-safe"])
    check("Deterministic .a archive", r1.returncode == 0 and r2.returncode == 0 and open(ar1, "rb").read() == open(ar2, "rb").read())

    esc_src = os.path.join(TMP, "esc.tmznr")
    open(esc_src, "w").write("public function bad_escape(): *const Int32 { var x: Int32 = 42i32; return &x; }\n")
    r = run([BIN, "check", esc_src])
    check("Library check E0325 escape analysis", r.returncode != 0 and "E0325" in (r.stdout + r.stderr).decode())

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
    r = run([BIN, "compile", loc_src, "-o", big_bin, "--mode=release-safe"])
    dt = time.monotonic() - t0
    check("50k LOC compile <= 60s + exit==0", r.returncode == 0 and dt <= 60.0 and run([big_bin]).returncode == 0, f"{dt:.2f}s")

    core_mods = ["std/option.tmznr", "std/result.tmznr", "std/slices.tmznr", "std/hash.tmznr", "std/encoding.tmznr", "std/parse.tmznr"]
    bad = [
        (cm, fb)
        for cm in core_mods if os.path.exists(cm)
        for fb in ["import std.os", "import std.fs", "import std.net", "import std.process", "import std.thread", "import std.heap"]
        if fb in open(cm).read()
    ]
    check("std 3-layer boundary", len(bad) == 0, str(bad))

    def frame(obj):
        b = json.dumps(obj).encode("utf-8")
        return f"Content-Length: {len(b)}\r\n\r\n".encode("ascii") + b
    msgs = b"".join([
        frame({"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {"processId": None, "rootUri": None, "capabilities": {}}}),
        frame({"jsonrpc": "2.0", "method": "initialized", "params": {}}),
        frame({"jsonrpc": "2.0", "method": "textDocument/didOpen", "params": {"textDocument": {"uri": "file:///tmp/d.tmznr", "languageId": "temzunari", "version": 1, "text": "function add(a: Int32, b: Int32): Int32 { return a + b; }\n"}}}),
        frame({"jsonrpc": "2.0", "id": 2, "method": "textDocument/hover", "params": {"textDocument": {"uri": "file:///tmp/d.tmznr"}, "position": {"line": 0, "character": 10}}}),
        frame({"jsonrpc": "2.0", "id": 3, "method": "shutdown", "params": None}),
        frame({"jsonrpc": "2.0", "method": "exit", "params": None}),
    ])
    lr = run([LSP], input_bytes=msgs)
    lraw = lr.stdout
    lsp_msgs = {}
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
        pos = body_end
    lsp_ok = (
        lr.returncode == 0
        and 1 in lsp_msgs and "error" not in lsp_msgs[1] and lsp_msgs[1].get("result") is not None
        and 2 in lsp_msgs and "error" not in lsp_msgs[2] and lsp_msgs[2].get("result") is not None
        and 3 in lsp_msgs and "error" not in lsp_msgs[3]
    )
    check("temzunari-lsp JSON-RPC smoke (no error responses)", lsp_ok, str(lsp_msgs))

    if fails:
        sys.exit(1)
finally:
    shutil.rmtree(TMP, ignore_errors=True)
PYEOF

printf '==> [6/6] Verifying examples/tmz-kvs (tests across 3 modes in parallel, benchmarks, live server smoke)\n'
python3 - "${BIN}" <<'PYEOF'
import concurrent.futures, subprocess, sys
BIN = sys.argv[1]
modes = ["debug", "release-safe", "release-fast"]
def run_mode(m):
    r = subprocess.run([BIN, "test", "examples/tmz-kvs", f"--mode={m}"], capture_output=True, text=True)
    return (m, r.returncode, r.stdout + r.stderr)
with concurrent.futures.ThreadPoolExecutor(max_workers=3) as ex:
    for m, rc, out in ex.map(run_mode, modes):
        if rc == 0:
            print(f"  [PASS] tmz-kvs tests ({m})")
        else:
            print(f"  [FAIL] tmz-kvs tests ({m}) rc={rc}\n{out}")
            sys.exit(1)
PYEOF

printf '  -> tmz-kvs benchmarks\n'
"${BIN}" bench examples/tmz-kvs

printf '  -> tmz-kvs fuzz smoke\n'
"${BIN}" fuzz examples/tmz-kvs --iters=200

printf '  -> compiler std/parser/tools/binfmt/lsp fuzz smoke\n'
"${BIN}" fuzz packages/tmz_core --iters=200
"${BIN}" fuzz packages/tmz_front --iters=200
"${BIN}" fuzz packages/tmz_tools --iters=200
"${BIN}" fuzz packages/tmz_binfmt --iters=200
"${BIN}" fuzz packages/tmz_lsp --iters=200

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
"${BIN}" build examples/tmz-kvs/packages/server -o "${KVS_TMP}/tmz-kvs-server" --mode=release-fast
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

printf '==> ALL SELF-HOSTED VERIFICATION GATES PASSED!\n'
