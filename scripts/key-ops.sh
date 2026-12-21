#!/bin/sh
# Zero-Secret-Exposure Minisign key management, signing, rotation, and verification CLI.
#
# Security invariants:
# - Never prints secret key material or passphrases to stdout/stderr (`set +x` enforced).
# - Never shells out / `source`s `.env.op` (strict allowlisted KEY=VALUE parsing only).
# - All secret access runs inside `op run` (1Password CLI automatic secret masking enabled;
#   `--no-masking` and `OP_RUN_NO_MASKING` are strictly forbidden).
# - Secret keys are materialized ONLY on RAM tmpfs (`/dev/shm`) with `umask 077` and
#   shredded on every exit path via `trap`.
# - Passphrases and secret keys are passed ONLY via stdin pipes (never command-line argv).
# - Public keyring (`keys/minisign/keyring.json`) stores public verification data only
#   (no personal 1Password vault or item names).
set -eu
set +x

# Strictly forbid disabling 1Password CLI secret masking.
unset OP_RUN_NO_MASKING

SCRIPT_DIR="$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)"
REPO_ROOT="$(CDPATH='' cd -- "${SCRIPT_DIR}/.." && pwd)"
SELF_PATH="${SCRIPT_DIR}/$(basename -- "$0")"

# Safely read allowlisted non-secret keys from `.env.op` without shell evaluation (`source`).
load_env_op_value() {
	env_file="$1"
	want_key="$2"
	if [ ! -f "${env_file}" ]; then
		return 0
	fi
	python3 - "${env_file}" "${want_key}" <<'PY'
import sys

path, want = sys.argv[1], sys.argv[2]
allow = {"TEMZUNARI_OP_VAULT", "TEMZUNARI_OP_KEY_PREFIX", "TEMZUNARI_GH_REPO"}
if want not in allow:
    sys.exit(0)

found = ""
with open(path, "r", encoding="utf-8") as fh:
    for raw in fh:
        line = raw.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        k, v = line.split("=", 1)
        k = k.strip()
        if k != want:
            continue
        v = v.strip()
        if len(v) >= 2 and ((v[0] == '"' and v[-1] == '"') or (v[0] == "'" and v[-1] == "'")):
            v = v[1:-1]
        found = v

if found:
    sys.stdout.write(found)
PY
}

ENV_OP_FILE="${TEMZUNARI_ENV_OP_FILE:-${REPO_ROOT}/.env.op}"

OP_VAULT="${TEMZUNARI_OP_VAULT:-$(load_env_op_value "${ENV_OP_FILE}" TEMZUNARI_OP_VAULT)}"
OP_KEY_PREFIX="${TEMZUNARI_OP_KEY_PREFIX:-$(load_env_op_value "${ENV_OP_FILE}" TEMZUNARI_OP_KEY_PREFIX)}"
OP_KEY_PREFIX="${OP_KEY_PREFIX:-minisign-gen}"
GH_REPO="${TEMZUNARI_GH_REPO:-$(load_env_op_value "${ENV_OP_FILE}" TEMZUNARI_GH_REPO)}"
GH_REPO="${GH_REPO:-temzunari/temzunari}"
KEYRING_PATH="${TEMZUNARI_KEYRING_PATH:-${REPO_ROOT}/keys/minisign/keyring.json}"
KEYS_DIR="$(dirname -- "${KEYRING_PATH}")"
ROTATIONS_DIR="${KEYS_DIR}/rotations"

# Allow test harness override for RAM tmpfs root while defaulting strictly to /dev/shm.
SHM_ROOT="${TEMZUNARI_SHM_ROOT:-/dev/shm}"

usage() {
	cat <<'EOF'
Usage: scripts/key-ops.sh <command> [options]

Commands:
  doctor
      Check local readiness (`op`, `minisign`, `gh`, `shred`, `python3`, `/dev/shm`).
      Never reads any secret.

  init --generation <N> [--valid-from-tag <vX.Y.Z>] [--vault <name>] [--pqc-slh-dsa]
      Generate a new Minisign key pair (Ed25519 by default for broad verifier compatibility;
      use --pqc-slh-dsa on Minisign 2.0+ to opt into SLH-DSA) on RAM tmpfs, store secret
      key & passphrase directly into 1Password via stdin JSON, shred RAM files, and
      register ONLY the public key in keys/minisign/keyring.json.

  sign <file> [--generation <N>] [--out <file.minisig>] [--vault <name>]
      Sign <file> via `op run` (masked, human-approved) and self-verify the signature
      against the public keyring.

  sign-release <tag> [--overlap-prev] [--publish] [--vault <name>]
      Download SHA256SUMS from the GitHub Draft Release, sign with the active key
      (plus retired predecessor with --overlap-prev), self-verify, and upload
      SHA256SUMS.minisig to the draft. Only publishes when --publish is passed.

  rotate --mode <scheduled|emergency> --valid-from-tag <vX.Y.Z>
         [--cutoff-tag <vA.B.C>] [--reason <text>] [--vault <name>] [--pqc-slh-dsa]
      scheduled: generate Gen N+1, cross-sign rotation statement with Gen N & Gen N+1,
                 mark Gen N retired (for overlap & historical verification), Gen N+1 active.
      emergency: immediately mark Gen N revoked (requires --cutoff-tag & --reason),
                 do NOT cross-sign with Gen N, generate Gen N+1, emit revocation advisory.

  verify <file> <file.minisig> [--require-active]
      Verify a Minisign signature against keys/minisign/keyring.json, automatically
      rejecting any revoked key.
EOF
}

