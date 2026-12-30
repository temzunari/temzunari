# Temzunari v3 Language Specification — Part 1: Type System, Bidirectional Typing, Coherence & Visibility

## 1. Type Universe

Every runtime and compile-time expression is assigned a well-formed type $\tau$ under environment $\Gamma$:

| Category | Syntax | Representation & Invariants |
|---|---|---|
| Unit & Bottom | `Void`, `Never` | `Void`: 0-byte unit value `()`; `Never`: uninhabited diverging type ($\forall \tau.\ \text{Never} <: \tau$) |
| Boolean | `Bool` | 1 byte; bit patterns strictly `{0x00, 0x01}` |
| Signed Integers | `Int8`, `Int16`, `Int32`, `Int64`, `ISize` | Two's complement; `ISize` matches target pointer width (64-bit on `x86_64`, 32-bit on `wasm32`) |
| Unsigned Integers | `UInt8` (`Byte`), `UInt16`, `UInt32`, `UInt64`, `USize` | Modular binary representation; `Byte` is an exact alias for `UInt8` |
| IEEE-754 Floats | `Float32`, `Float64` | Binary32 and Binary64 |
| SIMD Vectors | `Vec4I32`, `Vec2F64` (and generic `@simd` lanes in Phase 4) | 16-byte aligned fixed vector registers |
| Single Pointer | `*T`, `*const T` | Non-null, properly aligned pointer to a single initialized `T` (`Option<*T>` uses null-pointer niche optimization in v3 layout) |
| Multi-Pointer | `[*]T`, `[*]const T` | Raw contiguous pointer supporting pointer arithmetic and unchecked indexing (`unsafe` to dereference/index/slice) |
| Slice | `[]T`, `[]const T` | 2-word fat pointer `{ ptr: [*]T, len: USize }`; bounds-checked on `s[i]` and `s[lo:hi]` |
| Fixed Array | `[N]T` | In-place contiguous `N` elements (`const N: USize`); value semantics |
| Tuple | `(T1, T2, ...)` | Anonymous product type |
| Nominal Types | `struct`, `enum`, `distinct` | Nominally typed; `type Port UInt16;` (`distinct`) is NOT implicitly assignable to/from `UInt16` |
| Function / Closure | `function[C](A1, ...): R` | Thin code pointer when capture set $C = \emptyset$ and pure fn; fat `{ fn_ptr, env_ptr }` with capture set $C$ for closures |
| Trait Object | `*dyn Trait^{C}`, `*const dyn Trait^{C}` | 2-word fat pointer `{ data_ptr, vtable_ptr }` (`vtable_ptr` guaranteed inside `PT_GNU_RELRO`) |

---

## 2. Subtyping, Variance & Assignability ($\Gamma \vdash \tau_{\text{src}} <: \tau_{\text{dst}}$)

Temzunari forbids implicit numeric conversions (`Int32` $\not<:$ `Int64`, `USize` $\not<:$ `UInt64`). Subtyping holds **only** under the following inductive rules:

