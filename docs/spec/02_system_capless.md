# Temzunari v3 Language Specification — Part 2: System Capless Capture Tracking

## 1. Motivation & Relationship to v2.4 MIR Escape Analysis

In Temzunari v2.4 (`packages/tmz_middle/src/mir_escape.tmznr`), stack escape detection (`E0325`) operated as a post-monomorphization, flow-insensitive interprocedural taint pass over MIR. While effective for direct calls, post-monomorphization MIR analysis has three fundamental limitations that v3 resolves via **modular type-system capture checking**:

1. **Indirect & Dynamic Dispatch Soundness**: Through function pointers `function(A): R` and trait objects `*dyn Trait`, callees are unknown at MIR construction; capture bounds must be part of the static type signature.
2. **Generic Containers ("What's in the Box")**: Storing scoped pointers inside `Vec<*Int32>` or `Option<[]const Byte>` previously lost track of which outer variable's stack frame was captured inside the generic type parameter without verbose existential types.
3. **Separate / Incremental Compilation (`Phase 2 / T12` & `Phase 7 / T38`)**: Modular `.tmzmeta` package interfaces require checking callers purely against callee signatures without inspecting callee MIR bodies.

Temzunari v3 adopts **System Capless** and its surface calculus **System Reacap** (Xu, Bračevac, Pham, Odersky, PACMPL OOPSLA 2025), extending $\text{CC}_{<:\square}$ (Boruch-Gruszecki et al., ACM TOPLAS 2023) to no-GC systems pointers, slices, closures, and linear guards.

---

## 2. Syntax of Capturing Types & Capabilities

Every type expression may carry an explicit capture set annotation $C$:

```ebnf
CapturingType   ::= BaseType ( '^' '{' CapElemList? '}' )? ;
CapElemList     ::= CapElem ( ',' CapElem )* ;
CapElem         ::= 'cap'                       (* universal root capability *)
                  | Ident                       (* term / parameter / region capability x *)
                  | Ident '*' ;                 (* reach capability x* : "what's inside x's boxes" *)
```

### 2.1 Semantic Meaning of Capability Elements

- **Pure / Uncapturing Value ($T^{\wedge \emptyset}$, written simply `T` for value types)**: Captures no scoped stack storage or capability handles; freely returnable and storable in static/heap structures.
- **Term Capability `x`**: Witnesses direct or transitive reference to the storage/capability bound to in-scope immutable binding or parameter `x` (for example, `&local_var` has type `*T^{local_var}`; a slice of a local array `arr[0:4]` has type `[]T^{arr}`).
- **Universal Root Capability `cap`**: Top element of the capability lattice ($\forall C.\ C <: \{\texttt{cap}\}$). An unannotated pointer/slice parameter `p: *const T` in a function signature desugars to a fresh parameter-bound capability `p: *const T^{cap}` scoped strictly to the call frame (cannot escape into globals, outliving heap boxes, or unannotated return types).
- **Reach Capability `x*`**: Witnesses the existentially quantified capture set hidden inside boxed/generic type arguments of parameter or variable `x`.
  - Example: Given `v: *const Vec<*const Node^{cap}>`, `v` itself has direct capability `{v}`, while elements extracted from `v` (`v.get(index: 0)`) have capture set `{v*}` (*what is inside `v`*), distinguishing the lifetime of the container reference `v` from the lifetime of the pointers stored inside `v`!

### 2.2 Surface Defaults (90%+ Zero-Annotation Ergonomics)

Following System Reacap's ergonomic defaults:
1. **Value Types (`Int32`, `Bool`, POD structs/enums without pointer/slice/closure/dyn fields)**: Always have empty capture set $\emptyset$.
2. **Pointer / Slice / `*dyn Trait` Parameters**: Unannotated `p: *const T` in `function f(p: *const T)` binds implicit parameter capability `{p}` valid for the body of `f`.
3. **Return Types**:
   - An unannotated pointer/slice return type `: *const U` when the function has **exactly one** `self` or pointer/slice parameter `p` does **not** implicitly alias `p` in v3 unless explicitly declared `: *const U^{p}` (or `: *const U^{self}` on methods where documented; explicit capture sets on escaping returns remain mandatory so signatures self-document aliasing!).
   - An unannotated return type with `^{}` (empty) guarantees the returned reference points only to static `.rodata`/globals or freshly allocated heap memory owned by an arena/allocator outliving the call.
4. **Closures**: `function[a, &b](x: Int32): Int32 { ... }` synthesizes type `function[{a, b}](Int32): Int32`. Passing a closure to a higher-order parameter `cb: function[{cap}](Int32): Int32` permits arbitrary scoped captures that do not outlive the call; `cb: function[{}](Int32): Int32` requires a capture-free (pure/static) function, such as for `thread.spawn` without a lexical `thread.Scope`.

---

## 3. Subcapturing & Subtyping Calculus

### 3.1 Subcapturing Judgment ($\Gamma \vdash C_1 <: C_2$)