require_cmd() {
	if ! command -v "$1" >/dev/null 2>&1; then
		printf 'error: required command %q not found on PATH (%s)\n' "$1" "$2" >&2
		exit 1
	fi
}

require_vault() {
	if [ -z "${OP_VAULT}" ] || [ "${OP_VAULT}" = "YOUR_RELEASE_VAULT" ]; then
		printf 'error: 1Password vault not configured; set TEMZUNARI_OP_VAULT in .env.op or pass --vault <name>\n' >&2
		exit 1
	fi
}

require_shm() {
	if [ ! -d "${SHM_ROOT}" ] || [ ! -w "${SHM_ROOT}" ]; then
		printf 'error: RAM tmpfs directory %q is not writable; refusing to write secrets to disk\n' "${SHM_ROOT}" >&2
		exit 1
	fi
}

wipe_dir() {
	target="$1"
	if [ -n "${target}" ] && [ -d "${target}" ]; then
		if command -v shred >/dev/null 2>&1; then
			find "${target}" -type f -exec shred -u {} + 2>/dev/null || true
		fi
		rm -rf "${target}"
	fi
}

# Detect whether the installed minisign supports the Minisign 2.0 `-E` (Ed25519) switch.
minisign_supports_ed25519_flag() {
	help_out="$(minisign -h 2>&1 || true)"
	case "${help_out}" in
		*"-E"*|*"Ed25519"*) return 0 ;;
		*) return 1 ;;
	esac
}

# Safely resolve a keyring `pub_path` within KEYS_DIR (blocks path traversal & symlinks outside KEYS_DIR).
resolve_safe_pub_path() {
	python3 - "${KEYS_DIR}" "$1" <<'PY'
import os, re, sys

keys_dir = os.path.realpath(sys.argv[1])
pub_rel = sys.argv[2].strip()

if not pub_rel or pub_rel.startswith("/") or "\\" in pub_rel or ".." in pub_rel.split("/"):
    sys.exit(f"error: unsafe pub_path in keyring: {pub_rel!r}")

if pub_rel.startswith("keys/minisign/"):
    rel_inside = pub_rel[len("keys/minisign/"):]
else:
    rel_inside = pub_rel

if "/" in rel_inside or not re.fullmatch(r"[A-Za-z0-9._-]+\.pub", rel_inside):
    sys.exit(f"error: pub_path must be a plain .pub file inside keys/minisign: {pub_rel!r}")

candidate = os.path.realpath(os.path.join(keys_dir, rel_inside))
if os.path.commonpath([keys_dir, candidate]) != keys_dir or candidate == keys_dir:
    sys.exit(f"error: pub_path escapes keyring directory: {pub_rel!r}")

print(candidate)
PY
}

# Read structured public fields from keyring.json via python3 (stdlib only).
keyring_query() {
	python3 - "${KEYRING_PATH}" "$@" <<'PY'
import json, sys

path = sys.argv[1]
mode = sys.argv[2]

with open(path, "r", encoding="utf-8") as fh:
    data = json.load(fh)

keys = data.get("keys", [])

if mode == "active":
    active = [k for k in keys if k.get("status") == "active"]
    if len(active) != 1:
        sys.exit(f"expected exactly 1 active key in {path}, found {len(active)}")
    k = active[0]
    print(f"{k['generation']}\t{k['key_id']}\t{k['pub_path']}\t{k['public_key']}")
elif mode == "by_gen":
    gen = int(sys.argv[3])
    matches = [k for k in keys if int(k.get("generation", -1)) == gen]
    if not matches:
        sys.exit(f"generation {gen} not found in {path}")
    k = matches[0]
    print(f"{k['generation']}\t{k['key_id']}\t{k['pub_path']}\t{k['status']}\t{k['public_key']}")
elif mode == "prev_retired":
    active = [k for k in keys if k.get("status") == "active"]
    if len(active) != 1:
        sys.exit(f"expected exactly 1 active key in {path}, found {len(active)}")
    cur_gen = int(active[0]["generation"])
    prev = [k for k in keys if int(k.get("generation", -1)) == cur_gen - 1 and k.get("status") == "retired"]
    if not prev:
        sys.exit(f"no retired predecessor generation {cur_gen - 1} found in {path}")
    k = prev[0]
    print(f"{k['generation']}\t{k['key_id']}\t{k['pub_path']}\t{k['public_key']}")
elif mode == "by_key_id":
    target_id = sys.argv[3].upper()
    matches = [k for k in keys if str(k.get("key_id", "")).upper() == target_id]
    if not matches:
        sys.exit(f"key_id {target_id} not found in {path}")
    k = matches[0]
    print(
        f"{k['generation']}\t{k['key_id']}\t{k['pub_path']}\t{k['status']}\t"
        f"{k.get('revocation_reason', '')}\t{k.get('compromise_cutoff_tag', '')}"
    )
elif mode == "next_gen":
    max_gen = max((int(k.get("generation", 0)) for k in keys), default=0)
    print(max_gen + 1)
else:
    sys.exit(f"unknown query mode: {mode}")
PY
}

