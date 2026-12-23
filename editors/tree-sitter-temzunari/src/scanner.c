#include "tree_sitter/parser.h"
#include <stdbool.h>
#include <stdint.h>

enum TokenType {
  BLOCK_COMMENT,
  RAW_STRING_LITERAL,
  MULTILINE_STRING_LITERAL,
  STRING_CONTENT,
  ERROR_SENTINEL,
};

static inline void advance(TSLexer *lexer) {
  lexer->advance(lexer, false);
}

static inline void skip(TSLexer *lexer) {
  lexer->advance(lexer, true);
}

static inline bool is_whitespace(int32_t c) {
  return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\v' || c == '\f';
}

static bool scan_string_content(TSLexer *lexer) {
  bool has_content = false;
  while (!lexer->eof(lexer)) {
    int32_t c = lexer->lookahead;
    if (c == '"' || c == '\\' || c == '\n' || c == '\r') {
      break;
    }
    advance(lexer);
    has_content = true;
  }
  if (has_content) {
    lexer->result_symbol = STRING_CONTENT;
    return true;
  }
  return false;
}

static bool scan_block_comment(TSLexer *lexer) {
  if (lexer->lookahead != '/') {
    return false;
  }
  advance(lexer);
  if (lexer->lookahead != '*') {
    return false;
  }
  advance(lexer);

  uint32_t depth = 1;
  while (depth > 0 && !lexer->eof(lexer)) {
    if (lexer->lookahead == '/') {
      advance(lexer);
      if (lexer->lookahead == '*') {
        advance(lexer);
        depth++;
      }
    } else if (lexer->lookahead == '*') {
      advance(lexer);
      if (lexer->lookahead == '/') {
        advance(lexer);
        depth--;
      }
    } else {
      advance(lexer);
    }
  }

  if (depth == 0) {
    lexer->result_symbol = BLOCK_COMMENT;
    return true;
  }
  return false;
}

static bool scan_raw_string(TSLexer *lexer) {
  if (lexer->lookahead != 'r') {
    return false;
  }
  advance(lexer);

  uint32_t hashes = 0;
  while (lexer->lookahead == '#') {
    advance(lexer);
    hashes++;
  }
  if (lexer->lookahead != '"') {
    return false;
  }
  advance(lexer);

  while (!lexer->eof(lexer)) {
    if (lexer->lookahead != '"') {
      advance(lexer);
      continue;
    }
    advance(lexer);
    uint32_t matched = 0;
    while (matched < hashes && lexer->lookahead == '#') {
      advance(lexer);
      matched++;
    }
    if (matched == hashes) {
      lexer->result_symbol = RAW_STRING_LITERAL;
      return true;
    }
  }
  return false;
}

static bool scan_multiline_string(TSLexer *lexer) {
  if (lexer->lookahead != '"') {
    return false;
  }
  advance(lexer);
  if (lexer->lookahead != '"') {
    return false;
  }
  advance(lexer);
  if (lexer->lookahead != '"') {
    return false;
  }
  advance(lexer);

  while (!lexer->eof(lexer)) {
    if (lexer->lookahead == '"') {
      uint32_t quotes = 0;
      while (lexer->lookahead == '"') {
        advance(lexer);
        quotes++;
        if (quotes == 3) {
          lexer->result_symbol = MULTILINE_STRING_LITERAL;
          return true;
        }
      }
    } else {
      advance(lexer);
    }
  }
  return false;
}

void *tree_sitter_temzunari_external_scanner_create(void) {
  return NULL;
}

void tree_sitter_temzunari_external_scanner_destroy(void *payload) {
  (void)payload;
}

unsigned tree_sitter_temzunari_external_scanner_serialize(void *payload, char *buffer) {
  (void)payload;
  (void)buffer;
  return 0;
}

void tree_sitter_temzunari_external_scanner_deserialize(void *payload, const char *buffer, unsigned length) {
  (void)payload;
  (void)buffer;
  (void)length;
}

bool tree_sitter_temzunari_external_scanner_scan(
  void *payload,
  TSLexer *lexer,
  const bool *valid_symbols
) {
  (void)payload;

  // Inside a quoted string literal, scan raw content without skipping whitespace
  // or letting comment/shebang extras interfere.
  if (valid_symbols[STRING_CONTENT] && !valid_symbols[ERROR_SENTINEL]) {
    return scan_string_content(lexer);
  }

  while (is_whitespace(lexer->lookahead)) {
    skip(lexer);
  }

  if (valid_symbols[BLOCK_COMMENT] && lexer->lookahead == '/') {
    return scan_block_comment(lexer);
  }

  if (valid_symbols[RAW_STRING_LITERAL] && lexer->lookahead == 'r') {
    return scan_raw_string(lexer);
  }

  if (valid_symbols[MULTILINE_STRING_LITERAL] && lexer->lookahead == '"') {
    return scan_multiline_string(lexer);
  }

  return false;
}
