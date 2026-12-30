# Temzunari v3 言語仕様書 — Part 1: 型システム・双方向型付け・Coherence・可視性規則

## 1. 型体系（Type Universe）

すべての式および宣言は、型環境 $\Gamma$ のもとで整形式の型 $\tau$ を持ちます：

| 分類 | 構文 | 内部表現と不変条件 |
|---|---|---|
| 単位型・底型 | `Void`, `Never` | `Void`: 0 バイト単位値 `()`；`Never`: 値を持たない発散型（すべての型 $\tau$ に対し $\text{Never} <: \tau$） |
| 真偽値型 | `Bool` | 1 バイト、ビットパターンは `{0x00, 0x01}` のみ |
| 符号付き整数 | `Int8`, `Int16`, `Int32`, `Int64`, `ISize` | 2 の補数表現；`ISize` はターゲットポインタ幅（`x86_64` で 64-bit、`wasm32` で 32-bit） |
| 符号なし整数 | `UInt8` (`Byte`), `UInt16`, `UInt32`, `UInt64`, `USize` | `Byte` は `UInt8` の同一型エイリアス |
| IEEE-754 浮動小数 | `Float32`, `Float64` | Binary32 / Binary64 |
| SIMD ベクタ | `Vec4I32`, `Vec2F64` | 16B アライン固定長ベクタ |
| 単一要素ポインタ | `*T`, `*const T` | 非 null・アライン保証付きの単一要素参照ポインタ（v3 レイアウトで `Option<*T>` は null ニッチ最適化対象） |
| マルチポインタ | `[*]T`, `[*]const T` | 長さ情報を持たない連続領域生ポインタ（デリファレンス・添字・スライス化・加減算は `unsafe` 必須） |
| スライス | `[]T`, `[]const T` | 2 ワード fat pointer `{ ptr: [*]T, len: USize }`；`s[i]` と `s[lo:hi]` は常に境界検査付き |
| 固定長配列 | `[N]T` | インライン連続 `N` 要素（`const N: USize`）、値セマンティクス |
| タプル | `(T1, T2, ...)` | 匿名直積型 |
| 公称型 | `struct`, `enum`, `distinct` | 公称（Nominal）型；`type Port UInt16;` (`distinct`) は基底型 `UInt16` と暗黙互換性を持たない |
| 関数・クロージャ | `function[C](A1, ...): R` | キャプチャ集合 $C = \emptyset$ の純関数は単一コードポインタ、クロージャは `{ fn_ptr, env_ptr }` |
| トレイトオブジェクト | `*dyn Trait^{C}`, `*const dyn Trait^{C}` | 2 ワード fat pointer `{ data_ptr, vtable_ptr }`（`vtable_ptr` は必ず `PT_GNU_RELRO` 読み取り専用領域内） |

---

## 2. 部分型・変性・代入可能性（$\Gamma \vdash \tau_{\text{src}} <: \tau_{\text{dst}}$）

Temzunari は暗黙の数値型変換（`Int32` $\to$ `Int64` や `USize` $\to$ `UInt64` 等）を一切許可しません。部分型関係 $\tau_{\text{src}} <: \tau_{\text{dst}}$ は以下の帰納規則に限り成立します：

