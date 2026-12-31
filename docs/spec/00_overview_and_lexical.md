# Temzunari v3 Language Specification — Part 0: Overview & Lexical Grammar

## 1. Design Principles & Execution Model

Temzunari is a statically typed, systems programming language with a 100% pure self-hosted compiler, assembler, linker, and language server targeting no-libc Linux `x86-64` Static-PIE ELF64 (and freestanding WebAssembly `wasm32-freestanding` in Phase 4).

The v3 specification establishes five foundational invariants across the language and compiler:

1. **Lossless Source Representation**: Every UTF-8 input byte stream is tokenized into a trivia-preserving token stream and concrete syntax tree (CST) such that concatenating leaf tokens reproduces the input byte-for-byte ($\text{reconstruct}(\text{parse}(S)) \equiv S$), even in the presence of syntax errors.
2. **Sound Memory & Resource Safety without Garbage Collection**:
   - Stack and scoped reference lifetimes are statically tracked via modular **System Capless** capture types ($T^{\wedge C}$ with reach capabilities $r^*$).
   - Must-clean-up OS and synchronization handles (`MutexGuard`, `File`, `JoinHandle`, `Child`) are statically enforced via **`@must_destroy` linear resource types**.
   - Hardware, FFI, and raw-address operations are strictly isolated behind explicit **`unsafe { ... }`** and **`unsafe function`** boundaries.
3. **Explicit Control Flow & Allocation**: There are no hidden heap allocations, implicit destructors, exceptions, or implicit numeric widening/narrowing conversions. Fallible operations use `Result<T, E>` / `Option<T>` and explicit `?` propagation.
4. **Deterministic Bit-for-Bit Compilation**: Identical source trees, `temzunari.lock`, and build flags produce bit-for-bit identical ELF64 outputs independent of directory path (with `--remap-path-prefix`), thread count (`--jobs`), locale, or wall-clock time, preserving the 3-stage self-hosting fixed point ($\text{sha256}(\text{stage2}) = \text{sha256}(\text{stage3})$).
5. **Zero Silent Undefined Behavior in Safe Modes**: In `debug` and `release-safe` modes, integer arithmetic overflow, division/remainder by zero, invalid shift counts, and out-of-bounds array/slice accesses deterministically emit a diagnostic code (`R0001`..`R0006`) to `stderr` and trap immediately (`SIGILL`).

---

## 2. Compilation Units: Workspaces, Packages, and Modules

- **Source Encoding**: Source files (`.tmznr`) are UTF-8 encoded byte sequences. A leading UTF-8 BOM is rejected as a lexical error (`E0001`). Display column widths in diagnostics follow Unicode Standard Annex #29 extended grapheme clusters, while LSP positions map bijectively between UTF-8 byte offsets and UTF-16 code units.
- **Module**: Each `.tmznr` file defines a single module whose logical path is derived from its `src/`-relative file path (`src/foo/bar.tmznr` $\mapsto$ `<pkg>.foo.bar`; `src/lib.tmznr` or `src/main.tmznr` defines the package root).
- **Package**: A directory containing `temzunari.toml` with a `[package]` manifest. A package is the unit of dependency resolution, `package` visibility, incremental `.a` / `.tmzmeta` compilation, and orphan-rule coherence.
- **Workspace**: A root `temzunari.toml` containing `[workspace] members = [...]` grouping multiple packages under shared build orchestration.
- **Prelude**: Every module implicitly brings core primitive types and `std.core`, `std.option.Option`, `std.result.Result`, `std.iter`, and `std.range` traits/types into the root universe scope unless explicitly disabled in freestanding kernels.

---

## 3. Lexical Grammar (EBNF)

### 3.1 Trivia & Comments

Trivia tokens are attached to CST nodes for formatting, documentation extraction (`///` outer doc, `//!` module doc), and lossless reconstruction, and are ignored by semantic parsing:

```ebnf
Trivia          ::= Whitespace | Newline | LineComment | BlockComment | Shebang ;
Whitespace      ::= ( ' ' | '\t' | '\r' )+ ;
Newline         ::= '\n' ;
Shebang         ::= '#!' [^\n]* ;                     (* valid only at byte offset 0 *)
LineComment     ::= '//' [^\n]* ;                     (* '///' and '//!' carry doc text *)
BlockComment    ::= '/*' ( [^*] | '*' [^/] | BlockComment )* '*/' ;  (* nested block comments supported *)
```

Unterminated `BlockComment` is a lexical error (`E0003`).

### 3.2 Keywords & Identifiers

Temzunari v3 reserves **33 keywords** that cannot be used as ordinary value or type identifiers:

