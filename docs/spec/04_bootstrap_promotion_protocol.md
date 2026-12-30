# Temzunari v3 Language Specification — Part 4: Pure Self-Hosted N-1 Bootstrap Promotion Protocol

## 1. Lineage & Trust Anchor Invariants

Temzunari maintains a **100% Pure Temzunari self-hosted compiler lineage** with zero external C, C++, Rust, Go, or LLVM toolchain dependencies:

1. **Pinned Cryptographic Stage0 (`bootstrap.lock`)**:
   - `bootstrap.lock` pins the exact N-1 official release (`BOOTSTRAP_VERSION`, `BOOTSTRAP_TAG`, `BOOTSTRAP_ARCHIVE_SHA256`, `BOOTSTRAP_BIN_SHA256`).
   - `scripts/fetch-bootstrap.sh --require-minisign` verifies:
     1. Archive SHA-256 against `BOOTSTRAP_ARCHIVE_SHA256` and `SHA256SUMS`;
     2. Offline Minisign prehashed (`-H`) Ed25519 signature against `keys/minisign/keyring.json`, enforcing key revocation (`status != "revoked"`, `compromise_cutoff_tag`) and SemVer 2.0.0 tag validity windows (`valid_from_tag <= BOOTSTRAP_TAG < successor.valid_from_tag`);
     3. Clean archive extraction and extracted `bin/temzunari` SHA-256 against `BOOTSTRAP_BIN_SHA256`.
2. **3-Stage Bit-for-Bit Fixed Point**:
   - `Stage 0` (`bootstrap.lock` seed) compiles current sources $\to$ `Stage 1`.
   - `Stage 1` compiles current sources $\to$ `Stage 2`.
   - `Stage 2` compiles current sources $\to$ `Stage 3`.
   - Release and CI full-tier builds strictly enforce $\text{sha256}(\text{Stage 2}) = \text{sha256}(\text{Stage 3})$ across all toolchain binaries (`temzunari`, `temzunari-lsp`, `temzunari-verify`), plus Cross-VM reproducibility under perturbed directory paths, `TZ`, `LANG`, `umask`, and thread counts.

---

## 2. Two-Stage Feature Promotion Protocol (`Stage N` $\to$ `Stage N+1`)

Because `Stage 1` compiles `packages/*` and `std/*` using the pinned **N-1 Stage0 compiler**, introducing a new language syntax, attribute, builtin, or `std` signature requires a disciplined two-stage cycle so temporary workarounds never accumulate as permanent technical debt:

```text
┌────────────────────────────────────────────────────────────────────────────┐
│ Stage N (Release vX.Y.0): Implement & Prove Feature                        │
│  1. Implement new syntax / attribute / builtin / type rule in `packages/*` │
│     using ONLY constructs supported by `bootstrap.lock` (vX.(Y-1).Z).      │
│  2. Exercise the new feature thoroughly in `e2e/**` & package `@test`s     │
│     compiled by the newly built `Stage 2/3` compiler (`temzunari-verify`). │
│  3. Cut SLSA L2 + Minisign Immutable Release `vX.Y.0`.                     │
│  4. Promote `bootstrap.lock` to `vX.Y.0` via `promote-bootstrap.sh`.       │
└───────────────────────────────────────┬────────────────────────────────────┘
                                        ▼
┌────────────────────────────────────────────────────────────────────────────┐
│ Stage N+1 (Immediate Post-Promotion Cleanup / Release vX.Y.1 or vX.(Y+1).0)│
│  1. `bootstrap.lock` now runs `vX.Y.0` as Stage 0!                         │
│  2. Adopt the new feature directly inside `packages/*` & `std/*`.          │
│  3. Delete all Stage N compatibility bridges (`@bootstrap_bridge`).        │
│  4. Verify `./scripts/bootstrap.sh --from-lock` + `./target/temzunari-verify`. │
└────────────────────────────────────────────────────────────────────────────┘
```

---

## 3. Mechanical Bridge Expiration (`@bootstrap_bridge`) & Stage0 Gate

### 3.1 First-Class `@bootstrap_bridge(remove_after: "vX.Y.Z")` Attribute

Whenever a temporary compatibility helper, adapter function, or dual codepath must exist inside `packages/*` or `std/*` during a `Stage N` transition, its declaration **must** carry:

```tmznr
@bootstrap_bridge(remove_after: "v2.6.0")
package function legacy_adapter(...) { ... }
```

- **Compile-Time Enforcement (`E0345`)**:
  - `tmz_front` parses labeled attribute arguments (`remove_after: "vX.Y.Z"`).
  - `tmz_sema` validates that `remove_after` is a valid SemVer 2.0.0 tag `vMAJOR.MINOR.PATCH` and compares it against `tmz_core.buildinfo.VERSION`.
  - As soon as `VERSION > remove_after` (i.e., when bumping version for the next release after `vX.Y.Z`), compilation **fails automatically with `E0345: bootstrap bridge expired after vX.Y.Z; remove legacy bridge now`**, making forgotten bootstrap shims impossible to ship!
- **Verification Gate Enforcement (`tmz_verify`)**:
  - `tmz_verify` additionally checks every `@bootstrap_bridge(remove_after: "...")` across `packages/**` and `std/**` against **both** `buildinfo.VERSION` and `bootstrap.lock`'s `BOOTSTRAP_TAG`: once `BOOTSTRAP_TAG >= remove_after` (meaning the Stage0 seed has already been promoted!), `tmz_verify` fails immediately if any expired bridge remains in the tree!

### 3.2 Stage0 Compatibility Gate (`tmz_verify`)

To catch accidental usage of unpromoted Stage N features inside `packages/*` within seconds during local development (without waiting for a full 3-stage release build):
- `tmz_verify` resolves the pinned `bootstrap.lock` Stage0 binary via `scripts/fetch-bootstrap.sh --require-minisign` and runs a fast clean-compile check (`temzunari check` / Stage 1 verification) across the entire workspace `packages/*` and `std/*` using the pinned Stage0 binary.
- Any N-1 compatibility regression fails the gate immediately with the exact Stage0 diagnostic.

---

## 4. Primary References

- Ken Thompson, *"Reflections on Trusting Trust"*, Communications of the ACM Vol. 27, No. 8, pp. 761–763, Aug 1984 (DOI: `10.1145/358198.358210`).
- David A. Wheeler, *"Fully Countering Trusting Trust through Diverse Double-Compiling (DDC)"*, PhD Dissertation, George Mason University, 2009.
- SLSA Specification v1.0, *Build Provenance & Isolated Ephemeral Environments*, https://slsa.dev/spec/v1.0/requirements
