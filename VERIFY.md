# Verifying Temzunari Release Artifacts

Every official Temzunari release is protected by **SLSA Build Level 2 provenance** (reusable workflow `_build-release.yml`, L3-ready via external builder separation), **offline Minisign signatures**, **GitHub Immutable Releases**, and **bit-for-bit reproducible builds**.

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

Download the public keyring from the repository (`keys/minisign/keyring.json` and the active `.pub` file) or use the active Gen 1 public key (`31625A40C7DDE146`):

```bash
# Direct verification with minisign (requires prehashed signature via -H):
minisign -Vm SHA256SUMS -H -P RWRG4d3HQFpiMWKrM1AFhZ114xdGVKMG8GFCyXb44dge+kwHEAivV/PF

# Or keyring-aware verification (automatically rejects revoked keys):
./scripts/key-ops.sh verify SHA256SUMS SHA256SUMS.minisig
```

## 3. Verify Artifact Checksums

```bash
sha256sum -c SHA256SUMS
```

## 4. Optional: Verify Bit-for-Bit Reproducibility

From a clean checkout of the release tag:

```bash
./scripts/verify-repro.sh --version <version>
```

Compare the resulting `SHA256SUMS` against the official release `SHA256SUMS`.
