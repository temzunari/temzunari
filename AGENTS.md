# AGENTS.md

Instructions for AI coding agents working on Temzunari.

## Project Overview

- **Scope & Ownership**: Temzunari is a solo-authored personal hobby programming language and **fully self-hosted native compiler + LSP** maintained solely by `drumato`. External contributions are not accepted.
- **Implementation**: **100% Pure Temzunari** (`temzunari.toml` workspace of 14 packages under `packages/`, **zero external dependencies**).
- **Target**: Generates statically linked, no-libc Linux x86-64 ELF64 Static-PIE executables directly via a custom backend (`tmz_x86_64`), pure-Temzunari x86-64 assembler (`tmz_binfmt.asm_x86` for external `import asm`), ELF64 writer, DWARF 5 / `.eh_frame` / `.sframe` V3 emitter, and in-process static linker with **zero external toolchain dependencies**.
- **Terminology**: A workspace contains **packages** (`[package]` in `temzunari.toml`, `package` visibility modifier, `packages/` directory); each package contains **modules** (`.tmznr` files imported via `import`).

## Toolchain & Commands

The self-hosted compiler, LSP, and integrated verification binaries live in `target/temzunari`, `target/temzunari-lsp`, and `target/temzunari-verify` (untracked, built via `./scripts/bootstrap.sh`). `mise.toml` pins `pinact` for GitHub Actions SHA pinning.

- **3-stage self-hosting bootstrap & bit-for-bit fixed-point build**:
  `./scripts/bootstrap.sh` (or `./scripts/bootstrap.sh --from-lock` / `./scripts/bootstrap.sh --seed /path/to/seed`)
- **Fetch & verify pinned stage0 seed (`bootstrap.lock` + `keys/minisign/keyring.json` tag-boundary check)**:
  `./scripts/fetch-bootstrap.sh --require-minisign`
- **Build compiler / LSP / verification suite directly**:
  `./target/temzunari build packages/tmz_cli -o target/temzunari --mode=release-safe`
  `./target/temzunari build packages/tmz_lsp_bin -o target/temzunari-lsp --mode=release-safe`
  `./target/temzunari build packages/tmz_verify -o target/temzunari-verify --mode=release-safe`
- **Run a single package's unit tests, coverage-guided fuzzer, or MIR mutation tests**:
  `./target/temzunari test packages/<package> --mode=release-safe`
  `./target/temzunari fuzz packages/<package> --iters=200 --corpus-dir=<dir> --artifact-dir=<dir>`
  `./target/temzunari mutate packages/<package> --min-score=80`
- **Run full Pure-Temzunari verification suite (AST guardrails, keyring, 14 packages, in-process parallel E2E x 3 modes + `.stderr` UI goldens, ELF64/CET/RELRO/DWARF5/SFrameV3/GC, Stage0 compatibility, scaling/50k-LOC/RSS, LSP, `examples/tmz-kvs`, coverage fuzz, zero-libc `FROM scratch` container)**:
  `./target/temzunari-verify --prebuilt-bin ./target/temzunari --prebuilt-lsp ./target/temzunari-lsp`
- **Verify bit-for-bit release reproducibility (2x isolated directory builds)**:
  `./scripts/verify-repro.sh --version 1.0.0`
- **Override sysroot `std` directory (`../lib/std` or `./std` resolved automatically by default)**:
  `./target/temzunari compile <path.tmznr> --std-dir ./std -o <out>` (or `TEMZUNARI_STD_DIR=/path/to/std`)
- **Compile a `.tmznr` source file**:
  `./target/temzunari compile <path.tmznr> -o <out> [--mode=debug|release-safe|release-fast] [--emit=mir|ir|asm|layout|obj|archive]`
- **Pin GitHub Actions after editing `.github/workflows/*.yml`**:
  `mise exec -- pinact run -u`

## Architecture & Pipeline Invariants

