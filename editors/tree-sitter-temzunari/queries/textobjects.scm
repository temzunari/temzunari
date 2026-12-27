; Tree-sitter textobject queries for Temzunari (Neovim nvim-treesitter-textobjects / Helix)
; Node types verified against editors/tree-sitter-temzunari/grammar.js.

(function_declaration
  body: (block) @function.inner) @function.outer

(function_literal
  body: (block) @function.inner) @function.outer

(macro_declaration
  body: (block) @function.inner) @function.outer

(type_declaration
  body: (struct_type) @class.inner) @class.outer

(type_declaration
  body: (enum_type) @class.inner) @class.outer

(trait_declaration
  body: (declaration_block) @class.inner) @class.outer

(implement_declaration
  body: (declaration_block) @class.inner) @class.outer

(block) @block.outer

(if_statement) @conditional.outer
(switch_statement) @conditional.outer

(for_statement) @loop.outer
(for_in_statement) @loop.outer
(while_let_statement) @loop.outer

(parameter) @parameter.outer
(call_argument) @parameter.outer

(line_comment) @comment.outer
(block_comment) @comment.outer
(doc_comment) @comment.outer