```text
as          break       case        const       continue    default
defer       dyn         else        enum        errdefer    extern
false       for         function    if          implement   import
in          macro       package     public      quote       return
static      struct      switch      trait       true        type
unsafe      var         where
```

> **Note on `unsafe` Migration (N-1 Bootstrap)**: While `unsafe` is introduced as a reserved keyword in the v3 grammar (`Phase 1 / T09` & `Phase 2 / T14`), no identifier named `unsafe` may be introduced in `packages/` or `std/`.

**Contextual Keywords** (lexed as `Ident` and recognized only in fixed syntactic positions):
- `asm`: `import asm "<path.s>" as <alias> { ... }`
- `from`: external link symbol binding inside `import asm` items
- `let`: pattern binding in `if (let Pat = expr)` and `for` / `while (let Pat = expr)`
- `is`: boolean pattern test `expr is Pat [if guard]`
- `binds`: hygienic macro binder list `macro m(...) $body binds ($x) { ... }`
- `cap`: universal root capability name inside capture sets `^{cap, ...}`

```ebnf
Ident           ::= IdentStart IdentContinue* ;
IdentStart      ::= 'A'..'Z' | 'a'..'z' | '_' ;
IdentContinue   ::= IdentStart | '0'..'9' ;
MacroVar        ::= '$' Ident ;                       (* valid inside macro / quote *)
```

A single underscore `_` is the wildcard discard pattern / unlabelled parameter marker and never binds a value in scope.

### 3.3 Literals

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
RawStringLit    ::= 'r' '#'* '"' RawBody '"' '#'* ;   (* matching leading/trailing '#' count *)
BoolLit         ::= 'true' | 'false' ;

EscapeSeq       ::= '\\' ( 'n' | 'r' | 't' | '\\' | '"' | "'" | '0'
                         | 'x' HexDigit HexDigit
                         | 'u{' HexDigit{1,6} '}' ) ;
```

- **Unsuffixed Integer Literals**: Synthesize `Int32` when unconstrained, or check bidirectionally against an expected integer type $\tau \in \{\text{Int8}..\text{USize}\}$ iff the mathematical value lies within $[\min(\tau), \max(\tau)]$ (out-of-range literal is compile error `E0201`).
- **Unsuffixed Float Literals**: Synthesize `Float64`, or check against `Float32` / `Float64`.
- **String Literals**: Have static storage duration in `.rodata` and type `[]const Byte` (UTF-8 validated except explicit `\xHH` raw byte escapes).
- **Byte Literals**: Have type `Byte` (`UInt8`).

### 3.4 Operators, Punctuation & Attributes

- **Arithmetic (checked in `debug`/`release-safe`, wrapping in `release-fast`)**: `+`, `-`, `*`, `/`, `%`, unary `-`
- **Bitwise & Shift**: `&`, `|`, `^`, `~`, `<<`, `>>`
- **Comparison (non-associative, returns `Bool`)**: `==`, `!=`, `<`, `<=`, `>`, `>=`
- **Short-Circuit Logical (`Bool` operands only)**: `&&`, `||`, unary `!`
- **Assignment Statements (not expressions)**: `=`, `+=`, `-=`, `*=`, `/=`, `%=`, `&=`, `|=`, `^=`, `<<=`, `>>=`, postfix `++`, `--`
- **Pointers, Slices & Propagation**: `&expr` (address-of), `expr.*` (postfix dereference), `a[i]` (index), `a[lo:hi]` (half-open slice), `expr?` (early error/none return), `expr as Type` (explicit primitive/pointer cast)
- **Ranges**: `lo..hi` (exclusive), `lo..=hi` (inclusive)
- **Capture Set Annotation**: `Type^{c1, c2, r*}`
- **Outer Attributes**:
  ```ebnf
  Attribute       ::= '@' Ident ( '(' AttrArgList? ')' )? ;
  AttrArgList     ::= AttrArg ( ',' AttrArg )* ','? ;
  AttrArg         ::= ( Ident ':' )? Expr ;
  ```
  Inner attributes (`@!name`) and unimplemented no-op attributes are strictly forbidden (`E0101` / `E0341`). Every accepted attribute must have observable semantic, layout, diagnostic, or codegen behavior verified by tests.

---

## 4. Primary References

- Unicode Consortium, *Unicode Standard Annex #29: Unicode Text Segmentation*, Revision 45 (Unicode 16.0), https://www.unicode.org/reports/tr29/
- Aleksey Kladov, *Rowan Red-Green Lossless Syntax Trees*, rust-analyzer Architecture Guide, https://rust-analyzer.github.io/
