# Temzunari Self-Hosting Roadmap (Zero-Go Migration)

> **Goal**: Transition Temzunari from its Pure Go bootstrap compiler to a **100% self-hosted, zero-Go** native toolchain while avoiding premature self-hosting traps via quantitative Go/No-Go gates, reproducible builds, SLSA Build Level 2 attestations (L3-ready reusable builder architecture), and Diverse Double-Compiling (DDC) verification.

---

## 1. Baseline Snapshot (2026-12-21)

Before starting the release train, the Pure Go compiler implementation consists of:

| Layer | Packages | Impl LOC | Test LOC | Total LOC |
|---|---|---:|---:|---:|
| **Frontend** | `source`, `diag`, `lexer`, `cst`, `parser`, `ast` | 20,953 | 7,721 | 28,674 |
| **Semantics & Mono** | `sema`, `layout`, `mono` | 30,361 | 4,194 | 34,555 |
| **Middle-End** | `mir`, `ir` | 23,398 | 4,240 | 27,638 |
| **Backend, ASM & Linker** | `codegen`, `asm`, `obj`, `linker`, `target`, `driver` | 35,149 | 10,071 | 45,220 |
| **Toolchain** | `lsp`, `project`, `cli`, `testrunner`, `docgen`, `formatter`, `fix`, `watch`, `playground` | 20,609 | 4,728 | 25,337 |
| **Total** | **26 internal packages** (+ `std/*.tmznr`: 25 modules, ~13.6k LOC) | **130,470** | **30,954** | **161,424** |

---

## 2. Five Structural Traps & Design Principles

Historical lessons from bootstrapped compilers identify five traps that stall or distort language development if self-hosting begins prematurely:

1. **Bootstrap Churn (Lockstep Hell)**: Changing language syntax/semantics while maintaining two compilers causes exponential churn.
   - *Countermeasure*: Freeze v1 language syntax and core `std` APIs before Phase 4, and restrict the self-hosted compiler source to a documented **Bootstrap Subset**.
2. **Compiler-Shaped Language Bias** (Laurence Tratt, 2013): Writing the compiler as the first large program skews ergonomics toward AST manipulation while hiding I/O, networking, and concurrency defects.
   - *Countermeasure*: Build and thoroughly review a non-compiler medium-sized application (`examples/tmz-kvs`, 3,000–5,000 LOC) exclusively in Temzunari before self-hosting.
3. **Debugging Hell**: Miscompilations or missing debug info turn every self-hosted bug into an unattributable mystery.
   - *Countermeasure*: Enforce 3-mode differential equivalence (`debug`, `release-safe`, `release-fast`), structured fuzzing, GDB/LLDB DWARF 5 verification, `.eh_frame` crash backtraces, and zero-leak `DebugAllocator` verification.
4. **Feedback Loop Collapse**: Slow builds kill iteration velocity.
   - *Countermeasure*: Validate Go toolchain speed on real projects first, and design the self-hosted compiler from day one around Data-Oriented Design (`InternPool`, index handles, phase arenas, deterministic hash seeds).
5. **Trusting Trust & Seed Fragility** (Ken Thompson, 1984; David A. Wheeler, 2005/2009): Removing the bootstrap compiler without a verified trust chain leaves binary seeds vulnerable to supply-chain attacks.
   - *Countermeasure*: Operate SLSA Build Level 2 (`actions/attest` + reusable workflow, L3-ready via external builder separation) + Minisign offline signing + GitHub Immutable Releases from `v0.1.0`, preserve the final Go compiler (`v0.3.0` / `archive/go-v0.3-final`), and run continuous **Diverse Double-Compiling (DDC)** bit-exact audits.

---

## 3. Quantitative Go/No-Go Gates

> **Rule**: Do not enter Phase 4 (self-hosted implementation) until **Gates 1–5** all pass. Do not delete Go code (Phase 6) until **Gate 6** passes.

