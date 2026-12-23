; Tree-sitter indents queries for Temzunari

[
  (block)
  (declaration_block)
  (struct_type)
  (enum_type)
  (trait_declaration)
  (implement_declaration)
  (import_asm_declaration)
  (import_list)
  (switch_statement)
  (switch_expression)
  (static_switch_declaration)
  (static_switch_statement)
  (array_literal)
  (parameter_list)
  (argument_list)
  (tuple_expression)
  (tuple_type)
] @indent.begin

[
  "}"
  ")"
  "]"
] @indent.end

[
  "}"
  ")"
  "]"
  (else_clause)
  (switch_case_clause)
  (switch_default_clause)
  (switch_expr_case_clause)
  (switch_expr_default_clause)
  (static_switch_case_decl)
  (static_switch_default_decl)
] @indent.branch

[
  (line_comment)
  (doc_comment)
  (module_doc_comment)
  (block_comment)
  (multiline_string_literal)
  (raw_string_literal)
] @indent.ignore
