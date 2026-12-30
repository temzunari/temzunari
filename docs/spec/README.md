# Temzunari v3 Language Specification / Temzunari v3 言語仕様書 📚

Temzunari v3 の形式言語仕様・型システム・メモリ安全性境界・N-1 セルフホスト昇格プロトコルの正典（Single Source of Truth）です。日本語版と英語版を 1 対 1 で整備しています。

| Part | 日本語版 (Japanese) | English Edition | 主な内容 / Topics |
|---|---|---|---|
| **Part 0** | [ja/00_overview_and_lexical.md](file:///home/drumato/temzunari/temzunari/docs/spec/ja/00_overview_and_lexical.md) | [00_overview_and_lexical.md](file:///home/drumato/temzunari/temzunari/docs/spec/00_overview_and_lexical.md) | 設計原則・ワークスペース/パッケージ/モジュール単位・UTF-8/Lossless CST 不変条件・字句文法 (EBNF) |
| **Part 1** | [ja/01_types_and_declarations.md](file:///home/drumato/temzunari/temzunari/docs/spec/ja/01_types_and_declarations.md) | [01_types_and_declarations.md](file:///home/drumato/temzunari/temzunari/docs/spec/01_types_and_declarations.md) | 型体系・部分型/変性・全式/全文の双方向型付け規則・Trait Coherence / Orphan Rule・3層可視性 (`private`/`package`/`public`) |
| **Part 2** | [ja/02_system_capless.md](file:///home/drumato/temzunari/temzunari/docs/spec/ja/02_system_capless.md) | [02_system_capless.md](file:///home/drumato/temzunari/temzunari/docs/spec/02_system_capless.md) | OOPSLA 2025 *System Capless / System Reacap* に基づく一級キャプチャ型 $T^{\wedge C}$・Reach Capability $r^*$・サブキャプチャ束・スコープ脱出検査 (`E0325`) |
| **Part 3** | [ja/03_linear_resources_and_unsafe.md](file:///home/drumato/temzunari/temzunari/docs/spec/ja/03_linear_resources_and_unsafe.md) | [03_linear_resources_and_unsafe.md](file:///home/drumato/temzunari/temzunari/docs/spec/03_linear_resources_and_unsafe.md) | `@must_destroy` 線形リソース型の Typestate 全経路1回消費規則・`defer` 統合・明示的 `unsafe` 境界 (`E0360`) |
| **Part 4** | [ja/04_bootstrap_promotion_protocol.md](file:///home/drumato/temzunari/temzunari/docs/spec/ja/04_bootstrap_promotion_protocol.md) | [04_bootstrap_promotion_protocol.md](file:///home/drumato/temzunari/temzunari/docs/spec/04_bootstrap_promotion_protocol.md) | 100% Pure Temzunari N-1 2段階ブートストラップ昇格プロトコル・`@bootstrap_bridge(remove_after: ...)` 期限強制 (`E0345`)・Stage0 互換ゲート |