```text
Source (packages/tmz_core: source, diag, intern, target, buildinfo)
  -> Lexer & Parser / CST & AST (packages/tmz_front)   # Lossless token + CST + error recovery + AST
  -> Sysroot Stdlib (std/*.tmznr & lib/std)            # Disk sysroot resolved via --std-dir / TEMZUNARI_STD_DIR / ../lib/std / ./std
  -> Macro, Sema, Layout & Mono (packages/tmz_sema)    # Hygienic macros, comptime, typecheck, ABI layout, monomorphization
  -> MIR & Braun SSA IR (packages/tmz_middle)          # Place-based CFG, Capless escape analysis, RPO, inlining, full-CFG Mem2Reg, SROA, DCE
  -> x86-64 Codegen (packages/tmz_x86_64)              # MachIR, SysV AMD64 ABI, SIB addressing, Wimmer & Franz SSA Linear Scan, peephole, encoder (CET, Stack Clash, Stack Canary, .eh_frame, per-fn .text.<fn>)
  -> Binary Formats & Linker (packages/tmz_binfmt)     # Pure-Temzunari x86-64 asm, ELF64 .o, .a archive, DWARF 5, .eh_frame, .sframe V3, Static-PIE/RELRO/GC linker
  -> Project, Sandbox & Tools (packages/tmz_project, tmz_tools, tmz_testrunner, tmz_lsp, tmz_driver, tmz_cli, tmz_lsp_bin, tmz_verify)
```

- **Formal Language Specifications**: Bilingual normative v3 specifications live under `docs/spec/` (English) and `docs/spec/ja/` (Japanese). Update both whenever grammar, typing, capability/lifetime, ABI, or runtime trap semantics change.
- **N-1 Stage0 bootstrap invariant**: Compiler sources under `packages/` must always compile cleanly with the pinned `bootstrap.lock` stage0 seed (enforced by `temzunari-verify`'s Stage0 compatibility gate). Never use newly added language or `std` features inside `packages/` until a release containing them is published and `bootstrap.lock` is promoted. Any temporary Stage0 bridge helper must carry `@bootstrap_bridge(remove_after: "vX.Y.Z")` (enforced via `E0345` per SemVer 2.0.0 §11) and must be removed immediately after promotion.
- **Lossless frontend invariant**: Reconstructing source text from lexer tokens or CST leaves must match the original input byte-for-byte, even on syntax errors.
- **IR verification invariant**: Always keep `mir_verify.verify_program` and `ir_opt.verify_ir_module` green after every lowering or optimization pass.
- **3-stage fixed-point invariant**: Any compiler change must preserve `sha256(stage2) == sha256(stage3)` across `temzunari`, `temzunari-lsp`, and `temzunari-verify`.
- **Build modes**: `debug` (unoptimized + safety traps), `release-safe` (optimized + safety traps + stack protector), `release-fast` (optimized, traps omitted).

## Anti-AI-Slop Guardrails & Definition of Done

Every change is mechanically checked by `packages/tmz_verify/src/arch_lint.tmznr`:

- **File LOC budget (`<= 1,200` LOC)**: Every new `.tmznr` file must stay `<= 1,200` lines. Legacy files listed in `LEGACY_FILE_LOC_RATCHET` are shrinking-only and must never increase in line count.
- **Function LOC & Cognitive Complexity (`<= 120` LOC, CC `<= 25`)**: Keep functions `<= 120` LOC and SonarSource Cognitive Complexity `<= 25`; split deep control flow into focused helpers rather than nesting loops/switches.
- **Zero copy-paste clones (`< 30` tokens)**: Zero Type-1/Type-2 normalized token clones of `>= 30` tokens across `packages/` and `std/`; extract shared parameterized helpers instead of duplicating code.
- **Zero No-op CLI flags or `@attributes`**: Every CLI flag in `tmz_cli` and every `@attribute` in `tmz_sema` must wire end-to-end into observable compiler or runtime behavior (`E0165` rejects dead/unknown attributes).
- **Algorithmic scaling & test strength**: Compiler passes must scale sub-quadratically ($T(8000) / T(2000) \le 6.5$ in `temzunari-verify`), and new unit tests must assert boundary conditions (`temzunari mutate`).

## Coding, Testing & Hygiene Rules

- **Zero external dependencies**: Keep all 14 workspace packages and `std/` 100% pure Temzunari with zero external dependencies.
- **Error handling**: Handle `Result` / `Option` explicitly (`?`, `switch`, `if let`); never silently discard fallible errors.
- **E2E tests**: Samples under `e2e/**/*.tmznr` declare expectations via `// Output:`, `// CompileError:` (paired with byte-exact `.stderr` UI golden files and structured JSON span checks), or `// Trap: R000X` comment blocks and are verified across all 3 build modes by `target/temzunari-verify`.
- **GitHub Actions**: Never reference mutable action tags; always run `mise exec -- pinact run -u` to pin full commit SHAs.
- **Secret & Key Hygiene**: Never read, print, or inspect private signing keys, passphrases, or local `.env*` files, and never commit secrets or private operational tooling to this repository.
- **Repository hygiene**: Never commit local scratch/task files (e.g., `TASKS.md`), compiled binaries (`target/`, `dist/`), profiles, or secrets.
