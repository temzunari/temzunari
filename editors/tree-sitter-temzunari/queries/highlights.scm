; Tree-sitter highlight queries for Temzunari (Neovim / Zed / Helix)
; Every keyword literal and node type below is verified to exist in grammar.js.
[
  "as" "break" "case" "const" "continue" "default" "defer" "dyn"
  "else" "enum" "errdefer" "extern" "for" "function" "if" "implement"
  "import" "in" "is" "let" "macro" "package" "public" "quote" "return"
  "static" "struct" "switch" "trait" "type" "var" "where" "while"
] @keyword

[
  ".." "..=" "^" "?" ".*"
] @operator

(boolean_literal) @constant.builtin
(number_literal) @number
(string_literal) @string
(byte_literal) @character
(shebang) @preproc
(doc_comment) @comment.documentation
(module_doc_comment) @comment.documentation
(line_comment) @comment
(block_comment) @comment
(attribute) @attribute

(function_declaration name: (identifier) @function)
(type_declaration name: (identifier) @type)
(trait_declaration name: (identifier) @type)
(associated_type_declaration name: (identifier) @type)
(field_declaration name: (identifier) @property)
(enum_variant name: (identifier) @constant)
(parameter name: (identifier) @variable.parameter)
(macro_declaration name: (identifier) @function.macro)
(macro_invocation macro: (identifier) @function.macro)
(call_expression function: (identifier) @function.call)
(leading_dot_expression member: (identifier) @constant)
(leading_dot_pattern variant: (identifier) @constant)
(capture_ref (identifier) @variable)
