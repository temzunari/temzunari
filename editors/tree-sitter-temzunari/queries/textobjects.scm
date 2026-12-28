; Tree-sitter textobject queries for Temzunari (Neovim nvim-treesitter-textobjects / Helix)
; Node types verified against editors/tree-sitter-temzunari/grammar.js.

(function_declaration
  body: (block) @function.inner) @function.outer

(function_literal
  body: (block) @function.inner) @function.outer

(macro_declaration
  body: (block) @function.inner) @function.outer

(type_declaration
  (struct_type) @class.inner) @class.outer

(type_declaration
  (enum_type) @class.inner) @class.outer

(trait_declaration) @class.outer

(implement_declaration) @class.outer

(block) @block.outer

(if_statement
  consequence: (block) @conditional.inner) @conditional.outer
(switch_statement) @conditional.outer

(for_statement
  body: (block) @loop.inner) @loop.outer
(for_in_statement
  body: (block) @loop.inner) @loop.outer
(while_let_statement
  body: (block) @loop.inner) @loop.outer

(parameter) @parameter.outer
(call_argument
  value: (_) @parameter.inner) @parameter.outer

(line_comment) @comment.outer
(block_comment) @comment.outer
(doc_comment) @comment.outer
