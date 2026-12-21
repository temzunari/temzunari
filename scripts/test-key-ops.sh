#!/bin/sh
# Self-contained unit test suite for scripts/key-ops.sh using mock `op` and `minisign`.
# Verifies:
#   1. Zero secret leakage in stdout/stderr across init, sign, scheduled rotate, emergency rotate.
#   2. Zero secret material passed via argv to `op` or `minisign`.
#   3. Zero leftover secret files in SHM root after every operation.
#   4. `.env.op` is parsed safely without shell execution (blocks command injection).
#   5. Unset/placeholder vault is rejected cleanly; keyring.json contains no vault/op_item metadata.
#   6. Minisign 2.0 auto-passes `-E` for Ed25519 compatibility, while 0.12 omits `-E`.
#   7. Scheduled rotation produces dual cross-signatures and preserves retired key verification.
#   8. Emergency rotation revokes outgoing key immediately and `verify` rejects revoked signatures.
set -eu

SCRIPT_DIR="$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)"
REPO_ROOT="$(CDPATH='' cd -- "${SCRIPT_DIR}/.." && pwd)"

TMP_ROOT="$(mktemp -d "${TMPDIR:-/tmp}/tmz-keyops-test-XXXXXX")"
trap 'rm -rf "${TMP_ROOT}"' EXIT INT TERM

MOCK_BIN="${TMP_ROOT}/bin"
MOCK_VAULT="${TMP_ROOT}/vault"
MOCK_SHM="${TMP_ROOT}/shm"
MOCK_REPO="${TMP_ROOT}/repo"
mkdir -p "${MOCK_BIN}" "${MOCK_VAULT}" "${MOCK_SHM}" "${MOCK_REPO}/scripts" "${MOCK_REPO}/keys/minisign"

cp "${REPO_ROOT}/scripts/key-ops.sh" "${MOCK_REPO}/scripts/key-ops.sh"
chmod +x "${MOCK_REPO}/scripts/key-ops.sh"

cat > "${MOCK_REPO}/keys/minisign/keyring.json" <<'EOF'
{
  "schema_version": 1,
  "format": "minisign",
  "keys": []
}
EOF

# Mock `op` CLI supporting `item create --vault V -` (stdin JSON) and `run -- cmd...` with masking.
cat > "${MOCK_BIN}/op" <<'PY'
#!/usr/bin/env python3
import json, os, subprocess, sys

vault_dir = os.environ["MOCK_OP_VAULT_DIR"]
argv_log = os.environ["MOCK_ARGV_LOG"]
with open(argv_log, "a", encoding="utf-8") as fh:
    fh.write("op " + " ".join(sys.argv[1:]) + "\n")

args = sys.argv[1:]
if args[:2] == ["item", "create"]:
    if "-" not in args:
        sys.exit("mock op: expected stdin '-' template for zero-argv secret safety")
    payload = json.load(sys.stdin)
    title = payload["title"]
    item_path = os.path.join(vault_dir, f"{title}.json")
    with open(item_path, "w", encoding="utf-8") as fh:
        json.dump(payload, fh)
    sys.exit(0)

