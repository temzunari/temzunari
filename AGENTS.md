# AGENTS.md

Instructions for AI coding agents working on Temzunari.

## Project Overview

- **Scope & Ownership**: Temzunari is a solo-authored personal hobby programming language and native compiler maintained solely by `drumato`. External contributions are not accepted.
- **Implementation**: Pure Go (`go.mod` has **zero external Go module dependencies** — do not add third-party Go dependencies unless explicitly requested).
- **Target**: Generates statically linked, no-libc Linux x86-64 ELF64 executables directly via a custom backend, Pure Go x86-64 assembler (`internal/asm` for external `import asm`), ELF64 writer, and in-process static linker with **zero external toolchain dependencies**.

## Toolchain & Commands

Toolchain versions are managed by `mise` (`mise.toml`: `go`, `golangci-lint`, `pinact`). Run commands via `mise exec -- ...` if shims are not active on `PATH`.

- **Build all packages**:
  `mise exec -- go build ./...`
- **Run a single package's tests (preferred for fast iteration)**:
  `mise exec -- go test -race ./internal/<pkg>`
- **Run a single E2E sample**:
  `mise exec -- go test -v -run 'TestE2E/debug/<rel_path>' .`
- **Run full test suite**:
  `mise exec -- go test -race -cover ./...`
- **Run benchmarks (`benchstat`-compatible)**:
  `mise exec -- go test -run=^$ -bench=. -benchmem ./...`
- **Run fuzz tests (smoke example)**:
  `mise exec -- go test -fuzz=FuzzTokenize -fuzztime=5s ./internal/lexer`
- **Run linter (must report 0 issues)**:
  `mise exec -- golangci-lint run ./...`
- **Pin GitHub Actions after editing `.github/workflows/*.yml`**:
  `mise exec -- pinact run -u`
- **Compile a `.tmznr` source file**:
  `mise exec -- go run . compile <path.tmznr> -o <out> [--mode=debug|release-safe|release-fast] [--emit=mir|ir|asm]`

## Architecture & Pipeline Invariants

```text
Source (internal/source, internal/diag)
  -> Lexer (internal/lexer)           # Lossless token + trivia stream, O(N)
  -> Parser / CST (internal/parser, internal/cst)  # Lossless CST + error recovery
  -> AST (internal/ast)               # Syntax validation & lowering
  -> Macro & Sema (internal/sema)     # Hygienic macro expansion, typecheck, comptime
  -> Layout & Mono (internal/layout, internal/mono) # ABI layout & reachable monomorphization
  -> MIR (internal/mir)               # Place-based CFG, desugaring, safety checks + Verifier
  -> SSA IR (internal/ir)             # Braun SSA + block arguments, Opt passes + Verifier
  -> Codegen (internal/codegen/x86_64)# MachIR, SysV AMD64 ABI, SSA Linear Scan, Windmill copies, encoder
  -> Assembler (internal/asm)         # Pure Go x86-64 assembler (AT&T + Intel syntax) for `import asm`
  -> ELF64 & Linker (internal/obj/elf64, internal/linker) # Pure Go ELF64 .o writer & static linker
  -> Driver & CLI (internal/driver, main.go, cli.go)
```

- `std/*.tmznr` is embedded into the compiler binary via `go:embed` (`std/std.go`).
- **Lossless frontend invariant**: Reconstructing source text from lexer tokens or CST leaves must match the original input byte-for-byte, even on syntax errors.
- **IR verification invariant**: Always keep `mir.Verify` and `ir.Verify` green after every lowering or optimization pass.
- **Build modes**: `debug` (unoptimized + safety traps), `release-safe` (optimized + safety traps), `release-fast` (optimized, traps omitted).

## Coding, Testing & Hygiene Rules

- **Linter strictness**: `.golangci.yml` uses `default: all`. Do **not** disable linters or add `//nolint` suppressions without explicit user approval.
- **Error handling**: Never swallow errors with `_ = ...`. Return wrapped errors (`fmt.Errorf("...: %w", err)`) or handle them explicitly.
- **Benchmarks**: Use Go 1.24+ `for b.Loop()` (never legacy `b.N` loops), call `b.ReportAllocs()`, and set `b.SetBytes(...)` where measuring input throughput. Keep setup outside the timed loop.
- **E2E tests**: Samples under `e2e/**/*.tmznr` declare expectations via `// Output:`, `// CompileError:`, or `// Trap:` comment blocks and are verified across build modes by `e2e_test.go`.
- **GitHub Actions**: Never reference mutable action tags; always run `pinact run -u` to pin full commit SHAs.
- **Secret & Key Hygiene (Zero-Secret-Exposure)**: Never read, print, or inspect private signing keys or passphrases directly (for example, **never** run `op read`, `op item get`, `op document get`, or read `*.key` files). All key initialization, signing, and rotation operations must go exclusively through `scripts/key-ops.sh` (which enforces `op run` secret masking, human approval, and `/dev/shm` RAM-only cleanup). See `docs/KEY_MANAGEMENT.md`.
- **Repository hygiene**: Never commit local scratch/task files (e.g., `TASKS.md`), compiled binaries, profiles, or secrets. Keep external Go dependencies at zero.
