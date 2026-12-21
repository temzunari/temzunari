// Package asm implements a zero-dependency Pure Go x86-64 assembler targeting
// Linux ELF64 relocatable objects (System V AMD64 psABI).
// It supports GNU/AT&T syntax by default as well as `.intel_syntax noprefix`.
package asm

import (
	"errors"
	"fmt"

	"github.com/temzunari/temzunari/internal/obj/elf64"
)

var (
	// ErrSyntax indicates a lexical or syntactic error in assembly source.
	ErrSyntax = errors.New("assembly syntax error")
	// ErrDirective indicates an unsupported or malformed assembler directive.
	ErrDirective = errors.New("assembly directive error")
	// ErrOperand indicates an invalid operand or operand combination.
	ErrOperand = errors.New("assembly operand error")
	// ErrEncode indicates an unsupported instruction or encoding constraint violation.
	ErrEncode = errors.New("assembly encoding error")
	// ErrUndefinedSymbol indicates a reference to an undefined local symbol or expression.
	ErrUndefinedSymbol = errors.New("undefined assembly symbol")
	// ErrDuplicateSymbol indicates multiple definitions of the same label in one object.
	ErrDuplicateSymbol = errors.New("duplicate assembly symbol")
	// ErrRelocation indicates an expression that cannot be represented as an ELF64 relocation.
	ErrRelocation = errors.New("assembly relocation error")
)

// Assemble parses and assembles x86-64 assembly source into an elf64.Object.
func Assemble(filename, src string) (*elf64.Object, error) {
	stmts, err := parseSource(filename, src)
	if err != nil {
		return nil, err
	}

	return assembleStatements(filename, stmts)
}

// AssembleELF64 assembles x86-64 assembly source directly into ELF64 relocatable object bytes.
func AssembleELF64(filename, src string) ([]byte, error) {
	stmts, err := parseSource(filename, src)
	if err != nil {
		return nil, err
	}

	unit, err := assembleUnit(filename, stmts)
	if err != nil {
		return nil, err
	}

	raw, err := emitELF64Unit(unit)
	if err != nil {
		return nil, fmt.Errorf("encode ELF64 object for %q: %w", filename, err)
	}

	return raw, nil
}

func parseSource(filename, src string) ([]statement, error) {
	tokens, err := tokenize(filename, src)
	if err != nil {
		return nil, err
	}

	expanded, err := preprocessTokens(filename, tokens)
	if err != nil {
		return nil, err
	}

	return parseStatements(filename, expanded)
}

func asmErr(sentinel error, filename string, line int, format string, args ...any) error {
	detail := fmt.Sprintf(format, args...)

	return fmt.Errorf("%w: %s:%d: %s", sentinel, filename, line, detail)
}
