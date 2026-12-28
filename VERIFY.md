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

## 4. Independent Clean-Room Rebuild (No Git Checkout Required)

Any external Linux x86-64 host or container can verify Minisign + SLSA provenance, unpack only the published `temzunari-<version>-src.tar.zst` archive into a clean room, run a perturbed 3-stage fixed-point rebuild, confirm bit-for-bit equality of `SHA256SUMS` and extracted binaries, and emit an optional third-party signed rebuild attestation:

```bash
./scripts/verify-release-rebuild.sh \
  --version <version> \
  --verify-slsa \
  --attestation-out rebuild-attestation.json
```

To verify locally from a git tag checkout across two distinct directory depths on the same host:

```bash
# 3-stage fixed-point bootstrap from pinned N-1 seed in bootstrap.lock
./scripts/bootstrap.sh --from-lock

# Two isolated release builds in distinct directory depths and noisy environments
./scripts/verify-repro.sh --version <version>
```

> **Note on Reproducibility vs. DDC**: Matching `SHA256SUMS` across independent runner VMs and external hosts via the pinned `N-1` seed proves deterministic, environment-independent builds within the self-hosted lineage; full Diverse Double-Compiling (DDC) additionally requires re-bootstrapping from an independently implemented seed lineage.
