package diag

import (
	"fmt"
	"strings"
)

const (
	categoryLexer   = "lexer"
	categoryParser  = "parser"
	categoryAST     = "ast"
	categorySema    = "sema"
	categoryDoc     = "doc"
	categoryWarning = severityWarningName
	sampleMainEmpty = "function main() {}"
)

// CodeExplanation describes a stable Temzunari diagnostic code for `temzunari explain <code>`.
type CodeExplanation struct {
	Code        string
	Category    string
	Title       string
	Summary     string
	ExampleBad  string
	ExampleGood string
	Remediation string
}

// ExplainCode looks up the offline documentation for a stable diagnostic code (e.g. "E0307").
func ExplainCode(code string) (CodeExplanation, bool) {
	upper := strings.ToUpper(strings.TrimSpace(code))
	for _, entry := range AllCodes() {
		if entry.Code == upper {
			return entry, true
		}
	}

	return CodeExplanation{
		Code:        "",
		Category:    "",
		Title:       "",
		Summary:     "",
		ExampleBad:  "",
		ExampleGood: "",
		Remediation: "",
	}, false
}

// AllCodes returns all registered diagnostic code explanations.
func AllCodes() []CodeExplanation {
	const estimatedCodeCount = 48

	codes := make([]CodeExplanation, 0, estimatedCodeCount)
	codes = append(codes, frontendCodeCatalog()...)
	codes = append(codes, semaCodes01To08()...)
	codes = append(codes, semaCodes09To16()...)
	codes = append(codes, semaCodes17To24()...)
	codes = append(codes, semaCodes25To31()...)
	codes = append(codes, semaCodes40To48()...)

	return codes
}

// FormatExplanation renders exp as a readable offline CLI explanation document.
func FormatExplanation(exp CodeExplanation) string {
	var builder strings.Builder

	fmt.Fprintf(&builder, "%s [%s]: %s\n\n", exp.Code, exp.Category, exp.Title)
	builder.WriteString(exp.Summary)
	builder.WriteString("\n")

	if exp.ExampleBad != "" {
		builder.WriteString("\nErroneous example:\n\n")
		writeIndentedBlock(&builder, exp.ExampleBad)
	}

	if exp.ExampleGood != "" {
		builder.WriteString("\nFixed example:\n\n")
		writeIndentedBlock(&builder, exp.ExampleGood)
	}

	if exp.Remediation != "" {
		builder.WriteString("\nHow to fix:\n  ")
		builder.WriteString(exp.Remediation)
		builder.WriteString("\n")
	}

	return builder.String()
}

func writeIndentedBlock(builder *strings.Builder, block string) {
	for line := range strings.SplitSeq(strings.TrimRight(block, "\n"), "\n") {
		builder.WriteString("    ")
		builder.WriteString(line)
		builder.WriteString("\n")
	}
}

func makeCode(code, cat, title, summary, bad, good, fix string) CodeExplanation {
	return CodeExplanation{
		Code:        code,
		Category:    cat,
		Title:       title,
		Summary:     summary,
		ExampleBad:  bad,
		ExampleGood: good,
		Remediation: fix,
	}
}

func frontendCodeCatalog() []CodeExplanation {
	return []CodeExplanation{
		makeCode("E0001", categoryLexer, "Invalid character or malformed token",
			"The lexer encountered a byte sequence or character not valid in Temzunari source files.",
			"const x = @@@;", "const x = 42i32;",
			"Remove the invalid character or ensure the source file is encoded as valid UTF-8."),
		makeCode("E0002", categoryLexer, "Unterminated string or byte literal",
			"A quoted string, raw string, or byte literal reached EOF without a closing delimiter.",
			"const s = \"hello;", "const s = \"hello\";",
			"Close the literal with its matching quote delimiter."),
		makeCode("E0003", categoryLexer, "Unterminated block comment",
			"A nestable block comment (`/* ... */`) was not closed before the end of the file.",
			"/* outer /* inner */", "/* outer /* inner */ */",
			"Add matching `*/` closing delimiters for every nested `/*`."),
		makeCode("E0101", categoryParser, "Unexpected token in syntax",
			"The parser encountered a token that does not match the expected grammar construct.",
			"function main( {}", sampleMainEmpty,
			"Check for missing delimiters (`)`, `}`, `;`) or misspelled keywords."),
		makeCode("E0201", categoryAST, "Invalid literal or syntax lowering error",
			"A parsed literal, operator, or declaration failed syntactic validation during AST lowering.",
			"const n: Int8 = 999999999999999999999999;", "const n: Int32 = 42i32;",
			"Ensure numeric literals, escapes, and declaration syntax follow the language specification."),
	}
}