| Gate | Domain | Quantitative Exit Criteria | Target Unit |
|---|---|---|---|
| **Gate 1** | **Release Pipeline Proven** | `v0.1.0` shipped via reproducible 2x-build check, SLSA Build Level 2 (`actions/attest` + `--signer-workflow` verification), Minisign offline signing, GitHub Immutable Release, verified in a clean Linux environment without Go. | Unit 1 (`v0.1.0`) |
| **Gate 2** | **Non-Compiler Real App** | `examples/tmz-kvs` (3k–5k LOC) built solely in Temzunari; 3-perspective review complete (Ergonomics, Production Quality, Bug Audit); 0 P0/P1 compiler or `std` bugs remaining. | Unit 2 (`v0.2.0`) |
| **Gate 3** | **Spec & `std` Freeze** | v1 specification, ABI/CLI contracts, and `Bootstrap Subset` documented and frozen; implementation-independent black-box **Conformance Test Suite** passes 100%. | Unit 3 (`v0.3.0`) |
| **Gate 4** | **Correctness & Debugging** | 3-mode (`debug`/`release-safe`/`release-fast`) exact output equivalence; extended fuzzing finds 0 crashes/miscompilations; GDB/LLDB stepping, `.eh_frame` backtraces, and `DebugAllocator` 0 leaks verified on real apps. | Unit 3 (`v0.3.0`) |
| **Gate 5** | **Speed & Scalability** | `tmz-kvs` clean build < 3s, incremental build < 0.8s, `temzunari test` < 3s; 50k LOC synthetic workspace (`SHN_XINDEX`) builds, links, and runs cleanly within stable memory bounds. | Unit 3 (`v0.3.0`) |
| **Gate 6** | **Fixed-Point, DDC & Parity** | (1) 100% E2E / Conformance / `std` / `tmz-kvs` parity with Go `v0.3.x`, (2) **3-Stage Fixed-Point**: `SHA256(Stage 2) == SHA256(Stage 3)`, (3) **DDC Proof**: `SHA256(Stage 2 via Go v0.3.x) == SHA256(Stage 2 via Prebuilt Seed)`, (4) compile time <= 1.5x Go, peak memory <= 1.0x Go, runtime perf >= Go, (5) full build/test/release succeeds in a zero-Go container. | Unit 8 (`v0.9.0-rc.N`) |

---

## 4. Release Train (1 Work Unit = 1 Release)

Each unit is sized to run autonomously for a long, cohesive engineering cycle while ending at a clean release tag and verifiable exit gate.

```mermaid
flowchart TD
    U1["Unit 1: v0.1.0 (Go) - Hygiene, Docs, Release Pipeline & Key Ops"]
    U2["Unit 2: v0.2.0 (Go) - tmz-kvs Demo, Bug Fixes & 3-Lens Review"]
    U3["Unit 3: v0.3.0 (Go Final Anchor) - Spec Freeze, Conformance & 50k LOC"]
    G15{"Go/No-Go: Gates 1-5"}
    U4["Unit 4: v0.9.0-alpha.1 - DOD Foundation, Oracle & Hello Slice (S1)"]
    U5["Unit 5: v0.9.0-alpha.2 - Bootstrap Subset & First Self-Compile (S2)"]
    U6["Unit 6: v0.9.0-alpha.3 - Full v1 Spec, std, ASM, Opts & DWARF5 (S3)"]
    U7["Unit 7: v0.9.0-alpha.4 - Full Toolchain Replacement CLI/LSP (S4)"]
    U8["Unit 8: v0.9.0-rc.1..N - Fixed-Point, DDC & Zero-Go CI Shadow"]
    G6{"Go/No-Go: Gate 6"}
    U9["Unit 9: v1.0.0 (Zero-Go) - Remove Go & Pure Self-Hosted Release"]

    U1 --> U2 --> U3 --> G15
    G15 -- Pass --> U4 --> U5 --> U6 --> U7 --> U8 --> G6
    G6 -- Pass --> U9
```

