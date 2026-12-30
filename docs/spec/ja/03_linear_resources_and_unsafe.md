# Temzunari v3 言語仕様書 — Part 3: 線形リソース (`@must_destroy`) と `unsafe` 境界

## 1. 線形リソース型 (`@must_destroy`)

ロックガード（`MutexGuard`, `RwLockReadGuard`, `RwLockWriteGuard`）・ファイル記述子・子プロセス（`process.Child`）・スレッドハンドル（`JoinHandle`）などの非メモリ資源は、解放漏れや二重解放・解放後使用をコンパイル時に完全防止する必要があります。隠れた暗黙 `Drop` 呼び出し（`fsync`/`close` 失敗を握り潰し制御フローを不透明にする）に頼らず、Temzunari v3 は Austral の線形ケイパビリティ設計に基づく **`@must_destroy` 線形リソース型** を導入します。

### 1.1 宣言と構造的伝播（Structural Infection）

```tmznr
@must_destroy
public type MutexGuard<T> struct {
    lock: *Mutex<T>^{cap}
}
```

1. **対象宣言**: `struct`、`enum`、`distinct` 型宣言に付与できます。ジェネリック型パラメータ `T` は既定で非線形（Unrestricted）であり、誤ってジェネリックコレクション内で線形資源が複製・暗黙破棄されることを防ぎます。
2. **構造的伝播規則 (`E0349`)**: `@must_destroy` なフィールドまたはバリアントペイロードを 1 つでも含む複合型はそれ自身も線形であり、公称型（`struct`/`enum`/`distinct`）の場合は宣言側にも明示的に `@must_destroy` を付与しなければなりません。
3. **System Capless との相乗保護**: `MutexGuard<T>^{m}` は System Capless により `m` を借用し（ガードから得た `*T^{guard}` は `guard` より長生きできない = **Use-After-Unlock 防止**）、かつ `@must_destroy` によりスコープ終了までに必ず `guard.unlock()` される（**Unlock 忘れ死鎖防止**）ことを同時に保証します！

### 1.2 Typestate による全 CFG 経路 1 回消費規則

線形型の各束縛 $x$ に対し、Typestate 検査器は全 CFG 地点で状態 $\sigma(x) \in \{\text{Uninit}, \text{Live}, \text{Consumed}\}$ を追跡します：

1. **複製・二重消費の禁止 (`E0350`)**: `Live` 状態の $x$ を値渡し（ムーブ）すると $\sigma(x) : \text{Live} \to \text{Consumed}$ に遷移し、以降の読み取り・再ムーブは `E0350` エラーとなります。`Live` 中の借用 `&x`（`*const R^{x}` / `*R^{x}`）は可能ですが、消費時点で生存中の借用が残っていてはなりません。
2. **暗黙破棄および `_ = x;` 捨ての禁止 (`E0351`)**:
   - $\sigma(x) = \text{Live}$ のままブロック末尾・`return`・`?` 早期リターン・`break`・`continue` に到達することは `E0351` エラーとなります。
   - ワイルドカード破棄 `_ = expr;` や `case _:` による線形値の無視も `E0351` で禁止します。
3. **分岐合流の一致 (`E0352`)**: `if`/`else` や `switch` の合流点では、発散（`Never`）しない全分岐で $\sigma(x)$ が一致（すべて `Live` またはすべて `Consumed`）していなければなりません。
4. **ループ不変条件 (`E0353`)**: ループ外で宣言された線形変数をループ内で消費する場合、バックエッジおよびループ脱出前に新鮮な `Live` 値で再初期化されていなければなりません。
5. **`defer` / `errdefer` との第一級統合**:
   - `const guard = mtx.lock(); defer guard.unlock();` と宣言すると、`guard` は全スコープ脱出経路（通常終了および `?` 早期リターン）で予約消費済みと記録され、ブロック本体では安全に借用利用でき、本体内での誤った手動二重 `guard.unlock()` は `E0350` で弾かれます。
   - `errdefer tx.rollback();` はエラー帰還経路（`?` / `.Err(...)`）の消費義務のみを満たし、正常経路での明示的 `tx.commit()` を引き続き強制します！
6. **定義モジュール内での特権分解**:
   `@must_destroy` 構造体のフィールド分解（`const MutexGuard { lock } = self;`）は全フィールドが可視なモジュール内（`unlock` / `close` / `join` 等の消費メソッド内）でのみ許可されます。

---

## 2. 明示的 `unsafe` 境界

