# Temzunari v3 言語仕様書 — Part 0: 設計概要・コンパイル単位・字句文法

## 1. 設計原則と実行モデル

Temzunari は、**外部ツールチェイン依存ゼロ・100% Pure Temzunari による完全セルフホスト**のコンパイラ・アセンブラ・リンカ・LSP を備えた静的型付けシステムプログラミング言語であり、libc 非依存の Linux `x86-64` Static-PIE ELF64（および Phase 4 以降の `wasm32-freestanding`）を直接生成します。

Temzunari v3 仕様は以下の 5 つの基本不変条件を定めます：

1. **Lossless（完全可逆）フロントエンド不変条件**:
   すべての UTF-8 入力バイト列は空白・改行・コメント（Trivia）を保持したトークン列および具象構文木（CST）へ変換され、構文エラーを含む場合でも葉トークンの連結結果が元入力とバイト単位で完全一致します（$\text{reconstruct}(\text{parse}(S)) \equiv S$）。
2. **ガベージコレクション無しでの健全なメモリ・リソース安全性**:
   - スタック参照やスコープ束縛ケイパビリティの寿命は、モジュラー型システム版 **System Capless**（一級キャプチャ型 $T^{\wedge C}$ と Reach Capability $r^*$）で静的に追跡します。
   - ロックガード・ファイル記述子・スレッド/子プロセスハンドル等の解放必須資源は **`@must_destroy` 線形リソース型** で全経路1回消費を強制します。
   - 生アドレス鍛造・未境界マルチポインタ操作・MMIO・FFI/ASM は明示的な **`unsafe { ... }`** および **`unsafe function`** 境界に厳格隔離します。
3. **明示的制御フローと明示的アロケーション**:
   暗黙のヒープ確保・暗黙デストラクタ・例外機構・暗黙の数値拡大変換/縮小変換は一切存在しません。失敗し得る処理は `Result<T, E>` / `Option<T>` と `?` 演算子で明示伝播します。
4. **ビット単位で決定論的な再現ビルド**:
   同一のソースツリー・`temzunari.lock`・コンパイルオプションからは、ビルドディレクトリ階層（`--remap-path-prefix` 使用時）・並列スレッド数（`--jobs`）・ロケール・時刻に依らずビット単位で同一の ELF64 バイナリが生成され、3-stage セルフホスト不動点（$\text{sha256}(\text{stage2}) = \text{sha256}(\text{stage3})$）を維持します。
5. **安全モードにおける未定義動作（Silent UB）ゼロ**:
   `debug` および `release-safe` モードでは、整数演算オーバーフロー・ゼロ除算・不正シフト幅・配列/スライスの境界外アクセスは決定論的に診断コード（`R0001`〜`R0006`）を `stderr` へ出力した上で即座にトラップ（`SIGILL`）します。

---

## 2. コンパイル単位：ワークスペース・パッケージ・モジュール

- **文字エンコーディング**: ソースファイル（`.tmznr`）は UTF-8 バイト列とします。先頭の UTF-8 BOM は字句エラー（`E0001`）として拒否します。診断メッセージの表示列幅は Unicode UAX #29 書記素クラスタに基づき、LSP 座標は UTF-8 バイトオフセットと UTF-16 コード単位を双方向変換します。
- **モジュール (`Module`)**: 1 つの `.tmznr` ファイルが 1 モジュールを定義し、`src/` 相対パスが論理モジュールパスに対応します（例：`src/foo/bar.tmznr` $\mapsto$ `<pkg>.foo.bar`、`src/lib.tmznr` または `src/main.tmznr` がパッケージルート）。
- **パッケージ (`Package`)**: `[package]` セクションを持つ `temzunari.toml` を含むディレクトリ単位です。依存解決・`package` 可視性・インクリメンタル `.a` / `.tmzmeta` ビルド・Orphan Rule の境界となります。
- **ワークスペース (`Workspace`)**: ルート `temzunari.toml` の `[workspace] members = [...]` で束ねられた複数パッケージ群です。
- **Prelude**: 各モジュールはプリミティブ型および `std.core`, `std.option.Option`, `std.result.Result`, `std.iter`, `std.range` の基本型・トレイトを暗黙スコープに持ちます。

---

## 3. 字句文法 (EBNF)

### 3.1 Trivia（空白・改行・コメント）

Trivia は CST 上に保持され、フォーマッタ・ドキュメント生成（`///` 外部 doc、`//!` モジュール doc）・Lossless 再構成に利用されます。

```ebnf
Trivia          ::= Whitespace | Newline | LineComment | BlockComment | Shebang ;
Whitespace      ::= ( ' ' | '\t' | '\r' )+ ;
Newline         ::= '\n' ;
Shebang         ::= '#!' [^\n]* ;                     (* バイトオフセット 0 のみ有効 *)
LineComment     ::= '//' [^\n]* ;
BlockComment    ::= '/*' ( [^*] | '*' [^/] | BlockComment )* '*/' ;  (* ネスト対応 *)
```

閉じられていない `BlockComment` は字句エラー（`E0002`）となります。

### 3.2 予約語と識別子

Temzunari v3 は以下の **33 個の予約語** を定めます（通常の変数名・型名として使用不可）：

```text
as          break       case        const       continue    default
defer       dyn         else        enum        errdefer    extern
false       for         function    if          implement   import
in          macro       package     public      quote       return
static      struct      switch      trait       true        type
unsafe      var         where
```

