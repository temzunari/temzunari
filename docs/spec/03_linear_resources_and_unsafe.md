# Temzunari v3 Language Specification — Part 3: Linear Resources (`@must_destroy`) & `unsafe` Boundary

## 1. Linear Resource Types (`@must_destroy`)

Systems programming requires deterministic release of non-memory capabilities: mutex/rwlock guards (`MutexGuard`, `RwLockReadGuard`, `RwLockWriteGuard`), OS file descriptors, child process handles (`process.Child`), thread `JoinHandle`s, and transaction handles. Rather than implicit hidden C++/Rust `Drop` glue (which obscures control flow and fallible cleanup errors like `fsync`/`close` `EIO`), Temzunari v3 enforces **true linear types** via `@must_destroy`, modeled on Austral's linear capability system.

### 1.1 Declaration & Structural Infection Rule

```tmznr
@must_destroy
public type MutexGuard<T> struct {
    lock: *Mutex<T>^{cap}
}
```

1. **Applicable Targets**: `@must_destroy` may be placed on `struct`, `enum`, and `distinct` type declarations, and as a trait bound (`T: Linear` vs default `T: Unrestricted`; generic parameters default to unrestricted Copy/Drop-safe values unless widened, preventing accidental duplication or discard inside generic containers).
2. **Structural Infection (`E0349`)**: Any `struct`, `enum`, tuple, or fixed array containing a `@must_destroy` field or variant payload **is itself linear**; nominal `struct`/`enum`/`distinct` wrappers containing a linear field must explicitly carry `@must_destroy` so linearity is visible at every module boundary.
3. **Combined with System Capless**: A `@must_destroy` guard such as `MutexGuard<T>^{m}` both borrows `m` via System Capless (`*T^{guard}` cannot outlive `guard`) **and** must be explicitly unlocked before scope exit (`guard.unlock()`), statically preventing both Use-After-Unlock and Forgotten-Unlock deadlocks!

### 1.2 Typestate Linear Consumption Rules

For every binding $x$ whose type is linear, the Typestate checker tracks state $\sigma(x) \in \{\text{Uninit}, \text{Live}, \text{Consumed}\}$ at every CFG program point:

1. **No Implicit Duplication (`E0350`)**: Reading or passing a `Live` linear binding $x$ **by value** transitions $\sigma(x) : \text{Live} \to \text{Consumed}$. Subsequent reads or moves of $x$ fail with `E0350: use of already-consumed linear resource`. Borrowing `&x` (`*const R^{x}` or `*R^{x}`) is permitted while $\sigma(x) = \text{Live}$ and no reference to $x$ may remain live at the point $x$ is consumed.
2. **No Implicit Drop or Wildcard Discard (`E0351`)**:
   - Exiting a lexical scope (block end, `return`, `?` early return, `break`, `continue`) while $\sigma(x) = \text{Live}$ is a compile error (`E0351: linear resource must be explicitly consumed before scope exit`).
   - Explicit discard `_ = expr;` or wildcard pattern `case _:` on a linear value is forbidden (`E0351`).
3. **Branch Equivalence (`E0352`)**: At every CFG join point (`if`/`else`, `switch` arms), all incoming non-diverging edges must agree on $\sigma(x)$ (`Live` on all arms, or `Consumed` on all arms).
4. **Loop Invariant (`E0353`)**: A linear binding declared **outside** a loop cannot be consumed inside the loop body unless reassigned to a fresh `Live` value before every back-edge and loop exit.
5. **First-Class `defer` / `errdefer` Integration**:
   - Registering `defer guard.unlock();` immediately after acquiring `const guard = mtx.lock();` marks `guard` as **scheduled-consumed on all scope exits** (`normal` + `?` early returns), allowing `guard` to be borrowed (`guard.get()`) throughout the block while prohibiting manual double-consumption (`guard.unlock()` inside the body when already deferred is `E0350`).
   - Registering `errdefer res.abort();` accounts for consumption along `?` / `.Err(...)` return paths, requiring explicit consumption (`res.commit()`) only along the non-error path!
