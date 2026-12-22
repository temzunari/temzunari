# `tmz-kvs` — Pure Temzunari Multi-Crate Durable KVS (Phase 2 Production Demo)

`tmz-kvs` is a ~5,000 LOC, zero-Go, multi-crate `[workspace]` application written exclusively in Temzunari to stress-test the language, standard library, and toolchain on a non-compiler production workload (Phase 2 / Gate 2).

## Workspace Layout

- `crates/storage` (`lib`): Binary WAL framing with CRC32 + trailer integrity (`std.encoding`, `std.bits`, `std.hash`), crash-recovery tail truncation (`std.fs` `open_append` / `sync_all` / `set_len`), atomic WAL compaction (`temp + fsync + rename`), TTL-aware `MemStore`, and thread-safe `RwLock` `Engine`.
- `crates/proto` (`lib`): Zero-copy RESP2 and HTTP/1.1 streaming parsers using System Capless capture tracking (`^{buf}`), Writergate `io.Writer` encoders, SHA-256 ETag generation, `std.json` structured payloads, and single-port protocol auto-detection.
- `crates/server` (`bin`, `tmz-kvs-server`): TOML config loader (`std.toml`) + CLI overrides (`std.cli`, `std.start`), lock-free atomic metrics (`std.atomic`), dual-protocol dispatcher with per-request `ArenaAllocator`, bounded `Channel<UInt32>` multi-threaded worker pool (`std.thread`, `std.sync`), socket timeouts (`std.net`), and graceful shutdown (`POST /admin/shutdown`).
- `crates/bench-cli` (`bin`, `tmz-kvs-bench`): Multi-threaded TCP Keep-Alive load generator (p50/p95/p99 latency + req/s + JSON output) and cross-protocol integration verifier (`--mode verify`).

## Quick Commands

```bash
# Typecheck all 4 workspace crates
temzunari check examples/tmz-kvs

# Build server & bench binaries in release-safe mode
temzunari build examples/tmz-kvs --mode=release-safe

# Run all @test suites across all 3 build modes (with DebugAllocator 0-leak check)
temzunari test examples/tmz-kvs --mode=debug
temzunari test examples/tmz-kvs --mode=release-safe
temzunari test examples/tmz-kvs --mode=release-fast

# Run micro-benchmarks and coverage-guided fuzzers
temzunari bench examples/tmz-kvs --iters=50000
temzunari fuzz examples/tmz-kvs --iters=1000 --seed=42

# Start server & run verification + load test
./examples/tmz-kvs/target/tmz-kvs-server --config examples/tmz-kvs/config/tmz-kvs.toml
./examples/tmz-kvs/target/tmz-kvs-bench --mode verify
./examples/tmz-kvs/target/tmz-kvs-bench --protocol resp --threads 4 --requests 20000
./examples/tmz-kvs/target/tmz-kvs-bench --protocol http --threads 4 --requests 20000
```
