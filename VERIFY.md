# Verifying Temzunari Release Artifacts

Every official Temzunari release is protected by **SLSA v1.2 Build Level 3 provenance**, **offline Minisign signatures**, **GitHub Immutable Releases**, and **bit-for-bit reproducible builds**.

## 1. Verify SLSA Build Provenance (Sigstore / OIDC)

Using the GitHub CLI (`gh`):

```bash
gh attestation verify temzunari-<version>-linux-x86_64.tar.zst \
  --owner temzunari \
  --repo temzunari/temzunari
gh attestation verify SHA256SUMS \
  --owner temzunari \
  --repo temzunari/temzunari
```

## 2. Verify Offline Minisign Signature

Download the public keyring from the repository (`keys/minisign/keyring.json` and the active `.pub` file) or use the active public key listed in `SECURITY.md`:

```bash
# Direct verification with minisign:
minisign -Vm SHA256SUMS -p keys/minisign/<active-key>.pub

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
