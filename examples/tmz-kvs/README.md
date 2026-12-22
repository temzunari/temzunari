# `tmz-kvs` — Pure Temzunari Multi-Package Durable KVS

`tmz-kvs` is a multi-package `[workspace]` durable key-value store written exclusively in Temzunari, demonstrating WAL persistence, concurrent RESP2 + HTTP/1.1 serving, and multi-threaded load testing.

## Workspace Layout

- `packages/storage` (`lib`): Binary WAL framing with CRC32 + trailer integrity (`std.encoding`, `std.bits`, `std.hash`), crash-recovery tail truncation (`std.fs` `open_append` / `sync_all` / `set_len`), atomic WAL compaction (`temp + fsync + rename`), TTL-aware `MemStore`, and thread-safe `RwLock` `Engine`.
- `packages/proto` (`lib`): Zero-copy RESP2 and HTTP/1.1 streaming parsers using System Capless capture tracking (`^{buf}`), `io.Writer` encoders, SHA-256 ETag generation, `std.json` structured payloads, and single-port protocol auto-detection.
- `packages/server` (`bin`, `tmz-kvs-server`): TOML config loader (`std.toml`) + CLI overrides (`std.cli`, `std.start`), lock-free atomic metrics (`std.atomic`), dual-protocol dispatcher with per-request `ArenaAllocator`, bounded `Channel<UInt32>` multi-threaded worker pool (`std.thread`, `std.sync`), socket timeouts (`std.net`), and graceful shutdown (`POST /admin/shutdown`).
- `packages/bench-cli` (`bin`, `tmz-kvs-bench`): Multi-threaded TCP Keep-Alive load generator (p50/p95/p99 latency + req/s + JSON output) and cross-protocol integration verifier (`--mode verify`).

## Quick Commands

```bash
# Typecheck all 4 workspace packages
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
