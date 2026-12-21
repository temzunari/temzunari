# Key Management, Rotation, and Zero-Exposure Signing Policy

This document defines how Temzunari manages offline **Minisign** release signing keys, how keys are rotated or revoked without breaking historical verification (`v0.3.0` Go anchor and `bootstrap.lock` seeds), and how **1Password CLI (`op`)** enables key operations without exposing secret key material or passphrases to AI coding agents, logs, or shell history.

---

## 1. Dual-Layer Trust Architecture

Every official Temzunari release carries two independent cryptographic trust layers:

1. **Online Build Provenance (Keyless / OIDC)**: GitHub Actions Reusable Workflow (`_build-release.yml`) emits **SLSA Build Level 2** attestations via `actions/attest` (Sigstore / OIDC), verifiable with `gh attestation verify --signer-workflow ...`. *(Moving `_build-release.yml` into a separate isolated builder repository upgrades the same structure to SLSA Build Level 3.)*
2. **Offline Release Authenticity (Hardware / Vault Key)**: The repository maintainer signs `SHA256SUMS` offline using **Minisign** (Ed25519 default for broad verifier compatibility; opt-in SLH-DSA on Minisign 2.0+) before publishing the GitHub Draft Release as an **Immutable Release**.

Compromising CI alone cannot forge the offline Minisign signature; compromising the offline Minisign key alone cannot forge SLSA Build provenance from the GitHub Actions OIDC workflow.

---

## 2. Zero-Secret-Exposure Architecture (`1Password CLI` `op run`)

AI coding agents and automated terminal sessions must **never** observe private key contents or passphrases. All sensitive operations go through [`scripts/key-ops.sh`](../scripts/key-ops.sh) backed by **1Password CLI (`op`)**.

```mermaid
flowchart LR
    Caller["Developer or AI Agent"] -- "Fixed wrapper only" --> Script["scripts/key-ops.sh"]
    Script -- "op run (Secret Masking ON)" --> OP["1Password CLI"]
    OP -- "System Auth / Biometric Prompt" --> Human["Human Approves Unlock"]
    Human -- "Ephemeral child env only" --> Worker["Worker (set +x, umask 077)"]
    Worker -- "RAM tmpfs only" --> SHM["/dev/shm temp dir (chmod 600)"]
    Worker -- "stdin pipe (never argv)" --> Minisign["minisign"]
    Minisign -- "Public artifacts only (.pub / .minisig)" --> Out["Repo / Draft Release"]
    Worker -- "EXIT trap: shred -u & rm -rf" --> Wipe["Zero disk/stdout residue"]
```

### Security Invariants

1. **No direct secret reads**: AI agents must never run `op read`, `op item get`, `op document get`, or read private key files directly. Only [`scripts/key-ops.sh`](../scripts/key-ops.sh) may be invoked.
2. **Human approval gate**: Enable **1Password Desktop → Settings → Developer → Integrate with 1Password CLI** so every `op` invocation requires interactive OS/biometric approval by the maintainer.
3. **Forced Secret Masking**: `scripts/key-ops.sh` wraps secret-using subcommands in `op run` (and strictly forbids `--no-masking` / `OP_RUN_NO_MASKING`). Even if a subprocess crashes or prints an unexpected error, 1Password replaces secret values with `<concealed by 1Password>` before anything reaches stdout/stderr.
4. **RAM-only temporary key files**: Secret key material is materialized exclusively inside `/dev/shm` (tmpfs, never persisted to disk) with `umask 077`, and wiped on every exit path via `trap` (`shred -u` + `rm -rf`).
5. **No secrets in `argv` or shell trace**: `set +x` is enforced in every secret-handling path. Passphrases are sent only through pipes/file descriptors on `stdin` (never command-line arguments visible via `ps`).
6. **Anti-blind-signing gate**: `scripts/key-ops.sh sign-release <tag>` runs `gh attestation verify --signer-workflow <repo>/.github/workflows/_build-release.yml` on the downloaded `SHA256SUMS` before invoking offline Minisign signing, preventing accidental signing of a tampered Draft Release.
7. **Repository stores zero secrets and zero personal vault names**: [`.env.op.example`](../.env.op.example) documents placeholder environment variables only. Local overrides in `.env.op` (gitignored) are parsed with a strict key-value parser (never shell-`source`d). `keys/minisign/keyring.json` stores only public verification metadata—no vault or item names.