安全な Temzunari コードはメモリ安全性・型安全性・データ競合フリー（`Send`/`Sync`）・線形リソース保全を静的に保証します。静的型システム外のプログラマ不変条件に依存する特権操作は、明示的な `unsafe` 境界内に隔離します。

### 2.1 構文と最小監査範囲原則

```tmznr
// 1. unsafe ブロック（安全関数内で局所的に不変条件を引き受ける）
unsafe {
    // SAFETY: カーネルがマップ済みのページ境界 MMIO レジスタアドレスである。
    const status = builtin.volatile_load<UInt32>(ptr: reg_ptr);
}

// 2. unsafe 関数宣言（呼び出し側へ事前条件の証明義務を要求する）
public unsafe function slice_from_parts<T>(ptr: [*]T, count: USize): []T {
    unsafe {
        // SAFETY: 呼び出し側が [ptr, ptr + count) の妥当性と初期化を保証する。
        return builtin.slice_from_raw<T>(ptr: builtin.ptr_to_addr<T>(ptr: ptr), len: count);
    }
}
```

Rust RFC 2585（`unsafe_op_in_unsafe_fn`）と同様、`unsafe function` の関数本体全体が暗黙に `unsafe` ブロックになることはなく、関数内部でも実際に危険な操作を行う最小範囲だけを `unsafe { ... }` で囲みます。

### 2.2 `unsafe { ... }` を必須とする全 5 種操作カタログ (`E0360`)

以下の操作を `unsafe { ... }` 外で行うと `E0360` コンパイルエラーとなります：

1. **生アドレスからのポインタ/スライス鍛造・ビット再解釈 Builtin**:
   - `builtin.ptr_from_addr<T>(addr: USize): [*]T`（引数型 `USize` 厳密検査）
   - `builtin.slice_from_raw<T>(ptr: USize, len: USize): []T`（`(USize, USize)` 厳密検査）
   - `builtin.multi_from_single<T>(ptr: *T): [*]T`（可変性を厳密保持：`*const T` からは `[*]const T` のみ生成可能とし、`const` 剥がしを禁止）
   - `builtin.bit_cast<Dst, Src>(val: Src): Dst`（コンパイル時に `size_of<Dst>() == size_of<Src>()` を強制、`E0361`）
2. **マルチポインタ (`[*]T` / `[*]const T`) のデリファレンス・添字・スライス化・ポインタ算術**:
   - `mp[i]`, `mp[lo:hi]`, `mp + n`, `mp - n`, `mp1 - mp2`（境界長を持たないため）。
   - ※ 単一要素の非 null `*T` / `*const T` のデリファレンス `p.*` および境界検査付きスライス `s[i]` は System Capless のもとで **100% 安全コード** として利用できます。
3. **Volatile / MMIO アクセス**:
   - `builtin.volatile_load<T>(ptr)` / `builtin.volatile_store<T>(ptr, val)`。
4. **外部関数・アセンブリ・可変グローバルアクセス**:
   - `unsafe function`、`extern "C" function`、`import asm` 宣言アイテムの呼び出し・参照。
   - 非アトミックなトップレベル可変 `var` グローバルへの直接読み書き。
   - `implement unsafe Send for T` / `implement unsafe Sync for T` の手動実装。
5. **内部可変性セル (`UnsafeCell<T>`) からの生ポインタ参照化**:
   - `UnsafeCell<T>.get()` が返すポインタのデリファレンスおよび `*T` / `*const T` への変換。

### 2.3 `// SAFETY:` コメント規約

`std/` および `packages/` 内のすべての `unsafe { ... }` ブロックには不変条件の根拠を示す `// SAFETY:` コメントを必須とし、すべての `public unsafe function` の `///` ドキュメントには呼び出し側の責務を記す `# Safety` 節を必須とします（Phase 7 / T40 `temzunari lint` で機械強制）。

---

## 3. 一次情報参照

- Fernando Borretti, *"Austral Language Specification: Linear Types and Capability-Based Security"*, https://austral-lang.org/spec/spec.html
- Ralf Jung et al., *"RustBelt: Securing the Foundations of the Rust Programming Language"*, PACMPL Vol. 2 (POPL), Article 66, 2018 (DOI: `10.1145/3158154`).
- Rust RFC 2585, *`unsafe` blocks in `unsafe fn` (`unsafe_op_in_unsafe_fn`)*, https://rust-lang.github.io/rfcs/2585-unsafe-block-in-unsafe-fn.html
