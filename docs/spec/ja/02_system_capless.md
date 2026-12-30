# Temzunari v3 言語仕様書 — Part 2: System Capless キャプチャ追跡型システム

## 1. 背景と v2.4 MIR 脱出解析からの進化

Temzunari v2.4（`packages/tmz_middle/src/mir_escape.tmznr`）では、スタック参照の脱出検査（`E0325`）をモノモーフィゼーション後の MIR に対するフロー非依存の関数間データフロー解析として実装していました。しかし MIR 後段解析だけでは以下の 3 つの本質的課題が残ります：

1. **間接呼び出し・動的ディスパッチの健全性**: 関数ポインタ `function(A): R` や `*dyn Trait` 経由の呼び出しではコンパイル時に呼び出し先本体が不明なため、キャプチャ境界を **静的な型シグネチャの一部** として表現する必要があります。
2. **ジェネリックデータ構造（"What's in the Box" 問題）**: `Vec<*Int32>` や `Option<[]const Byte>` のようなジェネリックコンテナ内部に格納されたポインタがどのスコープを捕捉しているかを、煩雑な存在量化構文なしで追跡する仕組みが必要です。
3. **パッケージ分割・インクリメンタルビルド（`Phase 2 / T12` & `Phase 7 / T38`）**: `.tmzmeta` シグネチャ境界だけで呼び出し側をモジュラーに型検査できる必要があります。

Temzunari v3 は、$\text{CC}_{<:\square}$（Boruch-Gruszecki et al., ACM TOPLAS 2023）を発展させた OOPSLA 2025 の **System Capless** および表面言語計算 **System Reacap**（Xu, Bračevac, Pham, Odersky, PACMPL 2025）を、GC 無しのシステムポインタ・スライス・クロージャ・線形ガード向けに導入します。

---

## 2. キャプチャ型の構文とケイパビリティ要素

すべての型式は後置キャプチャ集合注釈 $C$ を持つことができます：

```ebnf
CapturingType   ::= BaseType ( '^' '{' CapElemList? '}' )? ;
CapElemList     ::= CapElem ( ',' CapElem )* ;
CapElem         ::= 'cap'                       (* 普遍ルートケイパビリティ *)
                  | Ident                       (* 変数・引数・リージョンケイパビリティ x *)
                  | Ident '*' ;                 (* Reach Capability x* : x の Box 内部要素の捕捉集合 *)
```

### 2.1 各ケイパビリティ要素の意味

- **純粋値 / 空キャプチャ集合（$T^{\wedge \emptyset}$、値型では単に `T`）**: いかなるスタックフレームやスコープ限定資源も捕捉しておらず、関数からの返却・グローバル格納・別スレッドへの移動が自在に行えます。
- **項ケイパビリティ `x`**: スコープ内の束縛または引数 `x` のストレージ（または `x` が保持するケイパビリティ）への参照を表します（例：ローカル変数 `v` に対し `&v` は `*T^{v}`、固定長配列 `arr[0:4]` は `[]T^{arr}`）。
- **普遍ルートケイパビリティ `cap`**: ケイパビリティ束の最大元（$\forall C.\ C <: \{\texttt{cap}\}$）です。関数引数の無注釈ポインタ/スライス `p: *const T` は呼び出しフレーム内でのみ有効なパラメータ束縛ケイパビリティ（呼び出し終了後に外部や戻り値へ脱出不可）として振る舞います。
- **Reach Capability `x*`（到達ケイパビリティ）**: ジェネリック型引数（Box）の内部に隠蔽された存在量化キャプチャ集合を指し示す軽量 witness です。
  - 例：`v: *const Vec<*const Node^{cap}>` に対し、`v` 自身の参照寿命は `{v}` ですが、`v.get(index: 0)` で取り出した要素ポインタの捕捉集合は **`{v*}`（`v` の中身が捕捉している対象）** となります。これにより「コンテナ自身の借用寿命」と「コンテナ内部要素の寿命」を混同せず厳密に分離できます！

### 2.2 表面構文のエルゴノミクス既定規則

