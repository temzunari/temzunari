// Tree-sitter grammar for the Temzunari programming language.
// Covers Neovim, Zed, Helix, and GitHub syntax highlighting.
module.exports = grammar({
  name: 'temzunari',

  extras: $ => [
    /\s/,
    $.shebang,
    $.doc_comment,
    $.module_doc_comment,
    $.line_comment,
    $.block_comment,
  ],

  word: $ => $.identifier,

  conflicts: $ => [
    [$.tuple_type, $.parenthesized_type],
    [$.tuple_expression, $.parenthesized_expression],
    [$.tuple_pattern, $._pattern],
    [$.leading_dot_expression, $.leading_dot_pattern],
    [$.block, $.labeled_block_expression],
  ],

  rules: {
    source_file: $ => repeat($._item),

    shebang: _ => token(prec(2, /#![^\n]*/)),
    module_doc_comment: _ => token(prec(2, /\/\/![^\n]*/)),
    doc_comment: _ => token(prec(2, /\/\/\/[^\/\n][^\n]*/)),
    line_comment: _ => token(/\/\/[^\n]*/),
    block_comment: _ => token(/\/\*[^*]*\*+([^/*][^*]*\*+)*\//),

    _item: $ => choice(
      $.import_declaration,
      $.function_declaration,
      $.type_declaration,
      $.trait_declaration,
      $.implement_declaration,
      $.const_declaration,
      $.var_declaration,
      $.macro_declaration,
      $.static_if_declaration,
      $.static_switch_declaration,
      $.static_for_declaration,
    ),

    visibility: _ => choice('public', 'package'),

    attribute: $ => seq(
      '@',
      field('name', $.identifier),
      optional(seq('(', optional($._expression), ')')),
    ),

    import_declaration: $ => seq(
      optional($.visibility),
      'import',
      $.path,
      optional(choice(
        seq('.', '{', sepBy1(',', $.import_item), '}'),
        seq('as', field('alias', $.identifier)),
      )),
      ';',
    ),

    import_item: $ => seq(
      field('name', $.identifier),
      optional(seq('as', field('alias', $.identifier))),
    ),

    function_declaration: $ => seq(
      repeat($.attribute),
      optional($.visibility),
      optional('const'),
      optional(seq('extern', $.string_literal)),
      'function',
      field('name', $.identifier),
      optional($.type_parameters),
      $.parameter_list,
      optional(seq(':', $._type)),
      optional($.where_clause),
      choice($.block, ';'),
    ),

    type_declaration: $ => seq(
      repeat($.attribute),
      optional($.visibility),
      'type',
      field('name', $.identifier),
      optional($.type_parameters),
      choice($.struct_type, $.enum_type, $._type),
    ),

    struct_type: $ => seq('struct', '{', repeat($.field_declaration), '}'),
    field_declaration: $ => seq(
      optional($.visibility),
      field('name', $.identifier),
      ':',
      $._type,
      optional(','),
    ),

    enum_type: $ => seq('enum', '{', repeat($.enum_variant), '}'),
    enum_variant: $ => seq(
      field('name', $.identifier),
      optional(seq('(', sepBy(',', $.parameter), ')')),
      optional(','),
    ),

    trait_declaration: $ => seq(
      repeat($.attribute),
      optional($.visibility),
      'trait',
      field('name', $.identifier),
      optional($.type_parameters),
      optional(seq(':', sepBy1('+', $._type))),
      optional($.where_clause),
      '{',
      repeat(choice($.associated_type_declaration, $.function_declaration)),
      '}',
    ),

    associated_type_declaration: $ => seq(
      'type',
      field('name', $.identifier),
      optional(seq('=', $._type)),
      ';',
    ),

    implement_declaration: $ => seq(
      repeat($.attribute),
      'implement',
      optional($.type_parameters),
      $._type,
      optional(seq('for', $._type)),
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
      $.identifier,
      ':',
      sepBy1('+', $._type),
    ),

    macro_declaration: $ => seq(
      repeat($.attribute),
      optional($.visibility),
      'macro',
      field('name', $.identifier),
      optional($.type_parameters),
      $.parameter_list,
      optional(seq(':', $._type)),
      $.block,
    ),

    static_if_declaration: $ => seq(
      'static',
      'if',
      '(',
      $._expression,
      ')',
      '{',
      repeat($._item),
      '}',
      optional(seq('else', choice($.static_if_declaration, seq('{', repeat($._item), '}')))),
    ),

    static_switch_declaration: $ => seq(
      'static',
      'switch',
      '(',
      $._expression,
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
      'static',
      'for',
      '(',
      'const',
      $.identifier,
      'in',
      $._expression,
      ')',
      '{',
      repeat($._item),
      '}',
    ),

    const_declaration: $ => seq(
      repeat($.attribute),
      optional($.visibility),
      'const',
      choice($.identifier, $.tuple_pattern),
      optional(seq(':', $._type)),
      '=',
      $._expression,
      ';',
    ),

    var_declaration: $ => seq(
      repeat($.attribute),
      optional($.visibility),
      'var',
      choice($.identifier, $.tuple_pattern),
      optional(seq(':', $._type)),
      optional(seq('=', $._expression)),
      ';',
    ),

    type_parameters: $ => seq('<', sepBy1(',', $.type_parameter), '>'),
    type_parameter: $ => seq(
      optional('const'),
      $.identifier,
      optional(seq(':', $._type)),
      optional(seq('=', $._type)),
    ),

    parameter_list: $ => seq('(', sepBy(',', $.parameter), ')'),
    parameter: $ => seq(
      optional('_'),
      field('name', $.identifier),
      ':',
      $._type,
    ),

    block: $ => seq('{', repeat($._statement), '}'),

    _statement: $ => choice(
      $.const_declaration,
      $.var_declaration,
      $.return_statement,
      $.break_statement,
      $.continue_statement,
      $.if_statement,
      $.if_let_statement,
      $.while_let_statement,
      $.for_in_statement,
      $.for_statement,
      $.switch_statement,
      $.static_if_statement,
      $.static_switch_statement,
      $.static_for_statement,
      $.defer_statement,
      $.block,
      seq($._expression, ';'),
    ),

    return_statement: $ => seq('return', optional($._expression), ';'),

    break_statement: $ => seq(
      'break',
      optional(seq(':', $.identifier)),
      optional($._expression),
      ';',
    ),

    continue_statement: $ => seq(
      'continue',
      optional(seq(':', $.identifier)),
      ';',
    ),

    if_statement: $ => seq(
      'if',
      '(',
      $._expression,
      ')',
      $.block,
      optional(seq('else', choice($.if_statement, $.if_let_statement, $.block))),
    ),

    if_let_statement: $ => seq(
      'if',
      choice(
        seq('let', $._pattern, '=', $._expression),
        seq('(', 'let', $._pattern, '=', $._expression, ')'),
      ),
      $.block,
      optional(seq('else', choice($.if_statement, $.if_let_statement, $.block))),
    ),

    while_let_statement: $ => seq(
      optional(seq($.identifier, ':')),
      'while',
      choice(
        seq('let', $._pattern, '=', $._expression),
        seq('(', 'let', $._pattern, '=', $._expression, ')'),
      ),
      $.block,
    ),

    for_in_statement: $ => seq(
      optional(seq($.identifier, ':')),
      'for',
      '(',
      choice('const', 'var'),
      $.identifier,
      'in',
      $._expression,
      ')',
      $.block,
    ),

    for_statement: $ => seq(
      optional(seq($.identifier, ':')),
      'for',
      optional(seq('(', optional($._expression), ')')),
      $.block,
    ),

    switch_statement: $ => seq(
      'switch',
      '(',
      $._expression,
      ')',
      '{',
      repeat(choice($.case_clause, $.default_clause)),
      '}',
    ),

    case_clause: $ => seq(
      'case',
      sepBy1(',', $._pattern),
      optional(seq('if', $._expression)),
      ':',
      choice($.block, repeat1($._statement), seq($._expression, optional(','))),
    ),

    default_clause: $ => seq(
      'default',
      ':',
      choice($.block, repeat1($._statement), seq($._expression, optional(','))),
    ),

    static_if_statement: $ => seq(
      'static',
      'if',
      '(',
      $._expression,
      ')',
      $.block,
      optional(seq('else', choice($.static_if_statement, $.block))),
    ),

    static_switch_statement: $ => seq(
      'static',
      'switch',
      '(',
      $._expression,
      ')',
      '{',
      repeat(choice($.case_clause, $.default_clause)),
      '}',
    ),

    static_for_statement: $ => seq(
      'static',
      'for',
      '(',
      'const',
      $.identifier,
      'in',
      $._expression,
      ')',
      $.block,
    ),

    defer_statement: $ => seq(choice('defer', 'errdefer'), choice($.block, seq($._expression, ';'))),

    _type: $ => choice(
      $.capturing_type,
      $._base_type,
    ),

    capturing_type: $ => prec.left(1, seq(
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
      $.identifier,
      optional('*'),
    ),

    _base_type: $ => choice(
      $.generic_type,
      $.path,
      $.pointer_type,
      $.slice_type,
      $.array_type,
      $.tuple_type,
      $.parenthesized_type,
      $.function_type,
      $.dyn_trait_type,
    ),

    generic_type: $ => prec(2, seq($.path, '<', sepBy1(',', $._type), '>')),
    pointer_type: $ => prec.right(seq(choice('*', '[*]'), optional('const'), $._type)),
    slice_type: $ => prec.right(seq('[', ']', optional('const'), $._type)),
    array_type: $ => prec.right(seq('[', $._expression, ']', $._type)),
    tuple_type: $ => seq('(', optional(seq($._type, ',', sepBy(',', $._type))), ')'),
    parenthesized_type: $ => seq('(', $._type, ')'),
    function_type: $ => seq('function', $.parameter_list, optional(seq(':', $._type))),
    dyn_trait_type: $ => seq('dyn', choice($.generic_type, $.path)),

    _pattern: $ => choice(
      $.wildcard_pattern,
      $.leading_dot_pattern,
      $.tuple_pattern,
      $.range_pattern,
      $.variant_pattern,
      $.identifier,
      $.number_literal,
      $.string_literal,
      $.boolean_literal,
    ),

    wildcard_pattern: _ => '_',

    leading_dot_pattern: $ => seq(
      '.',
      field('variant', $.identifier),
      optional(seq('(', sepBy(',', $.pattern_argument), ')')),
    ),

    variant_pattern: $ => prec(2, seq(
      $.path,
      '(',
      sepBy(',', $.pattern_argument),
      ')',
    )),

    pattern_argument: $ => seq(
      optional(seq($.identifier, ':')),
      $._pattern,
    ),

    tuple_pattern: $ => seq(
      '(',
      sepBy1(',', $._pattern),
      ')',
    ),

    range_pattern: $ => prec.left(4, seq(
      choice($.number_literal, $.identifier),
      choice('..', '..='),
      choice($.number_literal, $.identifier),
    )),

    _expression: $ => choice(
      $.identifier,
      $.number_literal,
      $.string_literal,
      $.byte_literal,
      $.boolean_literal,
      $.leading_dot_expression,
      $.tuple_expression,
      $.parenthesized_expression,
      $.range_expression,
      $.is_expression,
      $.if_expression,
      $.switch_expression,
      $.labeled_block_expression,
      $.quote_expression,
      $.macro_invocation,
      $.call_expression,
      $.field_expression,
      $.index_expression,
      $.try_expression,
      $.deref_expression,
      $.unary_expression,
      $.binary_expression,
    ),

    leading_dot_expression: $ => prec(12, seq(
      '.',
      field('member', $.identifier),
      optional(seq('(', sepBy(',', $.call_argument), ')')),
    )),

    tuple_expression: $ => seq(
      '(',
      optional(seq($._expression, ',', sepBy(',', $._expression))),
      ')',
    ),

    parenthesized_expression: $ => seq('(', $._expression, ')'),

    range_expression: $ => prec.left(4, seq(
      $._expression,
      choice('..', '..='),
      $._expression,
    )),

    is_expression: $ => prec.left(4, seq(
      $._expression,
      'is',
      $._pattern,
    )),

    if_expression: $ => prec.right(1, seq(
      'if',
      choice(
        seq('(', $._expression, ')'),
        seq('let', $._pattern, '=', $._expression),
      ),
      $.block,
      'else',
      choice($.if_expression, $.block),
    )),

    switch_expression: $ => seq(
      'switch',
      '(',
      $._expression,
      ')',
      '{',
      repeat(choice($.case_clause, $.default_clause)),
      '}',
    ),

    labeled_block_expression: $ => seq(
      field('label', $.identifier),
      ':',
      $.block,
    ),

    quote_expression: $ => seq(
      'quote',
      optional(choice('expr', 'stmt', 'decl')),
      $.block,
    ),

    macro_invocation: $ => prec(11, seq(
      field('macro', choice($.path, $.identifier)),
      '!',
      '(',
      sepBy(',', $.call_argument),
      ')',
    )),

    call_argument: $ => seq(
      optional(seq($.identifier, ':')),
      $._expression,
    ),

    call_expression: $ => prec(10, seq(
      field('function', $._expression),
      optional(seq('<', sepBy1(',', $._type), '>')),
      '(',
      sepBy(',', $.call_argument),
      ')',
    )),

    field_expression: $ => prec(11, seq(
      $._expression,
      '.',
      choice($.identifier, $.number_literal),
    )),

    index_expression: $ => prec(11, seq(
      $._expression,
      '[',
      optional($._expression),
      optional(seq(':', optional($._expression))),
      ']',
    )),

    try_expression: $ => prec(11, seq($._expression, '?')),
    deref_expression: $ => prec(11, seq($._expression, '.*')),

    unary_expression: $ => prec.right(9, seq(
      choice('-', '!', '&', '~'),
      $._expression,
    )),

    binary_expression: $ => prec.left(5, seq(
      $._expression,
      choice(
        '+', '-', '*', '/', '%',
        '==', '!=', '<', '<=', '>', '>=',
        '&&', '||',
        '&', '|', '^', '<<', '>>',
        '=', '+=', '-=', '*=', '/=',
      ),
      $._expression,
    )),

    path: $ => sepBy1('.', $.identifier),
    identifier: _ => /[A-Za-z_][A-Za-z0-9_]*/,
    number_literal: _ => /\d[0-9a-fA-FxXbBoO_.]*[iIuUfF]?[0-9a-zA-Z]*/,
    string_literal: _ => /"([^"\\]|\\.)*"/,
    byte_literal: _ => /'([^'\\]|\\.)*'/,
    boolean_literal: _ => choice('true', 'false'),
  },
});

function sepBy1(sep, rule) {
  return seq(rule, repeat(seq(sep, rule)), optional(sep));
}

function sepBy(sep, rule) {
  return optional(sepBy1(sep, rule));
}
