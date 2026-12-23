; Tree-sitter highlight queries for Temzunari v1.0.0 (Neovim / Zed / Helix)
; Every keyword literal and node type below is verified to exist in grammar.js.

; --- Keywords ---

[
  "if"
  "else"
  "switch"
  "case"
  "default"
] @keyword.conditional

[
  "for"
  "in"
  "break"
  "continue"
] @keyword.repeat

(while_let_statement ["while" "let"] @keyword.repeat)

"return" @keyword.return

[
  "import"
  "as"
] @keyword.import

"function" @keyword.function

[
  "type"
  "struct"
  "enum"
  "trait"
  "implement"
] @keyword.type

[
  "public"
  "package"
  "extern"
  "const"
  "var"
  "static"
  "dyn"
] @keyword.modifier

[
  "defer"
  "errdefer"
  "macro"
  "quote"
  "where"
] @keyword

(if_statement "let" @keyword.conditional)
(if_expression "let" @keyword.conditional)
(is_expression "is" @keyword.operator)
(import_asm_declaration "asm" @keyword.import)
(asm_item "from" @keyword.import)
(macro_binds_clause "binds" @keyword)
(quote_expression ["expr" "stmt" "decl"] @keyword)

; --- Operators & Punctuation ---

[
  "+" "-" "*" "/" "%"
  "==" "!=" "<" "<=" ">" ">="
  "&&" "||" "!"
  "&" "|" "^" "~" "<<" ">>"
  "=" "+=" "-=" "*=" "/=" "%=" "<<=" ">>=" "&=" "|=" "^="
  "++" "--"
  ".." "..=" "..."
  "?" ".*"
] @operator

[
  "(" ")"
  "{" "}"
  "[" "]"
] @punctuation.bracket

[
  "," ";" ":" "."
] @punctuation.delimiter

(attribute ["@" "!"] @attribute)
(meta_var "$" @punctuation.special)

; --- Comments ---

(shebang) @keyword.directive
(module_doc_comment) @comment.documentation
(doc_comment) @comment.documentation
(line_comment) @comment
(block_comment) @comment

; --- Literals ---

(boolean_literal) @boolean
(integer_literal) @number
(float_literal) @number.float
(string_literal) @string
(raw_string_literal) @string
(multiline_string_literal) @string
(byte_literal) @character
(escape_sequence) @string.escape

; --- Attributes ---

(attribute name: (identifier) @attribute)

; --- Built-in Types, Traits, Functions & Variables ---

((identifier) @type.builtin
  (#any-of? @type.builtin
    "Void" "Never" "Bool" "Byte"
    "Int8" "Int16" "Int32" "Int64" "ISize"
    "UInt8" "UInt16" "UInt32" "UInt64" "USize"
    "Float32" "Float64" "Vec4I32" "Vec2F64"
    "Self" "Option" "Result" "Range" "RangeInclusive"
    "UnsafeCell" "Ordering"
    "PartialEq" "Eq" "PartialOrd" "Ord" "From"
    "Index" "IndexMut" "Callable" "Send" "Sync" "Sized"))

((identifier) @variable.builtin
  (#eq? @variable.builtin "self"))

(call_expression
  function: (identifier) @function.builtin
  (#eq? @function.builtin "len"))

; --- Declarations ---

(function_declaration name: (identifier) @function)
(asm_item name: (identifier) @function)
(type_declaration name: (identifier) @type.definition)
(trait_declaration name: (identifier) @type.definition)
(associated_type_declaration name: (identifier) @type.definition)
(type_parameter name: (identifier) @type)
(where_predicate target: (identifier) @type)
(associated_type_binding name: (identifier) @type)
(field_declaration name: (identifier) @property)
(enum_variant name: (identifier) @constant)
(parameter name: (identifier) @variable.parameter)
(macro_declaration name: (identifier) @function.macro)
(macro_parameter kind: (identifier) @type)
(import_declaration alias: (identifier) @module)
(import_asm_declaration alias: (identifier) @module)
(import_item name: (identifier) @variable)
(import_item alias: (identifier) @variable)

; --- Expressions & Patterns ---

(matches_expression "matches" @function.macro)
(macro_invocation macro: (path (identifier) @function.macro .))
(macro_block_invocation macro: (path (identifier) @function.macro .))

(call_expression function: (identifier) @function.call)
(call_expression function: (field_expression field: (identifier) @function.method.call))

(field_expression field: (identifier) @property)
(call_argument label: (identifier) @variable.parameter)
(pattern_argument label: (identifier) @property)

(leading_dot_expression member: (identifier) @constant)
(leading_dot_pattern variant: (identifier) @constant)
(generic_variant_pattern variant: (identifier) @constant)

(labeled_block_expression label: (identifier) @label)
(for_statement label: (identifier) @label)
(for_in_statement label: (identifier) @label)
(while_let_statement label: (identifier) @label)
(break_statement label: (identifier) @label)
(continue_statement label: (identifier) @label)

(capture_ref name: (identifier) @variable)
(capture_item name: (identifier) @variable)
(meta_var name: (identifier) @variable.special)

(wildcard_pattern) @variable.builtin
