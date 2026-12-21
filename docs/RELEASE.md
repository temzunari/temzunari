# Temzunari Release Runbook

This runbook documents the end-to-end process for cutting a reproducible, SLSA v1.2 Build Level 3 attested, offline-signed **GitHub Immutable Release**.

---

## 1. One-Time GitHub Repository Security Checklist

Before cutting `v0.1.0`, verify these settings in GitHub Repository Settings:

- [ ] **Immutable Releases**: Settings → General → Releases → Enable **Immutable releases**.
- [ ] **Actions Default Permissions**: Settings → Actions → General → Workflow permissions → **Read repository contents and packages permissions**.
- [ ] **Branch Protection (`main`)**: Require status checks (`CI / check`), disallow force-push, disallow branch deletion, recommend signed commits.
- [ ] **Minisign Key Initialization**: Run `./scripts/key-ops.sh doctor` and `./scripts/key-ops.sh init --generation 1 --valid-from-tag v0.1.0` (see [`docs/KEY_MANAGEMENT.md`](./KEY_MANAGEMENT.md)).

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
| GitHub Attestation Bundle | Sigstore OIDC SLSA v1.2 Build Level 3 provenance via `actions/attest` |

---

## 3. Cutting a Release (Draft-First Immutable Flow)

### Step 1: Local Pre-Flight Verification

```bash
mise exec -- go test -race -cover ./...
mise exec -- golangci-lint run ./...
mise exec -- pinact run -u --check
./scripts/verify-repro.sh --version 0.1.0-rc.1
```

### Step 2: Tag & Trigger Isolated Build (Draft Release)

Always rehearse with a `-rc.1` tag first, then cut the final tag:

```bash
git tag -s v0.1.0 -m "Temzunari v0.1.0"
git push origin main v0.1.0
```

GitHub Actions (`.github/workflows/release.yml` -> `_build-release.yml`) automatically:
1. Verifies tag-to-version alignment.
2. Runs `go test -race ./...` and `golangci-lint run ./...`.
3. Runs `scripts/verify-repro.sh` across two independent directories and **aborts if any SHA-256 differs**.
4. Builds final release artifacts via `scripts/build-release.sh`.
5. Generates SLSA v1.2 Build Level 3 provenance via `actions/attest`.
6. Creates a **Draft Release** with all assets attached (leaving it unpublished so the offline Minisign signature can be attached before immutability locks).

### Step 3: Offline Minisign Signature (Zero-Secret-Exposure)

Once the workflow succeeds and the Draft Release is ready:

```bash
# Downloads SHA256SUMS from the draft, signs via 1Password CLI (`op run` + system auth),
# self-verifies against keys/minisign/keyring.json, and uploads SHA256SUMS.minisig to the draft.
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
gh attestation verify temzunari-0.1.0-linux-x86_64.tar.zst -R temzunari/temzunari
sha256sum -c SHA256SUMS
minisign -Vm SHA256SUMS -p /path/to/keys/minisign/gen1-<key_id>.pub
tar --zstd -xf temzunari-0.1.0-linux-x86_64.tar.zst
./temzunari-0.1.0-linux-x86_64/bin/temzunari version --verbose
./temzunari-0.1.0-linux-x86_64/bin/temzunari version --json
```
