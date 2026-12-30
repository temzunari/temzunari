# Temzunari v3 言語仕様書 — Part 4: Pure Temzunari N-1 ブートストラップ昇格プロトコル

## 1. セルフホスト系譜と信頼アンカーの不変条件

Temzunari は C / C++ / Rust / Go / LLVM 等の外部コンパイラを一切介さない **100% Pure Temzunari セルフホスト系譜** を維持します：

1. **暗号学的に固定された Stage0 シード (`bootstrap.lock`)**:
   - `bootstrap.lock` は直近の N-1 公式 Immutable Release（`BOOTSTRAP_VERSION`, `BOOTSTRAP_TAG`, `BOOTSTRAP_ARCHIVE_SHA256`, `BOOTSTRAP_BIN_SHA256`）を固定します。
   - `scripts/fetch-bootstrap.sh --require-minisign` はキャッシュ有無に関わらず毎回以下を検証します：
     1. アーカイブの SHA-256 と `BOOTSTRAP_ARCHIVE_SHA256` / `SHA256SUMS` の完全一致；
     2. `keys/minisign/keyring.json` に対するオフライン Minisign (`-H`) 署名検証、および鍵失効（`status != "revoked"` / `compromise_cutoff_tag`）・SemVer 2.0.0 タグ有効区間（`valid_from_tag <= BOOTSTRAP_TAG < successor.valid_from_tag`）の強制；
     3. クリーン展開後の `bin/temzunari` バイナリ SHA-256 と `BOOTSTRAP_BIN_SHA256` の一致。
2. **3-Stage Bit-for-Bit 不動点**:
   - `Stage 0` (`bootstrap.lock`) が現ソースをビルド $\to$ `Stage 1`。
   - `Stage 1` が現ソースをビルド $\to$ `Stage 2`。
   - `Stage 2` が現ソースをビルド $\to$ `Stage 3`。
   - 全ツールチェインバイナリ（`temzunari`, `temzunari-lsp`, `temzunari-verify`）で $\text{sha256}(\text{Stage 2}) = \text{sha256}(\text{Stage 3})$ を強制し、さらに独立 VM 間の摂動環境下でも `SHA256SUMS` がビット完全一致することを SLSA Build Level 2 証明の発行条件とします。

---

## 2. 2段階機能昇格プロトコル（`Stage N` $\to$ `Stage N+1`）

`Stage 1` では `packages/*` と `std/*` が **N-1 Stage0 コンパイラ** でコンパイルされるため、新構文・新属性・新 Builtin・新 `std` API の導入は以下の 2 段階サイクルで運用し、暫定ワークアラウンドの恒久堆積を防ぎます：

1. **Stage N（リリース `vX.Y.0`：機能実装・実証・シード昇格）**:
   - `packages/*` 内では現行 `bootstrap.lock`（`vX.(Y-1).Z`）が受理する言語機能のみを用いて、新言語機能・型規則・Builtin を実装する。
   - 新しくビルドされた `Stage 2/3` コンパイラがコンパイルする `e2e/**` および単体テストで新機能を徹底検証する。
   - SLSA Build Level 2 + オフライン Minisign 署名付き **Immutable Release `vX.Y.0`** を発行し、`promote-bootstrap.sh vX.Y.0` で `bootstrap.lock` を `vX.Y.0` に昇格させる。
2. **Stage N+1（昇格直後のクリーンアップ / リリース `vX.Y.1` または `vX.(Y+1).0`）**:
   - `bootstrap.lock` の Stage0 自体が `vX.Y.0` となるため、`packages/*` および `std/*` の内部実装で新機能を直接採用する。
   - Stage N で用いた互換ブリッジ（`@bootstrap_bridge`）を即座に全撤去し、アドホックな旧互換コードがゼロの状態で `./scripts/bootstrap.sh --from-lock` と `./target/temzunari-verify` を通過させる。

---

## 3. ブリッジ期限の機械強制 (`@bootstrap_bridge`) と Stage0 互換ゲート

### 3.1 第一級 `@bootstrap_bridge(remove_after: "vX.Y.Z")` 属性

移行期間中に一時的な互換アダプタを `packages/*` や `std/*` に置く場合は、宣言に以下の属性を付与します：

```tmznr
@bootstrap_bridge(remove_after: "v2.6.0")
package function legacy_adapter(...) { ... }
```

- **コンパイラ本体による期限切れ拒否 (`E0345`)**:
  - `tmz_front` がラベル付き属性引数 `remove_after: "vX.Y.Z"` を AST として保持し、`tmz_sema` が SemVer 2.0.0 形式検証および `tmz_core.buildinfo.VERSION` との順序比較を行います。
  - `VERSION > remove_after` となった瞬間に **`E0345: expired bootstrap bridge`** でコンパイル失敗するため、撤去忘れのブリッジを抱えたまま次バージョンをビルド・出荷することは原理的に不可能です。
- **`tmz_verify` による `bootstrap.lock` 連動検査**:
  - `tmz_verify` は `buildinfo.VERSION` に加え `bootstrap.lock` の `BOOTSTRAP_TAG` とも照合し、`BOOTSTRAP_TAG >= remove_after`（すなわちシード昇格完了済み）になった時点で残存ブリッジを即 FAIL させます。

### 3.2 Stage0 互換性高速検証ゲート (`tmz_verify`)

開発中に誤って未昇格の新構文や新関数を `packages/*` 内に書いてしまったミスを数秒で検知するため、`tmz_verify` は `bootstrap.lock` の Stage0 バイナリを用いて全ワークスペース `packages/*` のクリーンビルド可能性を毎回自動検証します。

---

## 4. 一次情報参照

- Ken Thompson, *"Reflections on Trusting Trust"*, Communications of the ACM Vol. 27, No. 8, pp. 761–763, Aug 1984 (DOI: `10.1145/358198.358210`).
- David A. Wheeler, *"Fully Countering Trusting Trust through Diverse Double-Compiling (DDC)"*, PhD Dissertation, George Mason University, 2009.
- SLSA Specification v1.0, *Build Provenance & Isolated Ephemeral Environments*, https://slsa.dev/spec/v1.0/requirements