func semaCodes01To08() []CodeExplanation {
	return []CodeExplanation{
		makeCode("E0301", categorySema, "Module not found",
			"An `import` references a module path not found in the project, dependencies, or `std`.",
			"import std.nonexistent;", "import std.fmt;",
			"Check the module path spelling, file location, or dependency entry in `temzunari.toml`."),
		makeCode("E0302", categorySema, "Duplicate declaration",
			"Two declarations in the same scope share the same identifier.",
			"const x = 1i32;\nconst x = 2i32;", "const x = 1i32;\nconst y = 2i32;",
			"Rename one of the declarations or move it to an inner scope."),
		makeCode("E0303", categorySema, "Cyclic module import",
			"A cyclic dependency exists across package boundaries or unresolvable module init order.",
			"// pkgA imports pkgB and pkgB imports pkgA", "// Extract shared types into pkgCommon",
			"Break the cycle by extracting shared definitions into a separate module."),
		makeCode("E0304", categorySema, "Undefined symbol",
			"An identifier was referenced that is not defined in the current scope or imported modules.",
			"return unknown_var;", "const value = 1i32;\nreturn value;",
			"Declare the symbol, import its module, or fix the spelling."),
		makeCode("E0305", categorySema, "Inaccessible private item",
			"Code attempted to access a non-`public` item from another module.",
			"other.helper();", "public function helper() {}",
			"Mark the item `public` in its defining module or use a public API."),
		makeCode("E0306", categorySema, "Cannot construct struct with private fields",
			"Direct struct literal construction from another module requires all fields to be `public`.",
			"const p = other.Point(x: 1i32);", "const p = other.Point.init(x: 1i32);",
			"Use a `public` constructor function or mark the struct fields `public`."),
		makeCode("E0307", categorySema, "Type mismatch",
			"An expression's inferred type is not assignable to the expected type.",
			"const x: Int32 = true;", "const x: Int32 = 1i32;",
			"Provide a value of the expected type or perform an explicit conversion."),
		makeCode("E0308", categorySema, "Invalid operator for operand types",
			"A unary or binary operator cannot be applied to the given operand types.",
			"const x = true + 1i32;", "const x = 1i32 + 1i32;",
			"Use operands whose types support the operator, or implement the relevant trait."),
	}
}

func semaCodes09To16() []CodeExplanation {
	return []CodeExplanation{
		makeCode("E0309", categorySema, "Use of Void expression as a value",
			"A function returning Void cannot be bound to a variable or passed as an argument.",
			"const x = print_hello();", "print_hello();",
			"Call the Void function as a statement instead of using it as a value."),
		makeCode("E0310", categorySema, "Expression is not callable",
			"Call syntax `expr(...)` was used on a value that is not a function, closure, or constructor.",
			"const n = 42i32;\nn();", "function answer(): Int32 { return 42i32; }\nconst n = answer();",
			"Ensure the callee resolves to a callable function, closure, or type constructor."),
		makeCode("E0311", categorySema, "Wrong number of arguments",
			"A call passed fewer or more arguments than the callee's parameter list accepts.",
			"add(a: 1i32);", "add(a: 1i32, b: 2i32);",
			"Pass all required arguments matching the function signature."),
		makeCode("E0312", categorySema, "Assignment to immutable binding",
			"A `const` binding or `*const T` pointer target cannot be mutated.",
			"const x = 1i32;\nx = 2i32;", "var x = 1i32;\nx = 2i32;",
			"Declare the variable with `var` instead of `const`, or use a mutable pointer `*T`."),
		makeCode("E0313", categorySema, "Invalid return statement",
			"A `return` statement has an incompatible value or appears inside `defer`/`errdefer`.",
			"defer { return; }", "defer { cleanup(); }",
			"Avoid returning from `defer`/`errdefer` and match the enclosing function's return type."),
		makeCode("E0314", categorySema, "Condition must have type Bool",
			"Conditions in `if` and `for` statements must be `Bool`; implicit truthiness is forbidden.",
			"if (count) {}", "if (count != 0i32) {}",
			"Write an explicit boolean comparison."),
		makeCode("E0315", categorySema, "Argument label mismatch",
			"Temzunari uses explicit named arguments; the supplied label does not match the parameter.",
			"add(x: 1i32, y: 2i32);", "add(a: 1i32, b: 2i32);",
			"Use the exact parameter names from the callee's declaration."),
		makeCode("E0316", categorySema, "Direct slice comparison is not supported",
			"Slices cannot be compared directly with `==` or `!=`.",
			"if (a == b) {}", "if (slices.equal(a: a, b: b)) {}",
			"Compare slice contents explicitly using `std.slices` helpers."),
	}
}