### One-Time Local Setup

1. Install `op` (1Password CLI), `minisign`, and `gh` (GitHub CLI).
2. In 1Password Desktop, enable **Settings → Developer → Integrate with 1Password CLI**.
3. Create a dedicated vault in 1Password and copy `.env.op.example` to `.env.op` (gitignored) with your chosen `TEMZUNARI_OP_VAULT`.
4. Run readiness check (reads no secrets):
   ```bash
   ./scripts/key-ops.sh doctor
   ```
5. Generate Generation 1 key pair (Ed25519 by default for maximum verifier compatibility; secret key and passphrase go directly from `/dev/shm` into 1Password via `op item create -` stdin JSON and are immediately shredded; only the public key and Key ID are written to `keys/minisign/`):
   ```bash
   ./scripts/key-ops.sh init --generation 1 --valid-from-tag v0.1.0
   ```

---

## 3. Public Keyring Schema (`keys/minisign/`)

All public keys are tracked in-repo so past Immutable Releases (including the `v0.3.0` Go final anchor and historical bootstrap seeds) remain permanently verifiable:

- `keys/minisign/keyring.json`: Machine-readable ledger of all key generations.
- `keys/minisign/gen<N>-<key_id>.pub`: Public key files (**`retired` keys are never deleted**).
- `keys/minisign/rotations/<YYYY-MM-DD>-gen<N>-to-gen<N+1>.txt` (+ `.old.minisig` / `.new.minisig`): Signed rotation statements for scheduled rotations.

### Key Statuses

| Status | Can sign new releases? | Accepted for verifying historical releases? | Notes |
|---|---|---|---|
| `active` | Yes (exactly one active key at a time) | Yes | Current default release signing key. |
| `retired` | No (except optional `.prev.minisig` during 1-release overlap) | Yes (for tags within its validity range) | Preserved permanently for historical Immutable Releases & DDC audits. |
| `revoked` | **Never** | **Rejected** (`verify` fails automatically) | Compromised or lost key; `compromise_cutoff_tag` records last known-good tag. |

---

## 4. Flow A: Scheduled Key Rotation (Overlap Rotation)

Follows **The Update Framework (TUF)** overlap and dual-authorization principles to rotate keys cleanly (recommended annually, or at major milestones such as `v1.0.0`).

### Procedure

1. **Execute rotation ceremony**:
   ```bash
   ./scripts/key-ops.sh rotate --mode scheduled --valid-from-tag vX.Y.Z
   ```
   Under 1Password human approval, the script automatically:
   - Generates Generation `N+1` in `/dev/shm` and stores its secret key + passphrase in 1Password (`minisign-gen<N+1>`), then shreds temporary files.
   - Writes `keys/minisign/gen<N+1>-<new_id>.pub`.
   - Creates a dated rotation statement in `keys/minisign/rotations/` naming both old and new Key IDs and `valid_from_tag`.
   - **Cross-signs** the rotation statement with **both** Generation `N` (`.old.minisig`) and Generation `N+1` (`.new.minisig`), proving continuity of authority.
   - Updates `keys/minisign/keyring.json` (marks Gen `N` as `retired` with `successor_key_id` and Gen `N+1` as `active`).
