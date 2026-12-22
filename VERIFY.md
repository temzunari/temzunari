# Verifying Temzunari Release Artifacts

Every official Temzunari release is protected by **SLSA Build Level 2 provenance** (reusable workflow `_build-release.yml`), **offline Minisign signatures**, **GitHub Immutable Releases**, **3-stage bit-for-bit fixed-point bootstrapping**, and **reproducible builds**.

## 1. Verify SLSA Build Provenance (Sigstore / OIDC)

Pin `--signer-workflow` to ensure the attestation came specifically from the official reusable release builder workflow:

```bash
gh attestation verify temzunari-<version>-linux-x86_64.tar.zst \
  -R temzunari/temzunari \
  --signer-workflow temzunari/temzunari/.github/workflows/_build-release.yml

gh attestation verify SHA256SUMS \
  -R temzunari/temzunari \
  --signer-workflow temzunari/temzunari/.github/workflows/_build-release.yml
```

## 2. Verify Offline Minisign Signature

Check the public keyring in [`keys/minisign/keyring.json`](./keys/minisign/keyring.json) (ensuring the key is not `revoked`) and verify the prehashed signature (`-H`) with the active Gen 1 public key (`31625A40C7DDE146`):

```bash
minisign -Vm SHA256SUMS -H -P RWRG4d3HQFpiMWKrM1AFhZ114xdGVKMG8GFCyXb44dge+kwHEAivV/PF
```

## 3. Verify Artifact Checksums

```bash
sha256sum -c SHA256SUMS
```

## 4. Verify Stage0 Bootstrap & Bit-for-Bit Reproducibility

From a clean checkout of a release tag:

```bash
# Fetch and verify the pinned N-1 stage0 seed from bootstrap.lock (SHA-256 + Minisign)
# and run a 3-stage fixed-point bootstrap (sha256(stage2) == sha256(stage3))
./scripts/bootstrap.sh --from-lock

# Run two isolated release builds in distinct directory depths and compare SHA256SUMS
./scripts/verify-repro.sh --version <version>
```

Compare the resulting `SHA256SUMS` against the official release `SHA256SUMS`.