func semaCodes17To24() []CodeExplanation {
	return []CodeExplanation{
		makeCode("E0317", categorySema, "Conflicting type parameter inference",
			"Multiple arguments inferred incompatible concrete types for the same generic parameter.",
			"same(a: 1i32, b: 2i64);", "same(a: 1i64, b: 2i64);",
			"Align argument types or specify explicit type arguments."),
		makeCode("E0318", categorySema, "Cannot infer generic type parameter",
			"The compiler could not infer one or more generic type arguments from the call site.",
			"const x = make_empty();", "const x = make_empty<Int32>();",
			"Provide explicit generic type arguments `<T>`."),
		makeCode("E0319", categorySema, "Trait bound or constraint violation",
			"A concrete type argument does not satisfy a `where` trait bound required by the generic item.",
			"sort<Opaque>(items: buf);", "implement Ord for Item { ... }\nsort<Item>(items: buf);",
			"Implement the required trait for the type or choose a type that satisfies the bound."),
		makeCode("E0320", categorySema, "Missing return statement",
			"A function with a non-Void return type has control-flow paths that do not return.",
			"function f(cond: Bool): Int32 { if (cond) { return 1i32; } }",
			"function f(cond: Bool): Int32 { if (cond) { return 1i32; } return 0i32; }",
			"Ensure every reachable control-flow path ends with `return` or a diverging call."),
		makeCode("E0321", categorySema, "Recursive type has infinite size",
			"A struct or enum contains itself directly by value without indirection.",
			"type Node struct { next: Node }", "type Node struct { next: *Node }",
			"Introduce pointer indirection (`*Node` or `Option<*Node>`) to break the cycle."),
		makeCode("E0322", categorySema, "Invalid entry point signature",
			"The `main` entry function has an unsupported signature or is missing in an executable.",
			"function main(x: Int32) {}", sampleMainEmpty,
			"Define `function main()` or `function main(init: std.start.Init)` as the entry point."),
		makeCode("E0323", categorySema, "Implicit lossy numeric conversion",
			"Implicit narrowing or signed/unsigned conversion is disallowed to prevent silent truncation.",
			"const b: UInt8 = big_i64;", "const b: UInt8 = UInt8(value: big_i64);",
			"Perform an explicit conversion or widen the target type."),
		makeCode("E0324", categorySema, "Missing initializer",
			"A `const` or non-zero-initializable binding requires an explicit initializer expression.",
			"const x: Int32;", "const x: Int32 = 0i32;",
			"Provide an initializer expression `= ...`."),
	}
}

func semaCodes25To31() []CodeExplanation {
	return []CodeExplanation{
		makeCode("E0325", categorySema, "Stack-local reference escapes function",
			"Static escape analysis detected a pointer to a local stack variable escaping its frame.",
			"function bad(): *Int32 { var x = 1i32; return &x; }",
			"function good(): Int32 { const x = 1i32; return x; }",
			"Return the value by copy or allocate it with an explicit `std.mem.Allocator`."),
		makeCode("E0326", categorySema, "Non-exhaustive switch statement",
			"A `switch` does not cover all enum variants or values and lacks a `default` branch.",
			"switch (opt) { case Option.Some(v): {} }",
			"switch (opt) { case Option.Some(v): {} case Option.None: {} }",
			"Handle all missing cases or add a `default:` branch."),
		makeCode("E0327", categorySema, "Invalid closure capture",
			"A closure attempted to capture an outer variable in a disallowed context.",
			"// Capturing a local in a freestanding function pointer",
			"// Pass the state explicitly as a parameter",
			"Pass required state explicitly as function parameters."),
		makeCode("E0328", categorySema, "Invalid loop label or break/continue target",
			"A `break` or `continue` appears outside a loop or references an unknown label.",
			"function f() { break; }", "function f() { for (true) { break; } }",
			"Use `break`/`continue` only inside an enclosing loop and verify label names."),
		makeCode("E0329", categorySema, "Invalid `?` try operator usage",
			"The `?` operator requires an `Option`/`Result` operand and a compatible return type.",
			"function f(): Int32 { const x = maybe()?; return x; }",
			"function f(): Option<Int32> { const x = maybe()?; return Option.Some(value: x); }",
			"Change the enclosing function's return type or handle the value via `switch`."),
		makeCode("E0330", categorySema, "Invalid compile-time constant expression",
			"An expression required at compile time (`const`, `static if`) could not be evaluated purely.",
			"const x = runtime_call();", "const x = 1i32 + 2i32;",
			"Use only compile-time constants and pure `const function` calls."),
		makeCode("E0331", categorySema, "Macro expansion error",
			"A hygienic macro invocation failed during expansion or produced malformed syntax.",
			"my_macro!(bad syntax);", "my_macro!(valid_arg);",
			"Check the macro definition and invocation arguments."),
	}
}

