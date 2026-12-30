# Temzunari

Pronunciation: /te.mɯ.zɯ.na.ɾi/

A personal hobby programming language and **100% self-hosted**, zero-dependency native compiler & LSP written in pure Temzunari (targeting statically linked, no-libc Linux x86-64 Static-PIE executables with Full RELRO, NX, Intel CET, Stack Clash probing, Stack Protector canaries, DWARF 5, `.eh_frame`, and Linux `.sframe` V3).

## Quickstart

```bash
# Fetch the pinned stage0 seed (bootstrap.lock), run a 3-stage fixed-point bootstrap
# (sha256(stage2) == sha256(stage3)), and install into target/{temzunari,temzunari-lsp,temzunari-verify}
./scripts/bootstrap.sh

# Compile and run an example (Linux x86-64, zero libc / zero external linker)
./target/temzunari compile e2e/hello/hello.tmznr -o /tmp/hello
/tmp/hello

# Inspect intermediate representations or assembly
./target/temzunari compile e2e/hello/hello.tmznr --emit=mir
./target/temzunari compile e2e/hello/hello.tmznr --emit=ir
./target/temzunari compile e2e/hello/hello.tmznr --emit=asm

# Run the full Pure-Temzunari verification suite (AST guardrails, 14 packages, E2E x 3 modes, ELF64/DWARF5/SFrameV3/CET/RELRO gates, examples/tmz-kvs, fuzz)
./target/temzunari-verify --prebuilt-bin ./target/temzunari --prebuilt-lsp ./target/temzunari-lsp

# Run examples/tmz-kvs tests & benchmarks
./target/temzunari test examples/tmz-kvs --mode=release-safe
./target/temzunari bench examples/tmz-kvs
```

## Documentation & Security

- [Language Specification (EN / JA)](./docs/spec/README.md) — Normative bilingual specification covering lexical/EBNF grammar, type & capability system, MIR/ABI/ELF64, core semantics & runtime traps, and diagnostics
- [Artifact Verification Guide](./VERIFY.md) — SLSA Build provenance, offline Minisign signatures, stage0 bootstrap verification, and reproducible builds
- [Security Policy](./SECURITY.md) — Supply-chain trust model, active signing key, and vulnerability reporting

## Development & Contributions

This project is developed solely by `drumato` as a personal hobby project. **External contributions (issues, pull requests, and patches) are not accepted.** See [CONTRIBUTING.md](./CONTRIBUTING.md) for details.

AI coding agents are used as needed in the development of this project.

## Disclaimer

This repository and the Temzunari project as a whole are a personal hobby and toy project. It is **not intended for production or commercial use**, and makes no guarantees regarding quality, correctness, behavior, stability, security, or ongoing maintenance.

All code, documentation, and related materials in this project are provided **"as is," without warranty of any kind, express or implied**, including but not limited to the warranties of merchantability, fitness for a particular purpose, and non-infringement.

**Use at your own risk.** In no event shall the author or copyright holders be liable for any claim, damages, losses, or other liability arising from, out of, or in connection with this project or its use.

## License

This project is licensed under the [MIT License](./LICENSE).