1. **Reflexivity & Type Aliases**: $\tau <: \tau$ (after expanding transparent type aliases, NOT `distinct` types).
2. **Bottom Promotion**: $\text{Never} <: \tau$ for every type $\tau$.
3. **Top-Level Read-Only Coercion**:
   - `*T^{C_1} <: *const T^{C_2}$ iff $\Gamma \vdash C_1 <: C_2$ (**`T` itself is invariant**: `*mut *mut U` $\not<:$ `*const *const U` unless explicitly re-borrowed, and `*mut *mut U` $\not<:$ `*mut *const U`).
   - `[*]T^{C_1} <: [*]const T^{C_2}$ iff $\Gamma \vdash C_1 <: C_2$.
   - `[]T^{C_1} <: []const T^{C_2}$ iff $\Gamma \vdash C_1 <: C_2$.
4. **Trait Upcasting**: `*dyn SubTrait^{C_1} <: *dyn SuperTrait^{C_2}` (and `*T^{C_1} <: *dyn Trait^{C_2}` where `T: Trait` and `Trait` is object-safe) iff $\Gamma \vdash C_1 <: C_2$ and mutability matches (`mut` $\to$ `mut`/`const`, `const` $\to$ `const`).
5. **Nominal Invariance**: Generic type parameters of `Struct<T>`, `Enum<T>`, and `[N]T` are **invariant** in `T`, except for capture annotations covariant via System Capless box rules (Part 2).

---

## 3. Bidirectional Typing Rules (Closing All v2.4 Typecheck Gaps)

Typechecking uses two mutually recursive judgments:
- **Synthesis** $\Gamma \vdash e \Rightarrow \tau$: infer the principal type $\tau$ of $e$.
- **Checking** $\Gamma \vdash e \Leftarrow \tau_{\text{exp}}$: verify $e$ against known expected type $\tau_{\text{exp}}$.

The **Subsumption Rule** bridges synthesis into checking:
$$\frac{\Gamma \vdash e \Rightarrow \tau_{\text{got}} \qquad \Gamma \vdash \tau_{\text{got}} <: \tau_{\text{exp}}}{\Gamma \vdash e \Leftarrow \tau_{\text{exp}}} \quad (\text{T-Sub})$$

> **Critical Invariant**: Passing `expected_ty` as an inference hint is **never** a substitute for `(T-Sub)`. Every checking judgment **must** verify $\tau_{\text{got}} <: \tau_{\text{exp}}$ and emit `E0308` on mismatch.

### 3.1 Variable, Constant & Static Bindings

- **Annotated Binding (`const x: T = e;` / `var x: T = e;` at local or module scope)**:
  $$\frac{\Gamma \vdash T\ \text{wf} \qquad \Gamma \vdash e \Leftarrow T}{\Gamma \vdash (\texttt{const/var } x : T = e) \dashv \Gamma, x : T}$$
  *(Closes the v2.4 bug where `const x: Int32 = "hello";` skipped `e <= T`.)*
- **Uninitialized Variable (`var x: T;`)**:
  Permitted only when `T` does not contain non-null pointers `*U`, references, `*dyn Trait`, or `@must_destroy` linear resources (`E0316`), and definite-initialization dataflow proves `x` is assigned on all paths before any read (`E0317`).

### 3.2 Assignment & Compound Assignment Statements

- **Simple Assignment (`lhs = rhs;`)**:
  $$\frac{\Gamma \vdash lhs \Rightarrow_{\text{lvalue}}^{\text{mut}} \tau_L \qquad \tau_L\ \text{is not }\texttt{@must\_destroy} \qquad \Gamma \vdash rhs \Leftarrow \tau_L}{\Gamma \vdash (lhs = rhs\texttt{;})\ \text{ok}}$$
  *(Closes the v2.4 `_ = vty;` bug where `x = "hello";` discarded the RHS type.)* Overwriting a live `@must_destroy` variable without first consuming its old value is rejected (`E0350`).
- **Compound Assignment (`lhs op= rhs;`)**:
  - Arithmetic (`+=`, `-=`, `*=`, `/=`, `%=`): $\tau_L$ must be a numeric primitive (or pointer `[*]T` with `USize`/`ISize` RHS inside `unsafe` for `+=`/`-=`), and $\Gamma \vdash rhs \Leftarrow \tau_L$.
  - Bitwise (`&=`, `|=`, `^=`): $\tau_L$ must be an integer or `Bool` (`&=`/`|=`/`^=`), and $\Gamma \vdash rhs \Leftarrow \tau_L$.
  - Shift (`<<=`, `>>=`): $\tau_L$ must be an integer type and $\Gamma \vdash rhs \Rightarrow \tau_R$ where $\tau_R$ is an integer type.
  - Increment / Decrement (`lhs++`, `lhs--`): $\tau_L$ must be an integer type.

### 3.3 Uniform Call & Construction Checking

Every call form and aggregate constructor **must** validate argument count, parameter labels, generic bounds (`where` clauses), and per-argument checking $\Gamma \vdash a_i \Leftarrow P_i[\overline{\tau}/\overline{\alpha}]$:
1. Free function calls `f(l1: a1, ...)`
2. Inherent & trait method calls `recv.m(l1: a1, ...)` (auto-referencing `T` $\to$ `*T` / `*const T` checks mutability of `recv` lvalue: calling `self: *Self` on a `const` binding or `*const T` is `E0311`)
3. Generic type-parameter bound calls `x.trait_method(...)`
4. Dynamic dispatch `*dyn Trait` calls `d.method(...)`
5. Function pointer & closure indirect calls `fn_val(a1, ...)`
6. Struct literal initialization `S { f1: e1, ... }` (all fields present, no duplicates, field visibility satisfied, $\Gamma \vdash e_i \Leftarrow \tau_{f_i}$)
7. Enum variant construction `E.Variant(l1: e1, ...)`

### 3.4 Control-Flow & Unused Result Rules

- **Conditions**: `if (c)`, `for (; c; )`, pattern guards `if g`, and logical operators `&&` / `||` / `!` strictly require $\Gamma \vdash c \Leftarrow \text{Bool}$.
- **Branch Join (`if` expression & `switch` expression)**: All non-diverging arms must check against expected type $\tau_{\text{exp}}$ or unify to a common supertype $\tau$; `switch` patterns must be exhaustive under Maranget's matrix algorithm (`E0326`), with unreachable arms flagged (`W0301`).
- **Non-Void Call Expression Statement (`e;`)**: If $\Gamma \vdash e \Rightarrow \tau$ with $\tau \notin \{\text{Void}, \text{Never}\}$ and the callee does not carry `@can_ignore_use`, omitting explicit `_ = e;` is a compile error (`E0340`). If $\tau$ is `@must_destroy`, even `_ = e;` is forbidden (`E0351`).

---

## 4. Trait Coherence, Orphan Rule & Object Safety

### 4.1 Coherence & Orphan Rule

To guarantee global uniqueness of trait implementations across independently compiled packages without link-time conflicts:

1. **No Overlapping Implementations (`E0501`)**: Within the visible dependency DAG, two implementations `implement<...> Trait<A1..An> for T1` and `implement<...> Trait<B1..Bn> for T2` must not unify under any substitution of type/const parameters.
2. **Package Orphan Rule (`E0502`)**: An `implement<P1..Pm> Trait<T1..Tn> for T0` declared in package $P_{\text{cur}}$ is legal iff:
   - `Trait` is declared in $P_{\text{cur}}$, **OR**
   - In the ordered type sequence $(T_0, T_1, \dots, T_n)$, there exists at least one nominal type (`struct`, `enum`, `distinct`) declared in $P_{\text{cur}}$ at index $k$ such that no bare uncovered type parameter $P_j$ appears at any earlier index $i < k$ (Rust RFC 2451 ordered uncovered-type rule).

### 4.2 Object Safety (`*dyn Trait`, `E0343`)

A trait `Trait` may be erased into `*dyn Trait` / `*const dyn Trait` iff:
- `Trait` does not require `Self: Sized` as a superbound;
- Every non-`where Self: Sized` method has a receiver of type `*Self` or `*const Self`, has zero generic type/const parameters, and does not mention `Self` in parameter or return positions except as the receiver;
- `Trait` has no associated constants, and all associated types are fully specified at the `dyn Trait<Assoc = Concrete>` site.

---

## 5. Three-Tier Visibility Rules (`private` / `package` / `public`)

Every declaration, struct field, and `import` carries an effective visibility $v \in \{\texttt{private}, \texttt{package}, \texttt{public}\}$ (default is `private`, except enum variants and trait items which inherit the enclosing type/trait visibility):

| Modifier | Accessible From |
|---|---|
| *(omitted / private)* | Strictly the declaring `.tmznr` module file (`file_id == decl.file_id`) |
| `package` | Any `.tmznr` module belonging to the **same** `temzunari.toml` package (`caller.pkg_id == decl.pkg_id`) |
| `public` | Any module in any package that depends on the declaring package |

**Uniform Enforcement (`E0330`)**:
Visibility is checked uniformly at **all** five name-resolution sites:
1. Value/function path references (`mod.item`)
2. Type path references (`mod.TypeName` in annotations, `implement`, and casts)
3. Struct field reads, writes, destructuring patterns, and struct literals (`S { priv_field: ... }` outside the declaring module/package is `E0330`)
4. Inherent method calls (`x.priv_method()`)
5. Selective & re-exporting imports (`import mod.{priv_item};` and `public import` — an item with `private` or `package` visibility cannot be re-exported as `public`, `E0331`).

---

## 6. Primary References

- Jana Dunfield, Neel Krishnaswami, *"Bidirectional Typing"*, ACM Computing Surveys Vol. 54, Issue 5, Article 98, 2021 (DOI: `10.1145/3450952`).
- Luc Maranget, *"Warnings for Pattern Matching"*, Journal of Functional Programming Vol. 17, Issue 3, 2007 (DOI: `10.1017/S0956796807006223`).
- Niko Matsakis, *Rust RFC 2451: Re-Rebalancing Coherence*, https://rust-lang.github.io/rfcs/2451-re-rebalancing-coherence.html