# Extract Key ID (16 uppercase hex chars) and single-line base64 public key from a .pub file.
parse_pub_file() {
	python3 - "$1" <<'PY'
import base64, sys

with open(sys.argv[1], "r", encoding="utf-8") as fh:
    lines = [ln.strip() for ln in fh.readlines() if ln.strip()]

if len(lines) < 2:
    sys.exit("invalid minisign .pub file: expected comment line and base64 key line")

pub_b64 = lines[1]
raw = base64.b64decode(pub_b64)
if len(raw) < 10:
    sys.exit(f"invalid minisign public key payload length: {len(raw)}")

sig_alg = raw[:2].decode("ascii", errors="replace")
key_id_hex = raw[2:10][::-1].hex().upper()
print(f"{key_id_hex}\t{sig_alg}\t{pub_b64}")
PY
}

# Extract Key ID from a .minisig file without trusting the comment line.
parse_sig_key_id() {
	python3 - "$1" <<'PY'
import base64, sys

with open(sys.argv[1], "r", encoding="utf-8") as fh:
    lines = [ln.strip() for ln in fh.readlines() if ln.strip()]

if len(lines) < 2:
    sys.exit("invalid .minisig file")

raw = base64.b64decode(lines[1])
if len(raw) < 10:
    sys.exit(f"invalid signature payload length: {len(raw)}")

print(raw[2:10][::-1].hex().upper())
PY
}

cmd_doctor() {
	printf '==> Temzunari Key Ops Doctor (zero-secret readiness check)\n'
	if [ -n "${OP_VAULT}" ] && [ "${OP_VAULT}" != "YOUR_RELEASE_VAULT" ]; then
		printf '    vault:   configured (via .env.op / env)\n'
	else
		printf '    vault:   [UNSET] copy .env.op.example to .env.op and set TEMZUNARI_OP_VAULT\n'
	fi
	printf '    keyring: %s\n' "${KEYRING_PATH}"
	printf '    shm:     %s\n' "${SHM_ROOT}"

	missing=0
	for tool in op minisign gh shred python3; do
		if command -v "${tool}" >/dev/null 2>&1; then
			printf '    [OK]      %s (%s)\n' "${tool}" "$(command -v "${tool}")"
		else
			printf '    [MISSING] %s\n' "${tool}"
			missing=1
		fi
	done

	if [ -d "${SHM_ROOT}" ] && [ -w "${SHM_ROOT}" ]; then
		printf '    [OK]      %s writable\n' "${SHM_ROOT}"
	else
		printf '    [MISSING] %s not writable\n' "${SHM_ROOT}"
		missing=1
	fi

	if command -v op >/dev/null 2>&1; then
		if op whoami >/dev/null 2>&1; then
			printf '    [OK]      1Password CLI authenticated\n'
		else
			printf '    [WARN]    1Password CLI not currently signed in (enable Desktop CLI integration or run op signin)\n'
		fi
	fi

	if [ "${missing}" -ne 0 ]; then
		printf '\nInstall missing tools before running key init/sign/rotate.\n'
		exit 1
	fi
}

