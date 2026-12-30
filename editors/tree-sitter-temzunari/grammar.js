// Tree-sitter grammar for the Temzunari v1.0.0 programming language.
// Matches packages/tmz_front/src/{token,lexer,parser}.tmznr.
// Covers Neovim, Zed, Helix, and GitHub syntax highlighting.

const PREC = {
  RANGE: 1,
  LOGICAL_OR: 2,
  LOGICAL_AND: 3,
  COMPARE: 4,
  BIT_OR: 5,
  BIT_XOR: 6,
  BIT_AND: 7,
  SHIFT: 8,
  ADD: 9,
  MUL: 10,
  PREFIX: 11,
  POSTFIX: 12,
  CALL: 13,
  FIELD: 14,
  LEADING_DOT: 15,
};

module.exports = grammar({
  name: 'temzunari',

  externals: $ => [
    $.block_comment,
    $.raw_string_literal,
    $.multiline_string_literal,
    $._string_content,
    $._error_sentinel,
  ],

  extras: $ => [
    /\s/,
    $.shebang,
    $.module_doc_comment,
    $.doc_comment,
    $.line_comment,
    $.block_comment,
  ],

  word: $ => $._ident,

  conflicts: $ => [
    [$.for_statement],
    [$.for_in_statement],
    [$.for_in_statement, $.for_statement, $._expression, $.labeled_block_expression],
    [$.switch_statement, $.switch_expression],
    [$._expression, $.path],
    [$.type_instantiation_expression, $.call_expression, $.binary_expression],
    [$.type_instantiation_expression, $.call_expression, $.unary_expression, $.binary_expression],
    [$.const_type_argument, $._expression],
    [$.associated_type_binding, $._expression],
    [$.tuple_type, $.tuple_expression],
    [$.macro_invocation, $.macro_block_invocation],
    [$.generic_type, $.named_type],
    [$.capturing_type],
    [$.while_let_statement, $.identifier],
    [$._if_condition, $.identifier],
    [$.path],
  ],

  rules: {
    source_file: $ => repeat($._item),

    // --- Comments & Shebang ---

    shebang: _ => token(prec(3, /#![^\n\r]*/)),
    module_doc_comment: _ => token(prec(3, /\/\/![^\n\r]*/)),
    doc_comment: _ => token(prec(2, /\/\/\/([^\/\n\r][^\n\r]*)?/)),
    line_comment: _ => token(choice(
      prec(3, /\/\/\/\/[^\n\r]*/),
      prec(1, /\/\/[^\n\r]*/),
    )),

    // --- Top-level Declarations ---

    _item: $ => choice(
      $.import_asm_declaration,
      $.import_declaration,
      $.function_declaration,
      $.type_declaration,
      $.trait_declaration,
      $.implement_declaration,
      $.const_declaration,
      $.var_declaration,
      $.macro_declaration,
      $.macro_call_declaration,
      $.static_if_declaration,
      $.static_switch_declaration,
      $.static_for_declaration,
    ),

    visibility: _ => choice('public', 'package'),

    attribute: $ => seq(
      '@',
      field('name', $.identifier),
      optional(seq(
        '(',
        optional(choice(
          prec.dynamic(1, seq(field('label', $.identifier), ':', field('argument', $._expression))),
          field('argument', $._expression),
        )),
        ')',
      )),
    ),

    import_declaration: $ => seq(
      repeat($.attribute),
      optional($.visibility),
      'import',
      field('path', $.path),
      optional(choice(
        seq('.', $.import_list),
        seq('as', field('alias', $.identifier)),
      )),
      ';',
    ),

    import_list: $ => seq('{', sepBy(',', $.import_item), '}'),

    import_item: $ => seq(
      field('name', $.identifier),
      optional(seq('as', field('alias', $.identifier))),
    ),

    import_asm_declaration: $ => seq(
      'import',
      'asm',
      field('path', $.string_literal),
      'as',
      field('alias', $.identifier),
      '{',
      repeat($.asm_item),
      '}',
    ),

    asm_item: $ => seq(
      choice(
        seq(
          'function',
          field('name', $.identifier),
          $.parameter_list,
          optional($.return_type),
        ),
        seq(
          choice('const', 'var'),
          field('name', $.identifier),
          ':',
          field('type', $._type),
        ),
      ),
      optional(seq('from', field('symbol', $.string_literal))),
      ';',
    ),

    function_declaration: $ => seq(
      repeat($.attribute),
      optional($.visibility),
      optional(choice(
        'const',
        seq('extern', optional(field('abi', $.string_literal))),
      )),
      'function',
      field('name', $.identifier),
      optional($.type_parameters),
      $.parameter_list,
      optional($.return_type),
      optional($.where_clause),
      choice(field('body', $.block), ';'),
    ),

    return_type: $ => seq(':', $._type),

    type_declaration: $ => seq(
      repeat($.attribute),
      optional($.visibility),
      'type',
      field('name', $.identifier),
      optional($.type_parameters),
      choice(
        seq(choice($.struct_type, $.enum_type), optional(';')),
        seq($._non_block_type, ';'),
      ),
    ),

    struct_type: $ => seq('struct', '{', repeat($.field_declaration), '}'),

    field_declaration: $ => seq(
      optional($.visibility),
      field('name', $.identifier),
      ':',
      field('type', $._type),
      optional(','),
    ),

    enum_type: $ => seq('enum', '{', repeat($.enum_variant), '}'),

    enum_variant: $ => seq(
      field('name', $.identifier),
      optional($.parameter_list),
      optional(','),
    ),

    trait_declaration: $ => seq(
      repeat($.attribute),
      optional($.visibility),
      'trait',
      field('name', $.identifier),
      optional($.type_parameters),
      optional(seq(':', $.trait_bound_list)),
      optional($.where_clause),
      '{',
      repeat(choice($.associated_type_declaration, $.function_declaration)),
      '}',
    ),

    associated_type_declaration: $ => seq(
      repeat($.attribute),
      'type',
      field('name', $.identifier),
      optional(seq('=', field('type', $._type))),
      ';',
    ),

    implement_declaration: $ => seq(
      repeat($.attribute),
      'implement',
      optional($.type_parameters),
      field('type', $._type),
      optional(seq('for', field('target', $._type))),
      optional($.where_clause),
      '{',
      repeat(choice($.associated_type_declaration, $.function_declaration)),
      '}',
    ),

    where_clause: $ => seq(
      'where',
      sepBy1(',', $.where_predicate),
    ),

    where_predicate: $ => seq(
      field('target', $.identifier),
      ':',
      $.trait_bound_list,
    ),

    trait_bound_list: $ => sepBy1Strict('+', $.trait_bound),

    trait_bound: $ => choice(
      $.function_type,
      $.named_type,
    ),

    macro_declaration: $ => seq(
      repeat($.attribute),
      optional($.visibility),
      'macro',
      field('name', $.identifier),
      optional($.type_parameters),
      $.macro_parameter_list,
      optional($.macro_binder_clause),
      optional($.macro_block_parameter),
      optional($.return_type),
      field('body', $.block),
    ),

    macro_parameter_list: $ => seq('(', sepBy(',', $.macro_parameter), ')'),

    macro_binder_clause: $ => seq('|', sepBy(',', $.macro_parameter), '|'),

    macro_block_parameter: $ => seq(
      $.macro_parameter,
      optional($.macro_binds_clause),
    ),

    macro_binds_clause: $ => seq(
      'binds',
      '(',
      sepBy(',', $.meta_var),
      ')',
    ),

    macro_parameter: $ => seq(
      optional('...'),
      field('name', $.meta_var),
      ':',
      field('kind', $.identifier),
      optional($.type_arguments),
    ),

    macro_call_declaration: $ => choice(
      seq($.macro_invocation, ';'),
      seq($.macro_block_invocation, optional(';')),
    ),

    static_if_declaration: $ => seq(
      repeat($.attribute),
      'static',
      'if',
      '(',
      field('condition', $._expression),
      ')',
      $.declaration_block,
      optional(seq('else', choice($.static_if_declaration, $.declaration_block))),
    ),

    static_switch_declaration: $ => seq(
      repeat($.attribute),
      'static',
      'switch',
      '(',
      field('value', $._expression),
      ')',
      '{',
      repeat(choice($.static_switch_case_decl, $.static_switch_default_decl)),
      '}',
    ),

    static_switch_case_decl: $ => seq(
      'case',
      sepBy1(',', $._pattern),
      ':',
      repeat($._item),
    ),

    static_switch_default_decl: $ => seq(
      'default',
      ':',
      repeat($._item),
    ),

    static_for_declaration: $ => seq(
      repeat($.attribute),
      'static',
      'for',
      '(',
      'const',
      field('variable', $.identifier),
      'in',
      field('iterable', $._expression),
      ')',
      $.declaration_block,
    ),

    declaration_block: $ => seq('{', repeat($._item), '}'),

    const_declaration: $ => seq(
      repeat($.attribute),
      optional($.visibility),
      'const',
      field('pattern', $._binding_target),
      optional(seq(':', field('type', $._type))),
      optional(seq('=', field('value', $._expression))),
      ';',
    ),

    var_declaration: $ => seq(
      repeat($.attribute),
      optional($.visibility),
      'var',
      field('pattern', $._binding_target),
      optional(seq(':', field('type', $._type))),
      optional(seq('=', field('value', $._expression))),
      ';',
    ),

    _binding_target: $ => choice(
      $.identifier,
      $.meta_var,
      $.tuple_pattern,
      $.slice_pattern,
    ),

    type_parameters: $ => seq('<', sepBy1(',', $.type_parameter), '>'),

    type_parameter: $ => choice(
      seq(
        'const',
        field('name', $.identifier),
        ':',
        field('type', $._type),
      ),
      seq(
        field('name', $.identifier),
        optional(seq(':', $.trait_bound_list)),
        optional(seq('=', field('default', $._type))),
      ),
    ),

    parameter_list: $ => seq(
      '(',
      optional(choice(
        seq($.variadic_parameter, optional(',')),
        seq(
          $.parameter,
          repeat(seq(',', $.parameter)),
          optional(seq(',', optional(seq($.variadic_parameter, optional(','))))),
        ),
      )),
      ')',
    ),

    variadic_parameter: _ => '...',

    parameter: $ => seq(
      optional('_'),
      field('name', $.identifier),
      ':',
      field('type', $._type),
    ),

    // --- Blocks & Statements ---

    block: $ => seq(
      '{',
      repeat($._statement),
      optional($._expression),
      '}',
    ),

    _statement: $ => choice(
      $.const_declaration,
      $.var_declaration,
      $.return_statement,
      $.break_statement,
      $.continue_statement,
      $.if_statement,
      $.while_let_statement,
      $.for_in_statement,
      $.for_statement,
      $.switch_statement,
      $.static_if_statement,
      $.static_switch_statement,
      $.static_for_statement,
      $.defer_statement,
      $.assignment_statement,
      $.inc_dec_statement,
      $.meta_var_statement,
      $.block,
      $.expression_statement,
    ),

    expression_statement: $ => choice(
      seq($._expression, ';'),
      prec(1, $.macro_block_invocation),
    ),

    assignment_statement: $ => seq(
      field('left', $._expression),
      field('operator', choice(
        '=', '+=', '-=', '*=', '/=', '%=', '<<=', '>>=', '&=', '|=', '^=',
      )),
      field('right', $._expression),
      ';',
    ),

    inc_dec_statement: $ => seq(
      field('operand', $._expression),
      field('operator', choice('++', '--')),
      ';',
    ),

    meta_var_statement: $ => prec(-1, seq(
      $.meta_var,
      optional(';'),
    )),

    return_statement: $ => seq('return', optional($._expression), ';'),

    break_statement: $ => seq(
      'break',
      optional(choice(
        seq(':', field('label', $.identifier), optional(field('value', $._expression))),
        field('value', $._expression),
      )),
      ';',
    ),

    continue_statement: $ => seq(
      'continue',
      optional(seq(optional(':'), field('label', $.identifier))),
      ';',
    ),

    if_statement: $ => prec.right(1, seq(
      'if',
      $._if_condition,
      field('consequence', $.block),
      optional($.else_clause),
    )),

    _if_condition: $ => choice(
      seq('let', field('pattern', $._pattern), '=', field('value', $._expression)),
      seq('(', 'let', field('pattern', $._pattern), '=', field('value', $._expression), ')'),
      seq('(', field('condition', $._expression), ')'),
    ),

    else_clause: $ => prec(1, seq(
      'else',
      choice($.if_statement, $.block),
    )),

    while_let_statement: $ => seq(
      optional(seq(field('label', $.identifier), ':')),
      'while',
      choice(
        seq('let', field('pattern', $._pattern), '=', field('value', $._expression)),
        seq('(', 'let', field('pattern', $._pattern), '=', field('value', $._expression), ')'),
      ),
      field('body', $.block),
    ),

    for_in_statement: $ => seq(
      optional(seq(field('label', $.identifier), ':')),
      'for',
      '(',
      optional('const'),
      field('variable', $.identifier),
      'in',
      field('iterable', $._expression),
      ')',
      field('body', $.block),
    ),

    for_statement: $ => seq(
      optional(seq(field('label', $.identifier), ':')),
      'for',
      optional(seq(
        '(',
        optional(choice(
          field('condition', $._expression),
          seq(
            optional(field('init', $.for_init)),
            ';',
            optional(field('condition', $._expression)),
            ';',
            optional(field('post', $.for_post)),
          ),
        )),
        ')',
      )),
      field('body', $.block),
    ),

    for_init: $ => choice(
      seq(
        choice('var', 'const'),
        field('pattern', $._binding_target),
        optional(seq(':', field('type', $._type))),
        optional(seq('=', field('value', $._expression))),
      ),
      seq(
        field('left', $._expression),
        field('operator', choice(
          '=', '+=', '-=', '*=', '/=', '%=', '<<=', '>>=', '&=', '|=', '^=',
        )),
        field('right', $._expression),
      ),
      seq(
        field('operand', $._expression),
        field('operator', choice('++', '--')),
      ),
      $._expression,
    ),

    for_post: $ => choice(
      seq(
        field('left', $._expression),
        field('operator', choice(
          '=', '+=', '-=', '*=', '/=', '%=', '<<=', '>>=', '&=', '|=', '^=',
        )),
        field('right', $._expression),
      ),
      seq(
        field('operand', $._expression),
        field('operator', choice('++', '--')),
      ),
      $._expression,
    ),

    switch_statement: $ => prec.dynamic(2, seq(
      'switch',
      '(',
      field('value', $._expression),
      ')',
      '{',
      repeat(choice($.switch_case_clause, $.switch_default_clause)),
      '}',
    )),

    switch_case_clause: $ => seq(
      'case',
      sepBy1(',', $._pattern),
      optional(seq('if', field('guard', $._expression))),
      ':',
      repeat($._statement),
    ),

    switch_default_clause: $ => seq(
      'default',
      ':',
      repeat($._statement),
    ),

    static_if_statement: $ => seq(
      'static',
      'if',
      '(',
      field('condition', $._expression),
      ')',
      field('consequence', $.block),
      optional(seq('else', choice($.static_if_statement, $.block))),
    ),

    static_switch_statement: $ => seq(
      'static',
      'switch',
      '(',
      field('value', $._expression),
      ')',
      '{',
      repeat(choice($.switch_case_clause, $.switch_default_clause)),
      '}',
    ),

    static_for_statement: $ => seq(
      'static',
      'for',
      '(',
      'const',
      field('variable', $.identifier),
      'in',
      field('iterable', $._expression),
      ')',
      field('body', $.block),
    ),

    defer_statement: $ => seq(
      choice('defer', 'errdefer'),
      $._statement,
    ),

    // --- Types ---

    _type: $ => choice(
      $.capturing_type,
      $._base_type,
    ),

    _non_block_type: $ => choice(
      $.capturing_type,
      $._non_block_base_type,
    ),

    capturing_type: $ => prec(1, seq(
      $._base_type,
      '^',
      optional($.capture_set),
    )),

    capture_set: $ => seq(
      '{',
      sepBy(',', $.capture_ref),
      '}',
    ),

    capture_ref: $ => seq(
      field('name', $.identifier),
      optional('*'),
    ),

    _base_type: $ => choice(
      $.struct_type,
      $.enum_type,
      $._non_block_base_type,
    ),

    _non_block_base_type: $ => choice(
      $.named_type,
      $.pointer_type,
      $.multi_pointer_type,
      $.slice_type,
      $.array_type,
      $.tuple_type,
      $.parenthesized_type,
      $.function_type,
      $.dyn_trait_type,
    ),

    named_type: $ => prec(2, seq(
      $.path,
      optional($.type_arguments),
    )),

    // Kept for query compatibility when a named type has type arguments
    generic_type: $ => prec(3, seq(
      $.path,
      $.type_arguments,
    )),

    type_arguments: $ => seq(
      '<',
      sepBy1(',', $._type_argument),
      '>',
    ),

    _type_argument: $ => choice(
      $.associated_type_binding,
      $.const_type_argument,
      $._type,
    ),

    associated_type_binding: $ => seq(
      field('name', $.identifier),
      '=',
      field('type', $._type),
    ),

    const_type_argument: $ => choice(
      $.integer_literal,
      seq('-', $.integer_literal),
      $.byte_literal,
      $.boolean_literal,
    ),

    pointer_type: $ => prec.right(seq('*', optional('const'), $._base_type)),
    multi_pointer_type: $ => prec.right(seq('[', '*', ']', optional('const'), $._base_type)),
    slice_type: $ => prec.right(seq('[', ']', optional('const'), $._base_type)),
    array_type: $ => prec.right(seq('[', field('length', $._expression), ']', field('element', $._base_type))),
    tuple_type: $ => seq('(', optional(seq($._type, ',', sepBy(',', $._type))), ')'),
    parenthesized_type: $ => seq('(', $._type, ')'),
    function_type: $ => seq('function', $.parameter_list, optional($.return_type)),
    dyn_trait_type: $ => seq('dyn', $.named_type),

    // --- Patterns ---

    _pattern: $ => choice(
      $.wildcard_pattern,
      $.leading_dot_pattern,
      $.slice_pattern,
      $.tuple_pattern,
      $.range_pattern,
      $.generic_variant_pattern,
      $.variant_pattern,
      $.path,
      $.negative_literal,
      $.integer_literal,
      $.float_literal,
      $.string_literal,
      $.raw_string_literal,
      $.multiline_string_literal,
      $.byte_literal,
      $.boolean_literal,
    ),

    wildcard_pattern: _ => '_',

    negative_literal: $ => seq('-', choice($.integer_literal, $.float_literal)),

    leading_dot_pattern: $ => prec.right(seq(
      '.',
      field('variant', $.identifier),
      optional($.pattern_arguments),
    )),

    generic_variant_pattern: $ => prec.right(3, seq(
      $.path,
      $.type_arguments,
      optional(seq('.', field('variant', $.identifier))),
      optional($.pattern_arguments),
    )),

    variant_pattern: $ => prec(2, seq(
      $.path,
      $.pattern_arguments,
    )),

    pattern_arguments: $ => seq(
      '(',
      sepBy(',', choice(
        $.rest_pattern,
        $.pattern_argument,
      )),
      ')',
    ),

    rest_pattern: $ => seq('..', optional($.identifier)),

    pattern_argument: $ => seq(
      optional(seq(field('label', $.identifier), ':')),
      $._pattern,
    ),

    tuple_pattern: $ => seq(
      '(',
      sepBy(',', $._pattern),
      ')',
    ),

    slice_pattern: $ => seq(
      '[',
      sepBy(',', choice($.rest_pattern, $._pattern)),
      ']',
    ),

    range_pattern: $ => prec(PREC.COMPARE + 1, seq(
      $._range_pattern_bound,
      field('operator', choice('..', '..=')),
      $._range_pattern_bound,
    )),

    _range_pattern_bound: $ => prec(1, choice(
      $.negative_literal,
      $.integer_literal,
      $.byte_literal,
    )),

    // --- Expressions ---

    _expression: $ => choice(
      $.identifier,
      alias('macro', $.identifier),
      $.meta_var,
      $.integer_literal,
      $.float_literal,
      $.string_literal,
      $.raw_string_literal,
      $.multiline_string_literal,
      $.byte_literal,
      $.boolean_literal,
      $.leading_dot_expression,
      $.tuple_expression,
      $.parenthesized_expression,
      $.array_literal,
      $.function_literal,
      $.matches_expression,
      $.if_expression,
      $.switch_expression,
      $.block_expression,
      $.labeled_block_expression,
      $.loop_expression,
      $.quote_expression,
      $.macro_invocation,
      $.macro_block_invocation,
      $.call_expression,
      $.field_expression,
      $.index_expression,
      $.slice_expression,
      $.try_expression,
      $.deref_expression,
      $.unary_expression,
      $.binary_expression,
      $.is_expression,
      $.range_expression,
    ),

    meta_var: $ => seq('$', field('name', $.identifier)),

    leading_dot_expression: $ => prec(PREC.LEADING_DOT, seq(
      '.',
      field('member', $.identifier),
    )),

    tuple_expression: $ => seq(
      '(',
      optional(seq($._expression, ',', sepBy(',', $._expression))),
      ')',
    ),

    parenthesized_expression: $ => seq('(', $._expression, ')'),

    array_literal: $ => seq(
      field('type', $.array_type),
      '{',
      sepBy(',', $._expression),
      '}',
    ),

    function_literal: $ => seq(
      'function',
      optional($.capture_list),
      $.parameter_list,
      optional($.return_type),
      field('body', $.block),
    ),

    capture_list: $ => seq('[', sepBy(',', $.capture_item), ']'),

    capture_item: $ => seq(
      optional('&'),
      field('name', $.identifier),
    ),

    matches_expression: $ => prec(PREC.CALL, seq(
      'matches',
      '!',
      '(',
      field('value', $._expression),
      ',',
      field('pattern', $._pattern),
      optional(seq('if', field('guard', $._expression))),
      ')',
    )),

    if_expression: $ => prec.right(seq(
      'if',
      $._if_condition,
      field('consequence', $.block),
      optional(seq('else', choice($.if_expression, $.block))),
    )),

    switch_expression: $ => seq(
      'switch',
      '(',
      field('value', $._expression),
      ')',
      '{',
      repeat(choice($.switch_expr_case_clause, $.switch_expr_default_clause)),
      '}',
    ),

    switch_expr_case_clause: $ => seq(
      'case',
      sepBy1(',', $._pattern),
      optional(seq('if', field('guard', $._expression))),
      ':',
      field('value', $._expression),
      optional(','),
    ),

    switch_expr_default_clause: $ => seq(
      'default',
      ':',
      field('value', $._expression),
      optional(','),
    ),

    block_expression: $ => prec(-1, $.block),

    labeled_block_expression: $ => seq(
      field('label', $.identifier),
      ':',
      $.block,
    ),

    loop_expression: $ => prec(-1, choice(
      $.for_statement,
      $.for_in_statement,
    )),

    quote_expression: $ => choice(
      seq('quote', 'expr', '{', optional($._expression), '}'),
      seq('quote', 'decl', $.declaration_block),
      seq('quote', optional('stmt'), $.block),
    ),

    argument_list: $ => seq('(', sepBy(',', $.call_argument), ')'),

    call_argument: $ => choice(
      prec.dynamic(1, seq(field('label', $.identifier), ':', field('value', $._expression))),
      field('value', $._expression),
    ),

    macro_arg_binder: $ => seq(
      '|',
      sepBy(',', $.identifier),
      '|',
    ),

    macro_invocation: $ => prec(PREC.POSTFIX, seq(
      field('macro', $.path),
      '!',
      $.argument_list,
    )),

    macro_block_invocation: $ => prec(PREC.POSTFIX, seq(
      field('macro', $.path),
      '!',
      $.argument_list,
      optional($.macro_arg_binder),
      field('body', $.block),
    )),

    type_instantiation_expression: $ => prec(PREC.CALL, seq(
      field('type', $._expression),
      $.type_arguments,
    )),

    call_expression: $ => prec(PREC.CALL, seq(
      field('function', $._expression),
      optional($.type_arguments),
      $.argument_list,
    )),

    field_expression: $ => prec(PREC.FIELD, seq(
      field('value', choice($._expression, $.type_instantiation_expression)),
      '.',
      field('field', choice($.identifier, $.integer_literal)),
    )),

    index_expression: $ => prec(PREC.POSTFIX, seq(
      field('value', $._expression),
      '[',
      field('index', $._expression),
      ']',
    )),

    slice_expression: $ => prec(PREC.POSTFIX, seq(
      field('value', $._expression),
      '[',
      optional(field('start', $._expression)),
      ':',
      optional(field('end', $._expression)),
      ']',
    )),

    try_expression: $ => prec(PREC.POSTFIX, seq($._expression, '?')),
    deref_expression: $ => prec(PREC.POSTFIX, seq($._expression, '.*')),

    unary_expression: $ => prec.right(PREC.PREFIX, seq(
      field('operator', choice('+', '-', '!', '&', '~')),
      field('operand', $._expression),
    )),

    is_expression: $ => prec.left(PREC.COMPARE, seq(
      field('value', $._expression),
      'is',
      field('pattern', $._pattern),
    )),

    range_expression: $ => prec.left(PREC.RANGE, seq(
      field('start', $._expression),
      field('operator', choice('..', '..=')),
      field('end', $._expression),
    )),

    binary_expression: $ => {
      const table = [
        [PREC.LOGICAL_OR, '||'],
        [PREC.LOGICAL_AND, '&&'],
        [PREC.COMPARE, choice('==', '!=', '<', '<=', '>', '>=')],
        [PREC.BIT_OR, '|'],
        [PREC.BIT_XOR, '^'],
        [PREC.BIT_AND, '&'],
        [PREC.SHIFT, choice('<<', '>>')],
        [PREC.ADD, choice('+', '-')],
        [PREC.MUL, choice('*', '/', '%')],
      ];

      return choice(...table.map(([precedence, operator]) =>
        prec.left(precedence, seq(
          field('left', $._expression),
          field('operator', operator),
          field('right', $._expression),
        )),
      ));
    },

    // --- Identifiers & Literals ---

    path: $ => sepBy1Strict('.', choice($.identifier, 'macro')),

    _ident: _ => /[A-Za-z_][A-Za-z0-9_]*/,

    identifier: $ => choice(
      $._ident,
      'asm',
      'from',
      'binds',
      'let',
      'while',
      'is',
      'matches',
      'expr',
      'stmt',
      'decl',
    ),

    integer_literal: _ => token(choice(
      /0[xX][0-9a-fA-F_]+(i8|i16|i32|i64|isize|u8|u16|u32|u64|usize)?/,
      /0[bB][01_]+(i8|i16|i32|i64|isize|u8|u16|u32|u64|usize)?/,
      /0[oO][0-7_]+(i8|i16|i32|i64|isize|u8|u16|u32|u64|usize)?/,
      /[0-9][0-9_]*(i8|i16|i32|i64|isize|u8|u16|u32|u64|usize)?/,
    )),

    float_literal: _ => token(choice(
      /[0-9][0-9_]*\.[0-9][0-9_]*([eE][+-]?[0-9][0-9_]*)?(f32|f64)?/,
      /[0-9][0-9_]*[eE][+-]?[0-9][0-9_]*(f32|f64)?/,
      /[0-9][0-9_]*(f32|f64)/,
    )),

    string_literal: $ => seq(
      '"',
      repeat(choice(
        $.escape_sequence,
        $._string_content,
      )),
      token.immediate('"'),
    ),

    byte_literal: $ => seq(
      '\'',
      repeat(choice(
        $.escape_sequence,
        token.immediate(prec(1, /[^'\\\n\r]+/)),
      )),
      token.immediate('\''),
    ),

    escape_sequence: _ => token.immediate(seq(
      '\\',
      choice(
        /[nrt0\\"']/,
        /x[0-9a-fA-F]{2}/,
        /[^\n\r]/,
      ),
    )),

    boolean_literal: _ => choice('true', 'false'),
  },
});

function sepBy1(sep, rule) {
  return seq(rule, repeat(seq(sep, rule)), optional(sep));
}

function sepBy(sep, rule) {
  return optional(sepBy1(sep, rule));
}

function sepBy1Strict(sep, rule) {
  return seq(rule, repeat(seq(sep, rule)));
}