| Unit | Release Tag | Implementation | Scope & Deliverable | Approximate Size | Exit Gate |
|---|---|---|---|---|---|
| **Unit 1** | **`v0.1.0`** | Go | Logical commit hygiene, baseline metrics, `docs/ROADMAP.md`, `docs/KEY_MANAGEMENT.md`, zero-exposure `op` CLI signing (`scripts/key-ops.sh`), `internal/buildinfo`, reproducible build & 2x-verify scripts, SLSA Build L2 (`actions/attest` + reusable workflow) + Draft-First Immutable Release CI, Zizmor, OpenSSF Scorecard. | Hygiene + ~2k LOC | **Gate 1** |
| **Unit 2** | **`v0.2.0`** | Go | Temzunari-only `examples/tmz-kvs` (WAL storage + concurrent HTTP/1.1 & RESP KVS + bench CLI, 3k–5k LOC), Go reference benchmark comparison, P0/P1 compiler/`std` bug fixes with regression tests, and 3-perspective review report (Ergonomics, Production Quality, Bug Audit). | ~4k–6k LOC | **Gate 2** |
| **Unit 3** | **`v0.3.0`** | Go (**Final Anchor**) | Author-approved minimal spec/`std` refinements, frozen v1 specification & `Bootstrap Subset`, black-box Conformance Test Suite, 50k LOC synthetic stress test, extended fuzzing, freeze `archive/go-v0.3-final`. | ~3k–5k LOC | **Gates 3–5** |
| **Unit 4** | **`v0.9.0-alpha.1`** | Temzunari + Go | `compiler/` workspace skeleton, DOD infrastructure (`InternPool`, arenas, deterministic `HashMap`), Lockstep Oracle harness, vertical slice S1 (`hello.tmznr` -> native ELF execution, 0 leaks). | ~6k–10k LOC | S1 Oracle PASS |
| **Unit 5** | **`v0.9.0-alpha.2`** | Temzunari + Go | Bootstrap Subset full implementation (structs, enums, generics, traits, pattern matching, `defer`/`errdefer`, `?`+`From`, multi-module, core `std`). | ~25k–35k LOC | **First Self-Compile (`Stage 1 -> Stage 2`)** |
| **Unit 6** | **`v0.9.0-alpha.3`** | Temzunari + Go | Full v1 language (Capless escape analysis, Maranget exhaustiveness, `comptime`/hygienic macros, `*dyn`, `extern "C"`), all 25 `std` modules, Pure Temzunari x86-64 assembler, IR opts, DWARF 5 / `.eh_frame` / SFrame V3 / security hardening. *(May split into 6a: Lang+std+ASM and 6b: Opts+Debug+Security if needed.)* | ~35k–45k LOC | 109+ E2E, Conformance & `tmz-kvs` 3-mode match |
| **Unit 7** | **`v0.9.0-alpha.4`** | Temzunari + Go | Full toolchain parity: 18-subcommand CLI, `temzunari.toml`/`lock`/`[workspace]`, Landlock+seccomp `build.tmznr`, `test`/`bench`/`fuzz`/`fmt`/`fix`/`doc`/`--watch`, `temzunari-lsp`. | ~18k–22k LOC | CLI/LSP 100% contract parity |
| **Unit 8** | **`v0.9.0-rc.1..N`** | Temzunari + Go | `Stage 2 == Stage 3` bit-exact fixed-point, automated DDC audit (`Go v0.3.0` vs `rc.(N-1)` Seed), performance & memory tuning, zero-Go CI & release shadow runs. | Verification & tuning | **Gate 6** |
| **Unit 9** | **`v1.0.0`** | **Temzunari Only (Zero-Go)** | Remove all `.go` files, `go.mod`, and Go CI from `main`; promote `compiler/`; pin `bootstrap.lock` to `v0.9.0-rc.last`; build, DDC-audit, and publish `v1.0.0` Immutable Release in a zero-Go environment. | Migration & removal | **Zero-Go `v1.0.0` Shipped** |

---

## 5. Post-v1.0 Evolution (v2 Architecture)

After `v1.0.0` stabilizes on the self-hosted loop (`v1.(N-1)` Seed -> `v1.N`), v2 engineering focuses on:
- **Compiler Backend & Optimization**: `regalloc2` (backtracking + live-range splitting) for release builds, TPDE single-pass fast backend for debug builds, MemorySSA, Acyclic E-Graphs (`ægraph`).
- **Multi-Target & O(1) Bootstrap**: `aarch64-linux`, `wasm32-wasi`, PE32+/Mach-O targets, and migrating to a compact Wasm bootstrap seed (inspired by Zig's `zig1.wasm`).

---

## 6. Primary References

- Ken Thompson, *"Reflections on Trusting Trust"*, CACM 27(8), 1984 — DOI `10.1145/358198.358210`
- David A. Wheeler, *"Fully Countering Trusting Trust through Diverse Double-Compiling (DDC)"*, 2005/2009 — https://dwheeler.com/trusting-trust/
- Laurence Tratt, *"The Bootstrapped Compiler and the Damage Done"*, 2013 — https://tratt.net/laurie/blog/2013/the_bootstrapped_compiler_and_the_damage_done.html
- Russ Cox, *"Go 1.5 Bootstrap Plan"*, 2015 — https://go.googlesource.com/proposal/+/master/design/go15bootstrap.md
- Russ Cox, *"Perfectly Reproducible, Verified Go Toolchains"*, 2023 — https://go.dev/blog/rebuild
- Andrew Kelley, *"Goodbye to the C++ Implementation of Zig"*, 2022 — https://ziglang.org/news/goodbye-cpp/
- SLSA Specification v1.2 (Build & Source Tracks) — https://slsa.dev/spec/v1.2/
- GitHub Artifact Attestations (`actions/attest`) — https://docs.github.com/en/actions/security-for-github-actions/using-artifact-attestations
- GitHub Immutable Releases — https://docs.github.com/en/code-security/supply-chain-security/understanding-your-software-supply-chain/preventing-changes-to-your-releases
- The Update Framework (TUF) Specification — https://theupdateframework.github.io/specification/latest/
- Reproducible Builds Project — https://reproducible-builds.org/docs/