# Internal helper called ONLY by `op run` with masked secret env vars.
cmd_internal_sign() {
	set +x
	target_file="$1"
	out_sig="$2"
	trusted_comment="$3"

	if [ -z "${TEMZUNARI_MINISIGN_SECKEY:-}" ] || [ -z "${TEMZUNARI_MINISIGN_PASSPHRASE:-}" ]; then
		printf 'error: internal sign missing injected 1Password secret environment\n' >&2
		exit 1
	fi

	require_shm
	umask 077
	shm_dir="$(mktemp -d "${SHM_ROOT}/tmz-sign-XXXXXX")"
	trap 'wipe_dir "${shm_dir}"' EXIT INT TERM

	sec_file="${shm_dir}/minisign.key"
	printf '%s\n' "${TEMZUNARI_MINISIGN_SECKEY}" > "${sec_file}"
	chmod 0600 "${sec_file}"

	# Passphrase via stdin pipe only (never in argv).
	printf '%s\n' "${TEMZUNARI_MINISIGN_PASSPHRASE}" \
		| minisign -Sm "${target_file}" -s "${sec_file}" -x "${out_sig}" -t "${trusted_comment}" >/dev/null

	wipe_dir "${shm_dir}"
	trap - EXIT INT TERM
}

cmd_init() {
	set +x
	gen=""
	valid_from="v0.1.0"
	pqc_slh_dsa="0"

	while [ "$#" -gt 0 ]; do
		case "$1" in
			--generation) gen="${2:-}"; shift 2 ;;
			--valid-from-tag) valid_from="${2:-}"; shift 2 ;;
			--vault) OP_VAULT="${2:-}"; shift 2 ;;
			--pqc-slh-dsa) pqc_slh_dsa="1"; shift ;;
			*) printf 'error: unknown init option: %s\n' "$1" >&2; exit 2 ;;
		esac
	done

	if [ -z "${gen}" ]; then
		gen="$(keyring_query next_gen)"
	fi

	require_vault
	require_cmd op "install 1Password CLI"
	require_cmd minisign "install minisign"
	require_cmd python3 "python3 is required"
	require_shm

	item_title="${OP_KEY_PREFIX}${gen}"
	mkdir -p "${KEYS_DIR}"

	umask 077
	shm_dir="$(mktemp -d "${SHM_ROOT}/tmz-init-XXXXXX")"
	trap 'wipe_dir "${shm_dir}"' EXIT INT TERM

	sec_file="${shm_dir}/minisign.key"
	pub_tmp="${shm_dir}/minisign.pub"
	pass_file="${shm_dir}/passphrase"

	# Generate high-entropy passphrase directly into RAM tmpfs without stdout exposure.
	python3 - "${pass_file}" <<'PY'
import secrets, sys
with open(sys.argv[1], "w", encoding="utf-8") as fh:
    fh.write(secrets.token_urlsafe(48))
PY
	chmod 0600 "${pass_file}"

	# Default to broadly verifiable Ed25519 (auto-passing -E on Minisign 2.0+).
	# Opt into SLH-DSA only when --pqc-slh-dsa is explicitly requested on Minisign 2.0+.
	if [ "${pqc_slh_dsa}" = "1" ]; then
		if ! minisign_supports_ed25519_flag; then
			printf 'error: --pqc-slh-dsa requires Minisign 2.0+\n' >&2
			exit 1
		fi
		{ cat "${pass_file}"; printf '\n'; cat "${pass_file}"; printf '\n'; } \
			| minisign -G -f -s "${sec_file}" -p "${pub_tmp}" \
				-c "Temzunari Release Signing Key Gen ${gen}" >/dev/null
	elif minisign_supports_ed25519_flag; then
		{ cat "${pass_file}"; printf '\n'; cat "${pass_file}"; printf '\n'; } \
			| minisign -G -E -f -s "${sec_file}" -p "${pub_tmp}" \
				-c "Temzunari Release Signing Key Gen ${gen}" >/dev/null
	else
		{ cat "${pass_file}"; printf '\n'; cat "${pass_file}"; printf '\n'; } \
			| minisign -G -f -s "${sec_file}" -p "${pub_tmp}" \
				-c "Temzunari Release Signing Key Gen ${gen}" >/dev/null
	fi

	parsed_pub="$(parse_pub_file "${pub_tmp}")"
	key_id="$(printf '%s' "${parsed_pub}" | cut -f1)"
	sig_alg="$(printf '%s' "${parsed_pub}" | cut -f2)"
	pub_b64="$(printf '%s' "${parsed_pub}" | cut -f3)"

	# Store secret key and passphrase directly into 1Password via stdin JSON (`op item create -`)
	# so neither secret key nor passphrase ever appears in process argv or stdout/stderr.
	python3 - "${OP_VAULT}" "${item_title}" "${sec_file}" "${pass_file}" "${pub_b64}" "${key_id}" "${gen}" <<'PY'
import json, subprocess, sys

vault, title, sec_path, pass_path, pub_b64, key_id, gen = sys.argv[1:8]
with open(sec_path, "r", encoding="utf-8") as fh:
    sec_content = fh.read().strip()
with open(pass_path, "r", encoding="utf-8") as fh:
    passphrase = fh.read().strip()

