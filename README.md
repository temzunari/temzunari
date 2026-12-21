# Temzunari

Pronunciation: /te.mɯ.zɯ.na.ɾi/

A toy programming language and self-contained native compiler written in Pure Go (targeting statically linked, no-libc Linux x86-64 executables).

## Quickstart

Tool versions (`go`, `golangci-lint`, `pinact`) are declared in [`mise.toml`](./mise.toml).

```bash
# Build the compiler
go build ./...

# Compile and run an example (Linux x86-64)
go run . compile e2e/hello/hello.tmznr -o /tmp/hello
/tmp/hello

# Inspect intermediate representations or assembly
go run . compile e2e/hello/hello.tmznr --emit=mir
go run . compile e2e/hello/hello.tmznr --emit=ir
go run . compile e2e/hello/hello.tmznr --emit=asm

# Run tests and benchmarks
go test -race ./...
go test -run=^$ -bench=. -benchmem ./...
```

## Documentation & Security

- [Self-Hosting Roadmap](./docs/ROADMAP.md) — Release Train (`v0.1.0` -> `v1.0.0`) and Go/No-Go gates
- [Release Runbook](./docs/RELEASE.md) — Reproducible builds, SLSA Build provenance, and Immutable Releases
- [Key Management & Rotation](./docs/KEY_MANAGEMENT.md) — Minisign keyring, rotation/revocation, and zero-exposure 1Password CLI signing
- [Artifact Verification Guide](./VERIFY.md) & [Security Policy](./SECURITY.md)

## Development & Contributions

This project is developed solely by `drumato` as a personal hobby project. **External contributions (issues, pull requests, and patches) are not accepted.** See [CONTRIBUTING.md](./CONTRIBUTING.md) for details.

AI coding agents are used as needed in the development of this project.

## Disclaimer

This repository and the Temzunari project as a whole are a personal hobby and toy project. It is **not intended for production or commercial use**, and makes no guarantees regarding quality, correctness, behavior, stability, security, or ongoing maintenance.

All code, documentation, and related materials in this project are provided **"as is," without warranty of any kind, express or implied**, including but not limited to the warranties of merchantability, fitness for a particular purpose, and non-infringement.

**Use at your own risk.** In no event shall the author or copyright holders be liable for any claim, damages, losses, or other liability arising from, out of, or in connection with this project or its use.

## License

This project is licensed under the [MIT License](./LICENSE).