2. **Update public documentation**: Update the active public key block in [`SECURITY.md`](../SECURITY.md) and [`VERIFY.md`](../VERIFY.md), then commit the public artifacts.
3. **Overlap Window (minimum 1 release)**:
   - On the first release after rotation (`vX.Y.Z`), run:
     ```bash
     ./scripts/key-ops.sh sign-release vX.Y.Z --overlap-prev
     ```
   - This attaches both `SHA256SUMS.minisig` (signed by Gen `N+1`) and `SHA256SUMS.prev.minisig` (transition signature by Gen `N`) to the Draft Release before Immutable Publish.
   - Users pinning Gen `N` can verify the transition release and rotation statement, then upgrade their pinned key to Gen `N+1`.
4. **Close Overlap Window**: Starting with the subsequent release, sign with Gen `N+1` only. Keep Gen `N`'s `.pub` file and `retired` entry permanently in `keyring.json`.

---

## 5. Flow B: Emergency Key Revocation & Rotation (Compromise / Loss)

Use immediately if secret key exposure, device theft, or vault compromise is suspected. **No overlap window is granted for a compromised key.**

### Procedure

1. **Contain vault / credentials first**: Rotate 1Password account credentials / revoke affected device sessions before generating a replacement key.
2. **Revoke compromised key and issue replacement**:
   ```bash
   ./scripts/key-ops.sh rotate \
     --mode emergency \
     --cutoff-tag vX.Y.Z \
     --valid-from-tag vX.Y.(Z+1) \
     --reason "suspected key exposure on <date>"
   ```
   The script:
   - Immediately marks Generation `N` as `status: "revoked"` with `revoked_at`, `revocation_reason`, and `compromise_cutoff_tag` in `keys/minisign/keyring.json`.
   - **Does NOT cross-sign with the compromised key** (signatures from a compromised key carry zero trust).
   - Generates Generation `N+1` in a clean 1Password item, writes its `.pub` file, and emits a revocation advisory template in `keys/minisign/rotations/`.
3. **Re-anchor trust on independent axes**:
   - Commit the revocation and new public key with a **separate Git commit/tag signing key** (SSH/GPG hardware key independent from Minisign).
   - Update [`SECURITY.md`](../SECURITY.md) and [`VERIFY.md`](../VERIFY.md) with the revocation notice and `compromise_cutoff_tag`.
4. **Publish emergency patch release (`vX.Y.(Z+1)`)**:
   - Trigger the reusable SLSA provenance workflow (`_build-release.yml`) so the new release is independently anchored by **GitHub Actions OIDC (`actions/attest`)** and **GitHub Immutable Releases**.
   - Sign the Draft Release with Gen `N+1` only (never `--overlap-prev`) and publish.
   - Update `bootstrap.lock` (once in self-hosted phases) to require Gen `N+1`.
5. **Audit historical releases**:
   - Verify all releases after `compromise_cutoff_tag` against `gh attestation verify` and local 2x reproducible rebuilds (`scripts/verify-repro.sh`).

---

## 6. Verification with Keyring

Users and CI jobs can verify any release signature against the keyring (automatically rejecting `revoked` keys):

```bash
./scripts/key-ops.sh verify SHA256SUMS SHA256SUMS.minisig
```

Or verify directly with `minisign` using the public key pinned in [`SECURITY.md`](../SECURITY.md):

```bash
minisign -Vm SHA256SUMS -p keys/minisign/gen1-<key_id>.pub
```

---

## 7. Primary References

- 1Password CLI `op run` & Secret Masking — https://developer.1password.com/docs/cli/reference/commands/run/
- 1Password CLI Biometric / System Auth Integration — https://developer.1password.com/docs/cli/get-started/
- Minisign Specification & Manual (Frank Denis / `jedisct1`) — https://jedisct1.github.io/minisign/
- The Update Framework (TUF) Specification (Root Rotation & Revocation) — https://theupdateframework.github.io/specification/latest/
- GitHub Immutable Releases — https://docs.github.com/en/code-security/supply-chain-security/understanding-your-software-supply-chain/preventing-changes-to-your-releases
- GitHub Artifact Attestations (`actions/attest`) — https://docs.github.com/en/actions/security-for-github-actions/using-artifact-attestations