payload = {
    "title": title,
    "category": "SECURE_NOTE",
    "fields": [
        {"id": "secret_key", "label": "secret_key", "type": "CONCEALED", "value": sec_content},
        {"id": "passphrase", "label": "passphrase", "type": "CONCEALED", "value": passphrase},
        {"id": "public_key", "label": "public_key", "type": "STRING", "value": pub_b64},
        {"id": "key_id", "label": "key_id", "type": "STRING", "value": key_id},
        {"id": "generation", "label": "generation", "type": "STRING", "value": str(gen)},
    ],
}

res = subprocess.run(
    ["op", "item", "create", "--vault", vault, "-"],
    input=json.dumps(payload),
    stdout=subprocess.DEVNULL,
    stderr=subprocess.PIPE,
    text=True,
    check=False,
)
if res.returncode != 0:
    sys.stderr.write("error: op item create failed (secret details suppressed)\n")
    sys.exit(res.returncode)
PY

	pub_rel="keys/minisign/gen${gen}-${key_id}.pub"
	pub_abs="${KEYS_DIR}/gen${gen}-${key_id}.pub"
	cp "${pub_tmp}" "${pub_abs}"
	chmod 0644 "${pub_abs}"

	# Immediately wipe RAM secret files.
	wipe_dir "${shm_dir}"
	trap - EXIT INT TERM

	created_at="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
	# Record ONLY public verification metadata in keyring.json atomically (no vault or item names).
	python3 - "${KEYRING_PATH}" "${gen}" "${key_id}" "${sig_alg}" "${pub_b64}" "${pub_rel}" "${valid_from}" "${created_at}" <<'PY'
import json, os, sys, tempfile

path, gen, key_id, sig_alg, pub_b64, pub_rel, valid_from, created_at = sys.argv[1:9]
gen_int = int(gen)

with open(path, "r", encoding="utf-8") as fh:
    data = json.load(fh)

keys = data.setdefault("keys", [])
if any(int(k.get("generation", -1)) == gen_int for k in keys):
    sys.exit(f"error: generation {gen_int} already exists in {path}")

has_active = any(k.get("status") == "active" for k in keys)
status = "pending" if has_active else "active"

keys.append({
    "generation": gen_int,
    "key_id": key_id,
    "algorithm": sig_alg,
    "public_key": pub_b64,
    "pub_path": pub_rel,
    "status": status,
    "created_at": created_at,
    "valid_from_tag": valid_from,
    "retired_at": None,
    "revoked_at": None,
    "revocation_reason": None,
    "compromise_cutoff_tag": None,
    "successor_key_id": None,
})

parent = os.path.dirname(os.path.abspath(path))
fd, tmp_path = tempfile.mkstemp(prefix=".keyring.", suffix=".tmp", dir=parent)
try:
    with os.fdopen(fd, "w", encoding="utf-8") as fh:
        json.dump(data, fh, indent=2)
        fh.write("\n")
        fh.flush()
        os.fsync(fh.fileno())
    os.chmod(tmp_path, 0o644)
    os.replace(tmp_path, path)
except Exception:
    if os.path.exists(tmp_path):
        os.unlink(tmp_path)
    raise
PY

	printf '==> Initialized Minisign key Generation %s (zero-secret-exposure)\n' "${gen}"
	printf '    key_id:     %s\n' "${key_id}"
	printf '    algorithm:  %s\n' "${sig_alg}"
	printf '    public_key: %s\n' "${pub_b64}"
	printf '    pub_file:   %s\n' "${pub_rel}"
}