$$\frac{C_1 \subseteq C_2}{\Gamma \vdash C_1 <: C_2} \ (\text{SC-Sub}) \qquad \frac{}{\Gamma \vdash C <: \{\texttt{cap}\}} \ (\text{SC-Top})$$

$$\frac{(x : T^{\wedge C}) \in \Gamma}{\Gamma \vdash \{x\} <: C} \ (\text{SC-Var}) \qquad \frac{\forall c \in C_1.\ \Gamma \vdash \{c\} <: C_2}{\Gamma \vdash C_1 <: C_2} \ (\text{SC-Set})$$

$$\frac{(x : F\langle \dots, U^{\wedge C_{\text{inner}}}, \dots \rangle^{\wedge D}) \in \Gamma}{\Gamma \vdash \{x^*\} <: C_{\text{inner}}} \ (\text{SC-Reach})$$

### 3.2 Capturing Subtyping & Generic Boxing (`Box` / `Unbox`)

$$\frac{\Gamma \vdash S <: T \qquad \Gamma \vdash C_1 <: C_2}{\Gamma \vdash S^{\wedge C_1} <: T^{\wedge C_2}} \ (\text{T-Cap})$$

- **Box Introduction (Storing into Generic Data Structures `Vec<T>`, `Option<T>`, `HashMap<K, V>`)**:
  Type arguments instantiated with non-empty capture sets $U^{\wedge C}$ are boxed by System Capless: inside generic code over `T`, values of `T` are manipulated opacified without leaking `cap`, and at unbox sites (e.g. `vec.get(i)` on receiver `v`), any existential capture inside `T` is opened as the reach capability `v*`!
- **Mutating Through Pointers (`*dst = val;`)**:
  If `dst : *mut (U^{C_dst})^{D}` and `val : U^{C_val}`, assignment requires $\Gamma \vdash C_{\text{val}} <: C_{\text{dst}}$. Consequently, storing `&local_x` (`*Int32^{local_x}`) into an outer pointer parameter `out: *mut (*const Int32^{})` fails because `{local_x}` $\not<:$ $\emptyset$ (`E0325: reference to local variable escapes through pointer parameter`).

---

## 4. Lexical Scope Avoidance & Escape Rejection (`E0325`)

When exiting a lexical block binding local variable `x` (`{ var x = 1; ... }` or function body binding parameters $p_1, \dots, p_n$) with result expression $e : \tau$:

- **Avoidance Condition**: Every capability element occurring positively or negatively in $\tau$ must be **avoidable** with respect to $\{x\}$ — i.e., replaceable via `(SC-Var)` / `(SC-Reach)` by outer capabilities still in $\Gamma_{\text{outer}}$ **without** inflating to untracked `cap` at return/global boundaries!
- If `x` represents stack-allocated storage (`var x: T` or stack array `[N]T`), `x`'s root capability is locally fresh and **not** upper-bounded by any outer variable (`{x}` has no super-capability in $\Gamma_{\text{outer}}$ other than scoped `cap`, which is forbidden in return types and globals). Therefore:
  1. Returning `&x`, `x[0:k]`, `Some(&x)`, or a closure capturing `&x` fails avoidance immediately (`E0325`).
  2. Assigning `&x` into a global `static var` (whose capture bound is $\emptyset$) or into `*out_param` (unless `out_param` explicitly declares `^{x}` in an inner scope) fails subcapturing (`E0325`).
  3. Spawning an unscoped OS thread `thread.spawn` requires `F: Send` with capture set $\emptyset$ (heap/static only), whereas scoped threads `thread.scope(function[s](scope: *Scope^{s}) { ... })` bind `scope` to region `s` and permit spawning closures capturing `^{outer}` guaranteed to join before `s` exits!

---

## 5. Defense-in-Depth with MIR Verification

During `Phase 2 (T14)` and `Phase 3 (T19)`, System Capless typechecking becomes the primary, modular frontend enforcement (`E0325`), while `mir_escape` is retained inside `mir_verify` as a post-lowering sanity oracle verifying that compiler lowering and macro expansion never synthesize an escaping stack pointer behind the typechecker's back.

---

## 6. Primary References

- Yichen Xu, Oliver Bračevac, Cao Nguyen Pham, Martin Odersky, *"What's in the Box: Ergonomic and Expressive Capture Tracking over Generic Data Structures"*, Proceedings of the ACM on Programming Languages (PACMPL), Vol. 9, Issue OOPSLA2, Article 334, Oct 2025 (arXiv: `2507.07648` / `2509.07609`).
- Aleksander Boruch-Gruszecki, Martin Odersky, Edward Lee, Ondřej Lhoták, Jonathan Immanuel Brachthäuser, *"Capturing Types"*, ACM Transactions on Programming Languages and Systems (TOPLAS), Vol. 45, Issue 4, Article 21, Oct 2023 (DOI: `10.1145/3618003`).
