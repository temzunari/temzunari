# Temzunari Release Runbook

This runbook documents the end-to-end process for cutting a reproducible, **SLSA Build Level 2** attested (reusable workflow architecture, L3-ready via external builder separation), offline-signed **GitHub Immutable Release**.

---

## 1. One-Time GitHub Repository Security Checklist

Before cutting `v0.1.0`, verify these settings in GitHub Repository Settings:

- [x] **Immutable Releases**: Settings → General → Releases → Enable **Immutable releases**.
- [x] **Actions Default Permissions & Exact SHA Allowlist**: Settings → Actions → General → Workflow permissions → **Read repository contents and packages permissions**, **Require actions to be pinned to a full-length commit SHA**, and restrict third-party actions in `selected-actions` to **exact commit SHAs** (no `@*` wildcards).
  - Note: When updating third-party actions via `pinact run -u`, update the exact SHA entries in Organization/Repository `selected-actions` before pushing.
- [x] **Branch & Tag Rulesets (`protect-main`, `protect-tags`)**: `main` enforces deletion/force-push protection and linear history (`bypass_actors: []`); all tags (`~ALL`) enforce deletion/update/force-push protection (`bypass_actors: []`).
- [x] **Secret Scanning & Private Vulnerability Reporting**: Enable Secret Scanning, Push Protection, Dependabot Security Updates, and Private Vulnerability Reporting *(non-provider patterns & validity checks require GitHub Secret Protection if enabled later)*.
- [ ] **Public Repository Note for Scorecard**: `.github/workflows/scorecard.yml` uses `publish_results: true`, which requires the repository to be **public** (with Code Scanning enabled). Disable `publish_results` if testing in a private fork.
- [ ] **Minisign Key Initialization**: Copy `.env.op.example` to `.env.op`, set `TEMZUNARI_OP_VAULT`, and run `./scripts/key-ops.sh doctor` then `./scripts/key-ops.sh init --generation 1 --valid-from-tag v0.1.0` (see [`docs/KEY_MANAGEMENT.md`](./KEY_MANAGEMENT.md)).

---

## 2. Release Artifact Contract

Go-phase releases (`v0.1.0`–`v0.3.x`) and self-hosted releases (`v0.9.0-rc.N`–`v1.x`) share the exact same distribution contract:

| File | Purpose |
|---|---|
| `temzunari-<version>-linux-x86_64.tar.zst` | Deterministic binary archive (`bin/temzunari`, `bin/temzunari-lsp`, `LICENSE`, `README.md`, `SECURITY.md`, `VERIFY.md`) |
| `temzunari-<version>-src.tar.zst` | Deterministic source archive (`git archive` + fixed `SOURCE_DATE_EPOCH` + `zstd -T1`) |
| `temzunari-<version>-sbom.spdx.json` | Deterministic SPDX 2.3 SBOM (zero external Go module dependencies) |
| `SHA256SUMS` | Sorted SHA-256 checksums for all archives and SBOM |
| `SHA256SUMS.minisig` | Offline Minisign signature (attached before Immutable Publish) |
| `SHA256SUMS.prev.minisig` | *(Optional, only during 1-release scheduled rotation overlap window)* |
| GitHub Attestation Bundle | Sigstore OIDC SLSA Build Level 2 provenance via `actions/attest` (reusable workflow `_build-release.yml`) |

---

## 3. Cutting a Release (Draft-First Immutable Flow)

### Step 1: Local Pre-Flight Verification

```bash
mise exec -- go test -race -cover ./...
mise exec -- golangci-lint run ./...
mise exec -- pinact run -u --check
./scripts/verify-repro.sh --version 0.1.0-rc.1
```

### Step 2: Dry-Run via `workflow_dispatch`, then Tag & Trigger Draft Release

> [!IMPORTANT]
> Because the `protect-tags` ruleset enforces `~ALL` tag immutability with zero bypass actors, **any pushed tag (including `-rc.1`) is permanent and cannot be deleted or moved**. Always dry-run via `workflow_dispatch` first before pushing a tag.

1. Run a tag-free dry-run via GitHub Actions `workflow_dispatch` on `Release` (e.g. `version = 0.1.0-rc.1`) and verify tests, 2x reproducibility, and SLSA attestation succeed.
2. Once the dry-run is green, push the release tag (`v0.1.0-rc.1` for full Draft/Minisign rehearsal, then `v0.1.0`):

```bash
git tag -a v0.1.0 -m "Temzunari v0.1.0"
git push origin main v0.1.0
```

GitHub Actions (`.github/workflows/release.yml` -> `_build-release.yml`) automatically:
1. Verifies tag-to-version alignment.
2. Runs `go test -race ./...` and `golangci-lint run ./...`.
3. Runs `scripts/verify-repro.sh` across two independent directories and **aborts if any SHA-256 differs**.
4. Builds final release artifacts via `scripts/build-release.sh`.
5. Generates SLSA Build Level 2 provenance via `actions/attest` and exports `SHA256SUMS` digest to `draft-release` to guard against artifact tampering.
6. Verifies the downloaded `SHA256SUMS` digest against the build output and creates a **Draft Release** with explicit asset paths attached (leaving it unpublished so the offline Minisign signature can be attached before immutability locks).

### Step 3: Offline Minisign Signature (Zero-Secret-Exposure)

Once the workflow succeeds and the Draft Release is ready:

```bash
# Downloads SHA256SUMS from the draft, verifies its CI SLSA provenance via
# `gh attestation verify --signer-workflow ...` (anti-blind-signing gate),
# signs via 1Password CLI (`op run` + system auth), self-verifies against
# keys/minisign/keyring.json, and uploads SHA256SUMS.minisig to the draft.
./scripts/key-ops.sh sign-release v0.1.0
```

*(During a scheduled key rotation overlap release, pass `--overlap-prev` to also attach `SHA256SUMS.prev.minisig`.)*

### Step 4: Publish as Immutable Release

Inspect the Draft Release assets in GitHub UI (or `gh release view v0.1.0`), then publish:

```bash
gh release edit v0.1.0 --draft=false
```

Once published under Immutable Releases, neither the Git tag nor any attached asset can ever be modified or replaced.

### Step 5: Clean Environment Verification (Gate 1 Check)

Verify the published release on a clean Linux container without Go installed:

```bash
gh release download v0.1.0 -R temzunari/temzunari --dir /tmp/tmz-verify
cd /tmp/tmz-verify
gh attestation verify temzunari-0.1.0-linux-x86_64.tar.zst \
  -R temzunari/temzunari \
  --signer-workflow temzunari/temzunari/.github/workflows/_build-release.yml
sha256sum -c SHA256SUMS
minisign -Vm SHA256SUMS -p /path/to/keys/minisign/gen1-<key_id>.pub
tar --zstd -xf temzunari-0.1.0-linux-x86_64.tar.zst
./temzunari-0.1.0-linux-x86_64/bin/temzunari version --verbose
./temzunari-0.1.0-linux-x86_64/bin/temzunari version --json
```