cmd_sign() {
	set +x
	if [ "$#" -lt 1 ]; then
		printf 'error: sign requires <file>\n' >&2
		exit 2
	fi
	target_file="$1"
	shift

	gen=""
	out_sig="${target_file}.minisig"
	trusted_comment=""

	while [ "$#" -gt 0 ]; do
		case "$1" in
			--generation) gen="${2:-}"; shift 2 ;;
			--out) out_sig="${2:-}"; shift 2 ;;
			--vault) OP_VAULT="${2:-}"; shift 2 ;;
			--comment) trusted_comment="${2:-}"; shift 2 ;;
			*) printf 'error: unknown sign option: %s\n' "$1" >&2; exit 2 ;;
		esac
	done

	require_vault
	require_cmd op "install 1Password CLI"
	require_cmd minisign "install minisign"
	require_cmd python3 "python3 is required"

	if [ ! -f "${target_file}" ]; then
		printf 'error: target file not found: %s\n' "${target_file}" >&2
		exit 1
	fi

	if [ -z "${gen}" ]; then
		row="$(keyring_query active)"
		gen="$(printf '%s' "${row}" | cut -f1)"
		key_id="$(printf '%s' "${row}" | cut -f2)"
		pub_rel="$(printf '%s' "${row}" | cut -f3)"
		status="active"
	else
		row="$(keyring_query by_gen "${gen}")"
		gen="$(printf '%s' "${row}" | cut -f1)"
		key_id="$(printf '%s' "${row}" | cut -f2)"
		pub_rel="$(printf '%s' "${row}" | cut -f3)"
		status="$(printf '%s' "${row}" | cut -f4)"
	fi

	if [ "${status}" = "revoked" ]; then
		printf 'error: refusing to sign with REVOKED key Generation %s (%s)\n' "${gen}" "${key_id}" >&2
		exit 1
	fi

	op_item="${OP_KEY_PREFIX}${gen}"

	if [ -z "${trusted_comment}" ]; then
		trusted_comment="temzunari gen=${gen} key_id=${key_id} file=$(basename -- "${target_file}")"
	fi

	# Invoke internal signing worker under `op run` so secret values are injected ONLY into
	# the child process and strictly masked by 1Password CLI if anything prints to stdout/stderr.
	TEMZUNARI_MINISIGN_SECKEY="op://${OP_VAULT}/${op_item}/secret_key" \
	TEMZUNARI_MINISIGN_PASSPHRASE="op://${OP_VAULT}/${op_item}/passphrase" \
		op run -- "${SELF_PATH}" __internal_sign "${target_file}" "${out_sig}" "${trusted_comment}"

	# Self-verify generated signature against the validated in-repo public key.
	pub_abs="$(resolve_safe_pub_path "${pub_rel}")"
	minisign -Vm "${target_file}" -x "${out_sig}" -p "${pub_abs}" >/dev/null
	printf '==> Signed & verified %s -> %s (gen=%s, key_id=%s)\n' "${target_file}" "${out_sig}" "${gen}" "${key_id}"
}

cmd_sign_release() {
	set +x
	if [ "$#" -lt 1 ]; then
		printf 'error: sign-release requires <tag>\n' >&2
		exit 2
	fi
	tag="$1"
	shift

	overlap_prev="0"
	do_publish="0"

	while [ "$#" -gt 0 ]; do
		case "$1" in
			--overlap-prev) overlap_prev="1"; shift ;;
			--publish) do_publish="1"; shift ;;
			--vault) OP_VAULT="${2:-}"; shift 2 ;;
			*) printf 'error: unknown sign-release option: %s\n' "$1" >&2; exit 2 ;;
		esac
	done

	require_vault
	require_cmd gh "install GitHub CLI"
	require_cmd op "install 1Password CLI"
	require_cmd minisign "install minisign"

	work_dir="$(mktemp -d "${TMPDIR:-/tmp}/tmz-signrel-XXXXXX")"
	trap 'rm -rf "${work_dir}"' EXIT INT TERM

	printf '==> Downloading SHA256SUMS from release %s (%s)\n' "${tag}" "${GH_REPO}"
	gh release download "${tag}" -R "${GH_REPO}" -p "SHA256SUMS" --dir "${work_dir}"

	# Anti-blind-signing gate: prove via Sigstore OIDC SLSA provenance that SHA256SUMS
	# was generated by the official reusable release builder workflow before offline signing.
	printf '==> Verifying CI SLSA provenance for SHA256SUMS before offline signing...\n'
	gh attestation verify "${work_dir}/SHA256SUMS" \
		-R "${GH_REPO}" \
		--signer-workflow "${GH_REPO}/.github/workflows/_build-release.yml"

	printf '==> Attested SHA256SUMS contents:\n'
	cat "${work_dir}/SHA256SUMS"

	cmd_sign "${work_dir}/SHA256SUMS" \
		--out "${work_dir}/SHA256SUMS.minisig" \
		--vault "${OP_VAULT}" \
		--comment "temzunari release=${tag} file=SHA256SUMS"

	gh release upload "${tag}" -R "${GH_REPO}" "${work_dir}/SHA256SUMS.minisig" --clobber

	if [ "${overlap_prev}" = "1" ]; then
		prev_row="$(keyring_query prev_retired)"
		prev_gen="$(printf '%s' "${prev_row}" | cut -f1)"
		cmd_sign "${work_dir}/SHA256SUMS" \
			--generation "${prev_gen}" \
			--out "${work_dir}/SHA256SUMS.prev.minisig" \
			--vault "${OP_VAULT}" \
			--comment "temzunari release=${tag} overlap_prev_gen=${prev_gen} file=SHA256SUMS"
		gh release upload "${tag}" -R "${GH_REPO}" "${work_dir}/SHA256SUMS.prev.minisig" --clobber
	fi

	if [ "${do_publish}" = "1" ]; then
		printf '==> Publishing %s as Immutable Release\n' "${tag}"
		gh release edit "${tag}" -R "${GH_REPO}" --draft=false
	else
		printf '==> Uploaded signatures to Draft Release %s (run `gh release edit %s --draft=false` to publish immutably)\n' \
			"${tag}" "${tag}"
	fi
}