> **N-1 ブートストラップ移行注記**: `unsafe` は v3 字句・構文（`Phase 1 / T09` & `Phase 2 / T14`）で予約語となるため、`packages/` および `std/` 内で識別子として `unsafe` を使用してはなりません。

**文脈キーワード（Contextual Keywords）** — 通常は `Ident` として字句解析され、特定の構文位置でのみキーワードとして解釈されます：
- `asm`: `import asm "<path.s>" as <alias> { ... }`
- `from`: `import asm` 内の外部シンボル名指定
- `let`: `if (let Pat = expr)` / `while (let Pat = expr)` のパターン束縛
- `is`: パターン判定式 `expr is Pat [if guard]`
- `binds`: 衛生マクロ束縛宣言 `macro m(...) $body binds ($x) { ... }`
- `cap`: キャプチャ集合 `^{cap, ...}` 内の普遍ルートケイパビリティ名

```ebnf
Ident           ::= IdentStart IdentContinue* ;
IdentStart      ::= 'A'..'Z' | 'a'..'z' | '_' ;
IdentContinue   ::= IdentStart | '0'..'9' ;
MacroVar        ::= '$' Ident ;
```

単一のアンダースコア `_` はワイルドカード破棄パターンまたはラベル省略引数マーカーであり、スコープに識別子を束縛しません。

### 3.3 リテラル

```ebnf
IntLit          ::= ( DecDigits | '0x' HexDigits | '0o' OctDigits | '0b' BinDigits ) IntSuffix? ;
DecDigits       ::= DecDigit ( '_' | DecDigit )* ;
HexDigits       ::= HexDigit ( '_' | HexDigit )* ;
OctDigits       ::= OctDigit ( '_' | OctDigit )* ;
BinDigits       ::= BinDigit ( '_' | BinDigit )* ;
IntSuffix       ::= 'i8' | 'i16' | 'i32' | 'i64' | 'isize'
                  | 'u8' | 'u16' | 'u32' | 'u64' | 'usize' ;

FloatLit        ::= DecDigits '.' DecDigits ( ('e' | 'E') ('+' | '-')? DecDigits )? FloatSuffix?
                  | DecDigits ('e' | 'E') ('+' | '-')? DecDigits FloatSuffix?
                  | DecDigits FloatSuffix ;
FloatSuffix     ::= 'f32' | 'f64' ;

ByteLit         ::= "'" ( ByteChar | EscapeSeq ) "'" ;
StringLit       ::= '"' ( StringChar | EscapeSeq )* '"' ;
MultiStringLit  ::= '"""' '\n'? MultiStringBody '"""' ;
RawStringLit    ::= 'r' '#'* '"' RawBody '"' '#'* ;
BoolLit         ::= 'true' | 'false' ;

EscapeSeq       ::= '\\' ( 'n' | 'r' | 't' | '\\' | '"' | "'" | '0'
                         | 'x' HexDigit HexDigit
                         | 'u{' HexDigit{1,6} '}' ) ;
```

- **サフィックス無し整数リテラル**: 期待型が無い場合は `Int32` を合成し、期待整数型 $\tau \in \{\text{Int8}..\text{USize}\}$ がある場合は数学的値が $[\min(\tau), \max(\tau)]$ に収まることを双方向検査します（範囲外は `E0201`）。
- **サフィックス無し浮動小数リテラル**: 既定で `Float64` を合成し、期待型に応じて `Float32` / `Float64` として検査されます。
- **文字列リテラル**: `.rodata` 上の静的ストレージを持ち、型は `[]const Byte` です。
- **バイトリテラル**: 型は `Byte`（`UInt8` の完全エイリアス）です。

### 3.4 演算子・区切り記号・属性 (`@...`)

- **算術演算（`debug`/`release-safe` ではオーバーフロー・0除算検査付き）**: `+`, `-`, `*`, `/`, `%`, 単項 `-`
- **ビット・シフト演算**: `&`, `|`, `^`, `~`, `<<`, `>>`
- **比較演算（非結合、`Bool` を返す）**: `==`, `!=`, `<`, `<=`, `>`, `>=`
- **短絡論理演算（`Bool` のみ）**: `&&`, `||`, 単項 `!`
- **代入文（式ではなく文）**: `=`, `+=`, `-=`, `*=`, `/=`, `%=`, `&=`, `|=`, `^=`, `<<=`, `>>=`, 後置 `++`, `--`
- **参照・スライス・エラー伝播**: `&expr`（アドレス取得）、`expr.*`（後置デリファレンス）、`a[i]`、`a[lo:hi]`、`expr?`、`expr as Type`
- **キャプチャ集合注釈**: `Type^{c1, c2, r*}`
- **外部属性**:
  ```ebnf
  Attribute       ::= '@' Ident ( '(' AttrArgList? ')' )? ;
  AttrArgList     ::= AttrArg ( ',' AttrArg )* ','? ;
  AttrArg         ::= ( Ident ':' )? Expr ;
  ```
  未実装の内部属性（`@!name`）や効果を持たない空スタブ属性の先行受理は一切禁止します（`E0101` / `E0341`）。受理されるすべての属性は、テストで検証可能な意味論・レイアウト・診断・コード生成上の効果を持たなければなりません。

---

## 4. 一次情報参照

- Unicode Consortium, *Unicode Standard Annex #29: Unicode Text Segmentation*, Revision 45 (Unicode 16.0), https://www.unicode.org/reports/tr29/
- Aleksey Kladov, *Rowan Red-Green Lossless Syntax Trees*, rust-analyzer Architecture Guide, https://rust-analyzer.github.io/