1. **反射律**: 同一型（透明な型エイリアス展開後；`distinct` 型は除く）について $\tau <: \tau$。
2. **底型昇格**: 任意の型 $\tau$ について $\text{Never} <: \tau$。
3. **最外層の読み取り専用昇格（1 段のみ共変、内側の要素型は不変）**:
   - $\Gamma \vdash C_1 <: C_2$ のとき、`*T^{C_1} <: *const T^{C_2}$、`[*]T^{C_1} <: [*]const T^{C_2}$、`[]T^{C_1} <: []const T^{C_2}$。
   - **重要（不変性）**: 可変間接参照の内側 `T` は不変（invariant）であり、`*mut *mut U` から `*mut *const U` への暗黙変換は不健全なエイリアス書き換えを防ぐため禁止します。
4. **トレイトオブジェクト昇格**: `Trait` が Object-Safe かつ `T: Trait` かつ $\Gamma \vdash C_1 <: C_2$ のとき、`*T^{C_1} <: *dyn Trait^{C_2}`（および `*dyn Sub^{C_1} <: *dyn Super^{C_2}`、可変性整合必須）。
5. **ジェネリック公称型の不変性**: `Struct<T>`, `Enum<T>`, `[N]T` の型引数 `T` は不変（ただし System Capless の Box キャプチャ集合については Part 2 の共変規則に従う）。

---

## 3. 双方向型付け規則（v2.4 型検査欠落の完全解消）

型検査は **型合成（Synthesis）** $\Gamma \vdash e \Rightarrow \tau$ と **型検査（Checking）** $\Gamma \vdash e \Leftarrow \tau_{\text{exp}}$ の相互再帰で定義され、以下の **包摂規則（Subsumption）** で接続されます：

$$\frac{\Gamma \vdash e \Rightarrow \tau_{\text{got}} \qquad \Gamma \vdash \tau_{\text{got}} <: \tau_{\text{exp}}}{\Gamma \vdash e \Leftarrow \tau_{\text{exp}}} \quad (\text{T-Sub})$$

> **絶対不変条件**: `expected_ty` を推論ヒントとして子式に渡しただけで型検査完了とみなしてはなりません。すべての検査位置で必ず `(T-Sub)` による $\tau_{\text{got}} <: \tau_{\text{exp}}$ を検証し、不一致時は `E0308` を報告します。

### 3.1 定数・変数宣言（トップレベルおよびローカル共通）

- **型注釈付き束縛 (`const x: T = e;` / `var x: T = e;`)**:
  $$\frac{\Gamma \vdash T\ \text{wf} \qquad \Gamma \vdash e \Leftarrow T}{\Gamma \vdash (\texttt{const/var } x : T = e) \dashv \Gamma, x : T}$$
  *(v2.4 で `const x: Int32 = "hello";` が素通りしていた欠落を閉鎖。)*
- **未初期化変数 (`var x: T;`)**:
  `T` が非 null ポインタ `*U`・`*dyn Trait`・`@must_destroy` 線形リソースを含まない場合にのみ許可され（違反は `E0316`）、かつ CFG 定値初期化解析により全読み取り経路で事前代入済みであることが証明されなければなりません（`E0317`）。

### 3.2 代入文・複合代入文

- **単純代入 (`lhs = rhs;`)**:
  $$\frac{\Gamma \vdash lhs \Rightarrow_{\text{lvalue}}^{\text{mut}} \tau_L \qquad \tau_L\ \text{は }\texttt{@must\_destroy}\text{ でない} \qquad \Gamma \vdash rhs \Leftarrow \tau_L}{\Gamma \vdash (lhs = rhs\texttt{;})\ \text{ok}}$$
  *(v2.4 で `_ = vty;` により右辺の型を捨てていた欠陥を閉鎖。また未消費の線形変数の上書き消滅を `E0350` で禁止。)*
- **複合代入 (`lhs op= rhs;`, `lhs++`, `lhs--`)**:
  - `+=`, `-=`, `*=`, `/=`, `%=`: $\tau_L$ は数値型（または `unsafe` 内の `[*]T` に対する `+=`/`-=`）かつ $\Gamma \vdash rhs \Leftarrow \tau_L$。
  - `&=`, `|=`, `^=`: $\tau_L$ は整数型または `Bool` かつ $\Gamma \vdash rhs \Leftarrow \tau_L$。
  - `<<=`, `>>=`: $\tau_L$ は整数型かつ $\Gamma \vdash rhs \Rightarrow \tau_R$ が整数型。
  - `lhs++`, `lhs--`: $\tau_L$ は整数型。

### 3.3 全呼び出し・コンストラクタ形態での統一引数検査

以下の **全 7 形態** すべてにおいて、引数個数・引数ラベル・`where` トレイト境界・各引数の双方向検査 $\Gamma \vdash a_i \Leftarrow P_i[\overline{\tau}/\overline{\alpha}]$ を漏れなく適用します：
1. 自由関数呼び出し `f(l1: a1, ...)`
2. 固有メソッド・トレイトメソッド呼び出し `recv.m(...)`（自動参照取得 `T` $\to$ `*T` は `recv` が可変 lvalue のときのみ許可；`const` 変数や `*const T` に対する `self: *Self` 呼び出しは `E0311`）
3. ジェネリック型パラメータ境界呼び出し `x.bound_method(...)`
4. `*dyn Trait` 動的ディスパッチ呼び出し
5. 関数ポインタ・クロージャ間接呼び出し `fn_val(...)`
6. 構造体リテラル `S { f1: e1, ... }`（全フィールド網羅・重複禁止・フィールド可視性検査・型検査）
7. Enum バリアント生成 `E.Variant(l1: e1, ...)`

### 3.4 制御フロー・未使用戻り値検査

- `if (c)`、`for (; c; )`、パターンガード `if g`、`&&` / `||` / `!` はすべて $\Gamma \vdash c \Leftarrow \text{Bool}$ を必須とします。
- `switch` 文および `switch` 式は Maranget 行列アルゴリズムによる網羅性検査（`E0326`）と到達不能 arm 警告（`W0301`）を強制します。
- 戻り値型が `Void` / `Never` 以外の式文 `e;` は、呼び出し先に `@can_ignore_use` が無い限りエラー（`E0340`、明示的な `_ = e;` が必須）とし、さらに戻り値が `@must_destroy` の場合は `_ = e;` すら禁止します（`E0351`）。

---

## 4. Trait Coherence・Orphan Rule・Object Safety

1. **重複実装の禁止 (`E0501`)**: 可視な依存グラフ内で、型引数置換により単一化し得る 2 つの `implement Trait<...> for Type` は共存できません。
2. **パッケージ単位 Orphan Rule (`E0502`)**: パッケージ $P_{\text{cur}}$ 内の `implement<P1..Pm> Trait<T1..Tn> for T0` は、以下のいずれかを満たす場合のみ合法です（Rust RFC 2451 順序付き未被覆型規則）：
   - `Trait` が $P_{\text{cur}}$ 内で定義されている、**または**
   - 型列 $(T_0, T_1, \dots, T_n)$ の中に $P_{\text{cur}}$ で定義された公称型 `LocalType` が位置 $k$ に存在し、それより前の位置 $i < k$ に裸の型パラメータ $P_j$ が現れないこと。
3. **Object Safety (`*dyn Trait`, `E0343`)**: `Self: Sized` を要求せず、全対象メソッドが `*Self` または `*const Self` レシーバを持ち、メソッド固有の型パラメータやレシーバ以外の `Self` 参照を持たず、関連型がすべて具体化されているトレイトのみ `*dyn Trait` 化できます。

---

## 5. 3層可視性規則（`private` / `package` / `public`）

すべてのトップレベル宣言・構造体フィールド・`import` は 3 段階の可視性を持ちます（省略時の既定値は `private`、ただし `enum` バリアントと `trait` メンバは親の可視性を継承）：

| 修飾子 | アクセス許可範囲 |
|---|---|
| *(省略 / private)* | 宣言が存在する **同一 `.tmznr` モジュールファイル内のみ** |
| `package` | **同一 `temzunari.toml` パッケージ内の全モジュール**（外部パッケージからは不可） |
| `public` | 当該パッケージに依存する任意のパッケージ・モジュール |

**全解決箇所での統一強制 (`E0330` / `E0331`)**:
①値・関数参照、②型注釈・`implement` 内の型パス参照、③構造体フィールドの読取・書込・パターン分解・リテラル構築、④メソッド呼び出し、⑤選択的 `import m.{item};` および `public import` 再エクスポート（`private`/`package` 要素の `public import` 漏洩は `E0331`）の全 5 箇所で一貫して検査します。

---

## 6. 一次情報参照

- Jana Dunfield, Neel Krishnaswami, *"Bidirectional Typing"*, ACM Computing Surveys Vol. 54, Issue 5, Article 98, 2021 (DOI: `10.1145/3450952`).
- Luc Maranget, *"Warnings for Pattern Matching"*, Journal of Functional Programming Vol. 17, Issue 3, 2007 (DOI: `10.1017/S0956796807006223`).
- Niko Matsakis, *Rust RFC 2451: Re-Rebalancing Coherence*, https://rust-lang.github.io/rfcs/2451-re-rebalancing-coherence.html