6. **Privileged Destruction Inside Defining Module**:
   A `@must_destroy` nominal type `R` can only be destructured into its constituent fields (`const R { field } = r;`) inside modules where all fields of `R` are visible (typically the defining module's `unlock` / `close` / `join` / `wait` consuming method taking `self: Self` by value).

---

## 2. Explicit `unsafe` Boundary

Safe Temzunari guarantees memory safety, type safety, data-race freedom (`Send`/`Sync`), and linear resource integrity. Operations whose safety depends on programmer-verified invariants outside the static type system require an explicit `unsafe` context.

### 2.1 Syntax

```tmznr
// 1. Unsafe lexical block (discharges unsafe obligations inside safe functions)
unsafe {
    // SAFETY: `addr` points to a valid page-aligned MMIO register mapped by the kernel.
    const v = builtin.volatile_load<UInt32>(ptr: raw_reg);
}

// 2. Unsafe function / method declaration (forwards proof obligation to callers)
public unsafe function from_raw_parts<T>(ptr: [*]T, count: USize): []T {
    return builtin.slice_from_raw<T>(ptr: builtin.ptr_to_addr<T>(ptr: ptr), len: count);
}
```

Note: Inside an `unsafe function`, the function body is **not** implicitly an unrestricted `unsafe` block (following Rust RFC 2585 `unsafe_op_in_unsafe_fn`): the implementation must still wrap the specific unsafe operations in minimal `unsafe { ... }` blocks so audit surfaces stay pinpoint-small!

### 2.2 Complete Catalog of Operations Requiring `unsafe` (`E0360`)

Calling or executing any of the following outside an `unsafe { ... }` block is rejected with `E0360`:

1. **Raw Pointer / Slice Forging & Transmutation Builtins**:
   - `builtin.ptr_from_addr<T>(addr: USize): [*]T` (strictly requires `addr: USize`, 1 type arg)
   - `builtin.slice_from_raw<T>(ptr: USize, len: USize): []T` (strictly requires `(USize, USize)`, 1 type arg)
   - `builtin.multi_from_single<T>(ptr: *T): [*]T` (preserves element type `T` and mutability: passing `*const T` yields `[*]const T`, never mutable `[*]T`!)
   - `builtin.bit_cast<Dst, Src>(val: Src): Dst` (additionally checks `size_of<Dst>() == size_of<Src>()` at compile time, `E0361`)
   -*(Note: `builtin.ptr_to_addr<T>(ptr)` converting a valid pointer to its `USize` integer address does NOT violate memory safety by itself and remains safe, though System Capless taint continues across integer casts if later passed to `ptr_from_addr`.)*
2. **Raw Multi-Pointer (`[*]T` / `[*]const T`) Dereference, Indexing, Slicing & Offset Arithmetic**:
   - `mp[i]`, `mp[lo:hi]`, `mp + offset`, `mp - offset`, `mp1 - mp2` (because `[*]T` carries no static or runtime bounds length).
   - *(Single-element non-null `*T` / `*const T` dereference `p.*` and checked slice indexing `s[i]` are **100% safe** because `*T` cannot be null/uninitialized in safe code and cannot escape its System Capless scope!)*
3. **Volatile / MMIO Accesses**:
   - `builtin.volatile_load<T>(ptr)` and `builtin.volatile_store<T>(ptr, val)` (require valid aligned `*const T` / `*T`).
4. **Foreign Code, Inline/External Assembly & Mutable Globals**:
   - Calling any `unsafe function`, `extern "C" function`, or `import asm` function/variable.
   - Reading or writing a non-`const` module-level `var` global (unless `@thread_local` accessed purely within a single thread without escaping alias, or accessed via safe `Atomic*` / `Mutex` / `RwLock` types).
   - `implement unsafe Send for T` / `implement unsafe Sync for T` manual marker overrides.
5. **Interior Mutability Dereference (`UnsafeCell<T>`)**:
   - Calling `UnsafeCell<T>.get()` returns raw `[*]T` (or requires `unsafe` to form `*T` / `*const T`), ensuring alias exclusivity or atomic synchronization is audited at the `Mutex`/`RwLock`/`Atomic` boundary.

### 2.3 Mandatory `// SAFETY:` Audit Invariant

Every `unsafe { ... }` block in `std/` and `packages/` must be immediately preceded by (or begin with) a `// SAFETY:` comment explaining why the target invariants hold, and every `public unsafe function` doc comment must include a `# Safety` section documenting caller obligations (mechanically enforced by `temzunari lint` in Phase 7 / T40).

---

## 3. Primary References

- Fernando Borretti, *"Austral Language Specification: Linear Types and Capability-Based Security"*, https://austral-lang.org/spec/spec.html
- Ralf Jung et al., *"RustBelt: Securing the Foundations of the Rust Programming Language"*, PACMPL Vol. 2 (POPL), Article 66, 2018 (DOI: `10.1145/3158154`).
- Rust RFC 2585, *`unsafe` blocks in `unsafe fn` (`unsafe_op_in_unsafe_fn`)*, https://rust-lang.github.io/rfcs/2585-unsafe-block-in-unsafe-fn.html