cmd_rotate() {
	set +x
	mode=""
	valid_from=""
	cutoff_tag=""
	reason=""
	pqc_flag=""

	while [ "$#" -gt 0 ]; do
		case "$1" in
			--mode) mode="${2:-}"; shift 2 ;;
			--valid-from-tag) valid_from="${2:-}"; shift 2 ;;
			--cutoff-tag) cutoff_tag="${2:-}"; shift 2 ;;
			--reason) reason="${2:-}"; shift 2 ;;
			--vault) OP_VAULT="${2:-}"; shift 2 ;;
			--pqc-slh-dsa) pqc_flag="--pqc-slh-dsa"; shift ;;
			*) printf 'error: unknown rotate option: %s\n' "$1" >&2; exit 2 ;;
		esac
	done

	if [ "${mode}" != "scheduled" ] && [ "${mode}" != "emergency" ]; then
		printf 'error: --mode must be scheduled or emergency\n' >&2
		exit 2
	fi

	if [ -z "${valid_from}" ]; then
		printf 'error: --valid-from-tag is required\n' >&2
		exit 2
	fi

	if [ "${mode}" = "emergency" ] && { [ -z "${cutoff_tag}" ] || [ -z "${reason}" ]; }; then
		printf 'error: emergency rotation requires both --cutoff-tag and --reason\n' >&2
		exit 2
	fi

	require_vault

	old_row="$(keyring_query active)"
	old_gen="$(printf '%s' "${old_row}" | cut -f1)"
	old_id="$(printf '%s' "${old_row}" | cut -f2)"
	old_pub="$(printf '%s' "${old_row}" | cut -f4)"
	new_gen="$((old_gen + 1))"

	# Generate new generation key (status starts as pending until transition finishes).
	if [ -n "${pqc_flag}" ]; then
		cmd_init --generation "${new_gen}" --valid-from-tag "${valid_from}" --vault "${OP_VAULT}" "${pqc_flag}"
	else
		cmd_init --generation "${new_gen}" --valid-from-tag "${valid_from}" --vault "${OP_VAULT}"
	fi

	new_row="$(keyring_query by_gen "${new_gen}")"
	new_id="$(printf '%s' "${new_row}" | cut -f2)"
	new_pub="$(printf '%s' "${new_row}" | cut -f5)"

	mkdir -p "${ROTATIONS_DIR}"
	today="$(date -u +%Y-%m-%d)"
	now_utc="$(date -u +%Y-%m-%dT%H:%M:%SZ)"

	if [ "${mode}" = "scheduled" ]; then
		stmt="${ROTATIONS_DIR}/${today}-gen${old_gen}-to-gen${new_gen}.txt"
		cat > "${stmt}" <<EOF
Temzunari Scheduled Key Rotation Statement
Date (UTC):       ${now_utc}
Mode:             scheduled (TUF overlap rotation)
Outgoing Key:     Gen ${old_gen} (key_id=${old_id})
Outgoing PubKey:  ${old_pub}
Incoming Key:     Gen ${new_gen} (key_id=${new_id})
Incoming PubKey:  ${new_pub}
Valid From Tag:   ${valid_from}
Overlap Policy:   Minimum 1 release signed with both Gen ${new_gen} and Gen ${old_gen} (.prev.minisig).
EOF
		# Cross-sign with BOTH outgoing and incoming keys to form a cryptographic chain.
		cmd_sign "${stmt}" --generation "${old_gen}" --out "${stmt}.old.minisig" --vault "${OP_VAULT}" \
			--comment "temzunari rotation_outgoing gen=${old_gen} to_gen=${new_gen}"
		cmd_sign "${stmt}" --generation "${new_gen}" --out "${stmt}.new.minisig" --vault "${OP_VAULT}" \
			--comment "temzunari rotation_incoming gen=${new_gen} from_gen=${old_gen}"
	else
		stmt="${ROTATIONS_DIR}/${today}-EMERGENCY-revoke-gen${old_gen}-to-gen${new_gen}.txt"
		cat > "${stmt}" <<EOF
Temzunari EMERGENCY Key Revocation & Rotation Statement
Date (UTC):            ${now_utc}
Mode:                  emergency (NO overlap window)
Revoked Key:           Gen ${old_gen} (key_id=${old_id})
Compromise Cutoff Tag: ${cutoff_tag}
Reason:                ${reason}
Replacement Key:       Gen ${new_gen} (key_id=${new_id})
Replacement PubKey:    ${new_pub}
Valid From Tag:        ${valid_from}
Trust Re-Anchor:       Independent GitHub OIDC SLSA Build provenance + separate Signed Git Tag.
EOF
		# NEVER sign with the compromised key; sign only with the replacement key.
		cmd_sign "${stmt}" --generation "${new_gen}" --out "${stmt}.new.minisig" --vault "${OP_VAULT}" \
			--comment "temzunari emergency_replacement gen=${new_gen} revokes_gen=${old_gen}"
	fi

	# Atomically transition statuses in keyring.json.
	python3 - "${KEYRING_PATH}" "${mode}" "${old_gen}" "${new_gen}" "${new_id}" "${now_utc}" "${cutoff_tag}" "${reason}" <<'PY'