1. **純粋値型（数値・`Bool`・ポインタ/スライス/クロージャ/`dyn` を含まない POD 構造体/Enum）**: 常に空集合 $\emptyset$。
2. **戻り値型**: 関数から引数 `p`（または `self`）由来の参照を返す場合は `: *const U^{p}`（`: *const U^{self}`）のように捕捉元を型シグネチャへ明示します。無注釈（`^{}`）の参照戻り値は静的 `.rodata` または呼び出しより長命なアロケータ領域のみを指すことを保証します。
3. **クロージャ**: `function[a, &b](x: Int32): Int32 { ... }` は `function[{a, b}](Int32): Int32` 型を持ちます。高階関数側で `cb: function[{cap}](Int32): Int32` と受ければスコープ内キャプチャを許容し、`thread.spawn` のように `cb: function[{}](Int32): Int32` を要求すればスタック参照の別スレッド流出を静的に遮断します。

---

## 3. サブキャプチャ束規則と Box / Unbox

### 3.1 サブキャプチャ判断（$\Gamma \vdash C_1 <: C_2$）

$$\frac{C_1 \subseteq C_2}{\Gamma \vdash C_1 <: C_2} \ (\text{SC-Sub}) \qquad \frac{}{\Gamma \vdash C <: \{\texttt{cap}\}} \ (\text{SC-Top})$$

$$\frac{(x : T^{\wedge C}) \in \Gamma}{\Gamma \vdash \{x\} <: C} \ (\text{SC-Var}) \qquad \frac{\forall c \in C_1.\ \Gamma \vdash \{c\} <: C_2}{\Gamma \vdash C_1 <: C_2} \ (\text{SC-Set})$$

$$\frac{(x : F\langle \dots, U^{\wedge C_{\text{inner}}}, \dots \rangle^{\wedge D}) \in \Gamma}{\Gamma \vdash \{x^*\} <: C_{\text{inner}}} \ (\text{SC-Reach})$$

### 3.2 キャプチャ付き部分型とポインタ経由書き込み

$$\frac{\Gamma \vdash S <: T \qquad \Gamma \vdash C_1 <: C_2}{\Gamma \vdash S^{\wedge C_1} <: T^{\wedge C_2}} \ (\text{T-Cap})$$

- **ポインタ経由の格納検査 (`*dst = val;`)**:
  `dst : *mut (U^{C_dst})^{D}` へ `val : U^{C_val}` を書き込むには $\Gamma \vdash C_{\text{val}} <: C_{\text{dst}}$ が必須です。したがってローカル変数 `&local_x`（`*Int32^{local_x}`）を外側の出力ポインタ引数 `out: *mut (*const Int32^{})` やグローバル変数へ書き込もうとすると `{local_x}` $\not<:$ $\emptyset$ により `E0325` で即座に拒否されます。

---

## 4. レキシカルスコープ回避条件（Avoidance）と脱出拒否 (`E0325`)

ローカル変数 `x` を束縛するブロック `{ var x = ...; e }` や関数本体を抜ける際、結果型 $\tau$ に現れるすべてのケイパビリティは `{x}` を含まない外側環境 $\Gamma_{\text{outer}}$ のケイパビリティへ `(SC-Var)` / `(SC-Reach)` で健全に昇格可能（Avoidable）でなければなりません（戻り値やグローバル境界では `cap` への逃げ切りは不可）。

スタック上のローカル変数 `x` は外側のいかなる変数にも上位束縛されない新鮮なルートケイパビリティを持つため：
1. `&x`、`x[0:k]`、`Some(&x)`、または `&x` を捕捉したクロージャをスコープ外へ返すことは常に `E0325` となります。
2. `thread.scope(function[s](scope: *Scope^{s}) { ... })` では、`scope` がリージョン `s` に束縛されるため、`s` 終了前に全スレッドの join が保証される範囲で外側ローカル変数の共有参照を安全に子スレッドへ渡せます。

---

## 5. MIR 検証器との多層防御

Phase 2（`T14`）以降、System Capless 型検査器がフロントエンドでのモジュラーな一次検査を担い、`mir_verify` 内の脱出検査はマクロ展開や MIR ロワーリングが不正なスタックポインタを合成していないことを検証するバックエンド健全性オラクルとして機能します。

---

## 6. 一次情報参照

- Yichen Xu, Oliver Bračevac, Cao Nguyen Pham, Martin Odersky, *"What's in the Box: Ergonomic and Expressive Capture Tracking over Generic Data Structures"*, PACMPL Vol. 9, Issue OOPSLA2, Article 334, Oct 2025 (arXiv: `2507.07648` / `2509.07609`).
- Aleksander Boruch-Gruszecki, Martin Odersky, Edward Lee, Ondřej Lhoták, Jonathan Immanuel Brachthäuser, *"Capturing Types"*, ACM TOPLAS Vol. 45, Issue 4, Article 21, Oct 2023 (DOI: `10.1145/3618003`).