if args[:1] == ["run"]:
    if os.environ.get("OP_RUN_NO_MASKING"):
        sys.exit("mock op: OP_RUN_NO_MASKING must never be set")
    idx = args.index("--")
    cmd = args[idx + 1:]
    child_env = dict(os.environ)
    secrets_to_mask = []
    for k, v in list(child_env.items()):
        if isinstance(v, str) and v.startswith("op://"):
            _, _, rest = v.partition("op://")
            _, item, field = rest.split("/", 2)
            with open(os.path.join(vault_dir, f"{item}.json"), "r", encoding="utf-8") as fh:
                item_data = json.load(fh)
            found = None
            for f in item_data.get("fields", []):
                if f.get("id") == field or f.get("label") == field:
                    found = f.get("value")
                    break
            if found is None:
                sys.exit(f"mock op: missing field {field} in {item}")
            child_env[k] = found
            secrets_to_mask.append(found)
    proc = subprocess.run(cmd, env=child_env, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
    out, err = proc.stdout, proc.stderr
    for s in secrets_to_mask:
        if s:
            out = out.replace(s, "<concealed by 1Password>")
            err = err.replace(s, "<concealed by 1Password>")
    sys.stdout.write(out)
    sys.stderr.write(err)
    sys.exit(proc.returncode)

if args[:1] == ["whoami"]:
    print("mock@example.com")
    sys.exit(0)

sys.exit(f"mock op: unsupported args {args}")
PY
chmod +x "${MOCK_BIN}/op"

# Mock `minisign` CLI supporting both 2.0 (-E flag) and 0.12 (no -E flag) via MOCK_MINISIGN_V2.
cat > "${MOCK_BIN}/minisign" <<'PY'
#!/usr/bin/env python3
import base64, hashlib, hmac, os, secrets, sys

argv_log = os.environ["MOCK_ARGV_LOG"]
with open(argv_log, "a", encoding="utf-8") as fh:
    fh.write("minisign " + " ".join(sys.argv[1:]) + "\n")

is_v2 = os.environ.get("MOCK_MINISIGN_V2", "0") == "1"
args = sys.argv[1:]

if "-h" in args:
    if is_v2:
        print("Usage: minisign -G [-E] (use Ed25519 instead of SLH-DSA)")
    else:
        print("Usage: minisign -G [-f] [-p pubkey] [-s seckey]")
    sys.exit(0)

def opt(flag):
    if flag in args:
        return args[args.index(flag) + 1]
    return None

if "-G" in args:
    if "-E" in args and not is_v2:
        sys.exit("mock minisign 0.12: unknown option -E")
    if is_v2 and "-E" not in args:
        sys.exit("mock minisign 2.0: expected default Ed25519 to pass -E")
    lines = sys.stdin.read().splitlines()
    if len(lines) < 2 or lines[0] != lines[1] or not lines[0]:
        sys.exit("mock minisign -G: expected matching passphrase lines on stdin")
    pw = lines[0]
    sec_path = opt("-s")
    pub_path = opt("-p")
    key_id = secrets.token_bytes(8)
    priv_seed = secrets.token_bytes(32)
    pub_payload = b"ED" + key_id + priv_seed
    sec_payload = base64.b64encode(key_id + priv_seed).decode("ascii")
    with open(sec_path, "w", encoding="utf-8") as fh:
        fh.write(f"untrusted comment: mock encrypted key\nSECKEY:{pw}:{sec_payload}\n")
    with open(pub_path, "w", encoding="utf-8") as fh:
        fh.write(f"untrusted comment: minisign public key {key_id[::-1].hex().upper()}\n")
        fh.write(base64.b64encode(pub_payload).decode("ascii") + "\n")
    sys.exit(0)

if "-Sm" in args:
    target = opt("-Sm")
    sec_path = opt("-s")
    out_sig = opt("-x")
    pw = sys.stdin.read().splitlines()[0]
    sec_line = open(sec_path, "r", encoding="utf-8").read().splitlines()[1]
    _, expected_pw, b64_sec = sec_line.split(":", 2)
    if pw != expected_pw:
        sys.exit("mock minisign -Sm: wrong passphrase")
    raw_sec = base64.b64decode(b64_sec)
    key_id, seed = raw_sec[:8], raw_sec[8:]
    data = open(target, "rb").read()
    mac = hmac.new(seed, data, hashlib.sha256).digest()
    sig_payload = b"ED" + key_id + mac
    with open(out_sig, "w", encoding="utf-8") as fh:
        fh.write("untrusted comment: mock signature\n")
        fh.write(base64.b64encode(sig_payload).decode("ascii") + "\n")
        fh.write("trusted comment: mock\n")
        fh.write("AAAA\n")
    sys.exit(0)

if "-Vm" in args:
    target = opt("-Vm")
    sig_path = opt("-x")
    pub_path = opt("-p")
    pub_raw = base64.b64decode(open(pub_path, "r", encoding="utf-8").read().splitlines()[1])
    sig_raw = base64.b64decode(open(sig_path, "r", encoding="utf-8").read().splitlines()[1])
    pub_kid, seed = pub_raw[2:10], pub_raw[10:]
    sig_kid, mac = sig_raw[2:10], sig_raw[10:]
    if pub_kid != sig_kid:
        sys.exit("mock minisign -Vm: key id mismatch")
    data = open(target, "rb").read()
    expected = hmac.new(seed, data, hashlib.sha256).digest()
    if not hmac.compare_digest(mac, expected):
        sys.exit("mock minisign -Vm: bad signature")
    print("Signature and comment signature verified")
    sys.exit(0)

sys.exit(f"mock minisign: unsupported args {args}")
PY
chmod +x "${MOCK_BIN}/minisign"

export PATH="${MOCK_BIN}:${PATH}"
export MOCK_OP_VAULT_DIR="${MOCK_VAULT}"
export MOCK_ARGV_LOG="${TMP_ROOT}/argv.log"
export TEMZUNARI_SHM_ROOT="${MOCK_SHM}"
export TEMZUNARI_KEYRING_PATH="${MOCK_REPO}/keys/minisign/keyring.json"

KEYOPS="${MOCK_REPO}/scripts/key-ops.sh"
LOG_OUT="${TMP_ROOT}/all.log"

# 0A. Verify `.env.op` is NOT shell-sourced (command injection payload must NOT execute).
PWN_MARKER="${TMP_ROOT}/must-not-exist"
cat > "${MOCK_REPO}/.env.op" <<EOF
TEMZUNARI_OP_VAULT="\$(touch ${PWN_MARKER})"
EOF
"${KEYOPS}" doctor >/dev/null 2>&1 || true
if [ -e "${PWN_MARKER}" ]; then
	printf 'FAIL: .env.op executed shell command substitution!\n' >&2
	exit 1
fi

# 0B. Verify placeholder vault is rejected safely.
cat > "${MOCK_REPO}/.env.op" <<'EOF'
TEMZUNARI_OP_VAULT="YOUR_RELEASE_VAULT"
EOF
if "${KEYOPS}" init --generation 1 >/dev/null 2>&1; then
	printf 'FAIL: expected placeholder vault YOUR_RELEASE_VAULT to be rejected\n' >&2
	exit 1
fi

# Configure valid local `.env.op` for the remaining tests.
cat > "${MOCK_REPO}/.env.op" <<'EOF'
TEMZUNARI_OP_VAULT="Mock Vault"
TEMZUNARI_OP_KEY_PREFIX="minisign-gen"
EOF

printf 'artifact-v0.1.0\n' > "${TMP_ROOT}/SHA256SUMS"

# 1. Init Gen 1 under Minisign 0.12 mode (must NOT pass -E)
MOCK_MINISIGN_V2=0 "${KEYOPS}" init --generation 1 --valid-from-tag v0.1.0 >"${LOG_OUT}" 2>&1

# 2. Sign & verify with Gen 1
"${KEYOPS}" sign "${TMP_ROOT}/SHA256SUMS" >>"${LOG_OUT}" 2>&1
"${KEYOPS}" verify "${TMP_ROOT}/SHA256SUMS" "${TMP_ROOT}/SHA256SUMS.minisig" >>"${LOG_OUT}" 2>&1

# 3. Scheduled rotation Gen 1 -> Gen 2 under Minisign 2.0 mode (must auto-pass -E for Ed25519)
MOCK_MINISIGN_V2=1 "${KEYOPS}" rotate --mode scheduled --valid-from-tag v0.2.0 >>"${LOG_OUT}" 2>&1
"${KEYOPS}" verify "${TMP_ROOT}/SHA256SUMS" "${TMP_ROOT}/SHA256SUMS.minisig" >>"${LOG_OUT}" 2>&1
if "${KEYOPS}" verify "${TMP_ROOT}/SHA256SUMS" "${TMP_ROOT}/SHA256SUMS.minisig" --require-active >/dev/null 2>&1; then
	printf 'FAIL: expected --require-active to reject retired Gen 1 signature\n' >&2
	exit 1
fi

# Verify rotation statement cross-signatures exist and validate
STMT_SCHED="$(ls "${MOCK_REPO}/keys/minisign/rotations/"*-gen1-to-gen2.txt)"
"${KEYOPS}" verify "${STMT_SCHED}" "${STMT_SCHED}.old.minisig" >>"${LOG_OUT}" 2>&1
"${KEYOPS}" verify "${STMT_SCHED}" "${STMT_SCHED}.new.minisig" >>"${LOG_OUT}" 2>&1

# Sign v0.2.0 artifact with Gen 2
printf 'artifact-v0.2.0\n' > "${TMP_ROOT}/SHA256SUMS.v2"
"${KEYOPS}" sign "${TMP_ROOT}/SHA256SUMS.v2" >>"${LOG_OUT}" 2>&1
"${KEYOPS}" verify "${TMP_ROOT}/SHA256SUMS.v2" "${TMP_ROOT}/SHA256SUMS.v2.minisig" --require-active >>"${LOG_OUT}" 2>&1

# 4. Emergency rotation Gen 2 -> Gen 3 (Gen 2 immediately revoked, old sig rejected)
MOCK_MINISIGN_V2=0 "${KEYOPS}" rotate --mode emergency --cutoff-tag v0.2.0 --valid-from-tag v0.2.1 --reason "mock drill" >>"${LOG_OUT}" 2>&1
if "${KEYOPS}" verify "${TMP_ROOT}/SHA256SUMS.v2" "${TMP_ROOT}/SHA256SUMS.v2.minisig" >/dev/null 2>&1; then
	printf 'FAIL: expected verify to REJECT revoked Gen 2 signature\n' >&2
	exit 1
fi

# 5. Anti-blind-signing test for sign-release (mock `gh`)
cat > "${MOCK_BIN}/gh" <<'PY'
#!/usr/bin/env python3
import os, shutil, sys

args = sys.argv[1:]
if args[:2] == ["release", "download"]:
    dir_idx = args.index("--dir") + 1
    out_dir = args[dir_idx]
    shutil.copyfile(os.environ["MOCK_RELEASE_SUMS"], os.path.join(out_dir, "SHA256SUMS"))
    sys.exit(0)
if args[:2] == ["attestation", "verify"]:
    if "--signer-workflow" not in args:
        sys.exit("mock gh: expected --signer-workflow pinning")
    if os.environ.get("MOCK_ATTEST_OK", "1") != "1":
        sys.exit("mock gh: attestation verification failed (tampered draft!)")
    sys.exit(0)
if args[:2] == ["release", "upload"]:
    with open(os.environ["MOCK_UPLOAD_LOG"], "a", encoding="utf-8") as fh:
        fh.write(" ".join(args) + "\n")
    sys.exit(0)
sys.exit(f"mock gh: unsupported args {args}")
PY
chmod +x "${MOCK_BIN}/gh"

export MOCK_RELEASE_SUMS="${TMP_ROOT}/SHA256SUMS.v2"
export MOCK_UPLOAD_LOG="${TMP_ROOT}/gh-upload.log"

# Must REFUSE to sign/upload if SLSA attestation verification fails (blocks blind signing).
if MOCK_ATTEST_OK=0 "${KEYOPS}" sign-release v0.2.1 >/dev/null 2>&1; then
	printf 'FAIL: sign-release proceeded despite failed SLSA attestation verify!\n' >&2
	exit 1
fi
if [ -e "${MOCK_UPLOAD_LOG}" ]; then
	printf 'FAIL: signature was uploaded despite failed SLSA attestation verify!\n' >&2
	exit 1
fi

# Must SUCCEED when SLSA attestation verification passes.
MOCK_ATTEST_OK=1 "${KEYOPS}" sign-release v0.2.1 >>"${LOG_OUT}" 2>&1
if [ ! -s "${MOCK_UPLOAD_LOG}" ]; then
	printf 'FAIL: expected sign-release to upload SHA256SUMS.minisig after attestation pass\n' >&2
	exit 1
fi

# 6. Path traversal guard in keyring.json `pub_path`
TAMPERED_KR="${TMP_ROOT}/tampered-keyring.json"
python3 - "${MOCK_REPO}/keys/minisign/keyring.json" "${TAMPERED_KR}" <<'PY'
import json, sys
data = json.load(open(sys.argv[1], "r", encoding="utf-8"))
for k in data["keys"]:
    if k["status"] == "active":
        k["pub_path"] = "../../etc/passwd"
json.dump(data, open(sys.argv[2], "w", encoding="utf-8"))
PY
printf 'dummy\n' > "${TMP_ROOT}/dummy.txt"
"${KEYOPS}" sign "${TMP_ROOT}/dummy.txt" >>"${LOG_OUT}" 2>&1
if TEMZUNARI_KEYRING_PATH="${TAMPERED_KR}" "${KEYOPS}" verify "${TMP_ROOT}/dummy.txt" "${TMP_ROOT}/dummy.txt.minisig" >/dev/null 2>&1; then
	printf 'FAIL: expected tampered pub_path traversal to be rejected\n' >&2
	exit 1
fi

# 7. Assert ZERO leftover files in SHM root
LEFTOVER="$(find "${MOCK_SHM}" -mindepth 1)"
if [ -n "${LEFTOVER}" ]; then
	printf 'FAIL: leftover files in SHM:\n%s\n' "${LEFTOVER}" >&2
	exit 1
fi

# 6. Assert ZERO secrets leaked AND ZERO internal op_item/vault names written into public keyring.json
python3 - "${MOCK_VAULT}" "${LOG_OUT}" "${MOCK_ARGV_LOG}" "${MOCK_REPO}/keys/minisign/keyring.json" <<'PY'
import glob, json, sys

vault_dir, log_path, argv_path, keyring_path = sys.argv[1:5]
log_text = open(log_path, "r", encoding="utf-8").read()
argv_text = open(argv_path, "r", encoding="utf-8").read()
keyring_text = open(keyring_path, "r", encoding="utf-8").read()

assert "op_item" not in keyring_text, "keyring.json must not expose internal op_item names"
assert "Mock Vault" not in keyring_text, "keyring.json must not expose vault names"
assert "Mock Vault" not in log_text, "stdout/stderr log should not unnecessarily leak vault names"

vault_files = sorted(glob.glob(f"{vault_dir}/*.json"))
assert len(vault_files) == 3, f"expected 3 keys in mock vault, got {len(vault_files)}"

for vf in vault_files:
    item = json.load(open(vf, "r", encoding="utf-8"))
    for field in item.get("fields", []):
        if field.get("id") in ("secret_key", "passphrase"):
            val = field["value"]
            assert val, f"empty secret field in {vf}"
            assert val not in log_text, f"SECRET LEAKED TO STDOUT/STDERR from {vf}!"
            assert val not in argv_text, f"SECRET LEAKED TO ARGV from {vf}!"
            for line in val.splitlines():
                if line.startswith("SECKEY:"):
                    assert line not in log_text, f"SECKEY LINE LEAKED TO LOG from {vf}!"
                    assert line not in argv_text, f"SECKEY LINE LEAKED TO ARGV from {vf}!"
PY

printf '==> PASS: key-ops.sh zero-exposure, non-sourcing .env.op, Minisign 0.12/2.0 Ed25519, rotation, revocation, and OpSec verified!\n'