import json, os, sys, tempfile

path, mode, old_gen, new_gen, new_id, now_utc, cutoff_tag, reason = sys.argv[1:9]
old_g, new_g = int(old_gen), int(new_gen)

with open(path, "r", encoding="utf-8") as fh:
    data = json.load(fh)

for k in data.get("keys", []):
    g = int(k.get("generation", -1))
    if g == old_g:
        k["successor_key_id"] = new_id
        if mode == "scheduled":
            k["status"] = "retired"
            k["retired_at"] = now_utc
        else:
            k["status"] = "revoked"
            k["revoked_at"] = now_utc
            k["revocation_reason"] = reason
            k["compromise_cutoff_tag"] = cutoff_tag
    elif g == new_g:
        k["status"] = "active"

parent = os.path.dirname(os.path.abspath(path))
fd, tmp_path = tempfile.mkstemp(prefix=".keyring.", suffix=".tmp", dir=parent)
try:
    with os.fdopen(fd, "w", encoding="utf-8") as fh:
        json.dump(data, fh, indent=2)
        fh.write("\n")
        fh.flush()
        os.fsync(fh.fileno())
    os.chmod(tmp_path, 0o644)
    os.replace(tmp_path, path)
except Exception:
    if os.path.exists(tmp_path):
        os.unlink(tmp_path)
    raise
PY

	printf '==> Completed %s key rotation: Gen %s (%s) -> Gen %s (%s)\n' \
		"${mode}" "${old_gen}" "${old_id}" "${new_gen}" "${new_id}"
	printf '    statement: %s\n' "${stmt}"
	printf '    next step: update SECURITY.md and VERIFY.md, then commit public keyring changes.\n'
}

cmd_verify() {
	if [ "$#" -lt 2 ]; then
		printf 'error: verify requires <file> <file.minisig>\n' >&2
		exit 2
	fi
	target_file="$1"
	sig_file="$2"
	shift 2

	require_active="0"
	while [ "$#" -gt 0 ]; do
		case "$1" in
			--require-active) require_active="1"; shift ;;
			*) printf 'error: unknown verify option: %s\n' "$1" >&2; exit 2 ;;
		esac
	done

	require_cmd minisign "install minisign"
	require_cmd python3 "python3 is required"

	sig_key_id="$(parse_sig_key_id "${sig_file}")"
	row="$(keyring_query by_key_id "${sig_key_id}")"
	gen="$(printf '%s' "${row}" | cut -f1)"
	key_id="$(printf '%s' "${row}" | cut -f2)"
	pub_rel="$(printf '%s' "${row}" | cut -f3)"
	status="$(printf '%s' "${row}" | cut -f4)"
	rev_reason="$(printf '%s' "${row}" | cut -f5)"
	cutoff_tag="$(printf '%s' "${row}" | cut -f6)"

	if [ "${status}" = "revoked" ]; then
		printf 'ERROR: signature uses REVOKED key Gen %s (%s) [cutoff=%s, reason=%s]\n' \
			"${gen}" "${key_id}" "${cutoff_tag}" "${rev_reason}" >&2
		exit 1
	fi

	if [ "${require_active}" = "1" ] && [ "${status}" != "active" ]; then
		printf 'ERROR: signature uses non-active key Gen %s (%s, status=%s) while --require-active is set\n' \
			"${gen}" "${key_id}" "${status}" >&2
		exit 1
	fi

	pub_abs="$(resolve_safe_pub_path "${pub_rel}")"
	minisign -Vm "${target_file}" -x "${sig_file}" -p "${pub_abs}"
	printf '==> Verified %s with Gen %s (%s, status=%s)\n' "${target_file}" "${gen}" "${key_id}" "${status}"
}

if [ "$#" -lt 1 ]; then
	usage >&2
	exit 2
fi

SUBCMD="$1"
shift

case "${SUBCMD}" in
	doctor) cmd_doctor "$@" ;;
	init) cmd_init "$@" ;;
	sign) cmd_sign "$@" ;;
	sign-release) cmd_sign_release "$@" ;;
	rotate) cmd_rotate "$@" ;;
	verify) cmd_verify "$@" ;;
	__internal_sign) cmd_internal_sign "$@" ;;
	-h|--help|help) usage ;;
	*)
		printf 'error: unknown command: %s\n' "${SUBCMD}" >&2
		usage >&2
		exit 2
		;;
esac