func semaCodes40To48() []CodeExplanation {
	return []CodeExplanation{
		makeCode("E0340", categorySema, "Unused non-Void return value",
			"Non-Void return values must be used unless the callee is marked `@can_ignore_use`.",
			"compute_value();", "_ = compute_value();",
			"Bind the return value to a variable or explicitly discard it with `_ = expr;`."),
		makeCode("E0341", categorySema, "Unknown or misplaced attribute",
			"An `@attribute` name is unrecognized or cannot be applied to this declaration.",
			"@unknown_attr function f() {}", "@test function test_f() {}",
			"Use a supported attribute such as `@repr`, `@packed`, `@align`, `@test`, or `@bench`."),
		makeCode("E0342", categorySema, "Cannot take pointer to `@packed` struct field",
			"Fields of `@packed` structs may be unaligned, so `&s.field` is statically forbidden.",
			"const p = &packed_val.field;", "const copy = packed_val.field;",
			"Copy the field value to a local variable before taking its address."),
		makeCode("E0343", categorySema, "Trait is not dyn-compatible",
			"A trait used as `*dyn Trait` has generic methods or non-dispatchable `Self` usage.",
			"const p: *dyn GenericTrait = &v;", "// Remove method generics from dyn trait methods",
			"Ensure all methods on a `dyn` trait take `self` by pointer with no method generics."),
		makeCode("E0344", categorySema, "Thread-safety (`Send`/`Sync`) violation",
			"A non-`Send` or non-`Sync` type was transferred or shared across an OS thread boundary.",
			"// Spawning a thread capturing a raw non-Send handle",
			"// Wrap shared mutable state in std.sync.Mutex<T>",
			"Use thread-safe primitives such as `std.sync.Mutex<T>` or `std.atomic.Value<T>`."),
		makeCode("E0345", categorySema, "Unused local variable",
			"Temzunari enforces a Go/Zig-style policy where unused local bindings are compile errors.",
			"const temp = 42i32;", "const _temp = 42i32;",
			"Use the variable, remove it, or prefix its name with `_` to mark it intentionally unused."),
		makeCode("E0346", categorySema, "Unused module import",
			"An imported module is never referenced anywhere in this file.",
			"import std.math;\n"+sampleMainEmpty, sampleMainEmpty,
			"Remove the unused `import` statement (or use `public import` to re-export it)."),
		makeCode("E0347", categoryDoc, "Dangling doc comment (`///`)",
			"A `///` item doc comment is not immediately followed by a documentable declaration.",
			"/// stray comment\n\n"+sampleMainEmpty, "/// Main entry point.\n"+sampleMainEmpty,
			"Place `///` directly above a declaration, use `//!` for module docs, or `//` for comments."),
		makeCode("E0348", categoryDoc, "Broken intra-doc cross-link",
			"A ``[`Symbol`]`` reference inside a `///` or `//!` doc comment does not resolve.",
			"/// See [`MissingType`].\nfunction f() {}", "/// See [`Point`].\nfunction f() {}",
			"Fix the symbol name in ``[`...`]`` or remove link brackets if it is not a symbol."),
		makeCode("W0001", categoryWarning, "Deprecated item usage",
			"Code references an item marked as deprecated.",
			"old_api();", "new_api();",
			"Migrate to the replacement API indicated by the diagnostic help message."),
	}
}
