package ast

import "github.com/temzunari/temzunari/internal/lexer"

const (
	invalidName = "INVALID"

	bitWidth8  = 8
	bitWidth16 = 16
	bitWidth32 = 32
	bitWidth64 = 64
)

// BinaryOp identifies an infix binary operator in an AST BinaryExpr.
type BinaryOp uint8

const (
	// BinaryInvalid represents an unrecognized or missing binary operator.
	BinaryInvalid BinaryOp = iota
	// BinaryOr represents logical OR (`||`).
	BinaryOr
	// BinaryAnd represents logical AND (`&&`).
	BinaryAnd
	// BinaryEq represents equality comparison (`==`).
	BinaryEq
	// BinaryNe represents inequality comparison (`!=`).
	BinaryNe
	// BinaryLt represents less-than comparison (`<`).
	BinaryLt
	// BinaryLe represents less-than-or-equal comparison (`<=`).
	BinaryLe
	// BinaryGt represents greater-than comparison (`>`).
	BinaryGt
	// BinaryGe represents greater-than-or-equal comparison (`>=`).
	BinaryGe
	// BinaryBitOr represents bitwise OR (`|`).
	BinaryBitOr
	// BinaryBitXor represents bitwise XOR (`^`).
	BinaryBitXor
	// BinaryBitAnd represents bitwise AND (`&`).
	BinaryBitAnd
	// BinaryShl represents left shift (`<<`).
	BinaryShl
	// BinaryShr represents right shift (`>>`).
	BinaryShr
	// BinaryAdd represents addition (`+`).
	BinaryAdd
	// BinarySub represents subtraction (`-`).
	BinarySub
	// BinaryMul represents multiplication (`*`).
	BinaryMul
	// BinaryDiv represents division (`/`).
	BinaryDiv
	// BinaryRem represents remainder (`%`).
	BinaryRem

	binaryOpCount
)

// IsValid reports whether op is a known binary operator.
func (op BinaryOp) IsValid() bool {
	return op > BinaryInvalid && op < binaryOpCount
}

// String returns the Temzunari operator spelling for op.
func (op BinaryOp) String() string {
	names := [...]string{
		BinaryInvalid: invalidName,
		BinaryOr:      "||",
		BinaryAnd:     "&&",
		BinaryEq:      "==",
		BinaryNe:      "!=",
		BinaryLt:      "<",
		BinaryLe:      "<=",
		BinaryGt:      ">",
		BinaryGe:      ">=",
		BinaryBitOr:   "|",
		BinaryBitXor:  "^",
		BinaryBitAnd:  "&",
		BinaryShl:     "<<",
		BinaryShr:     ">>",
		BinaryAdd:     "+",
		BinarySub:     "-",
		BinaryMul:     "*",
		BinaryDiv:     "/",
		BinaryRem:     "%",
	}

	idx := int(op)
	if idx < 0 || idx >= len(names) {
		return invalidName
	}

	return names[idx]
}

// UnaryOp identifies a prefix unary operator in an AST UnaryExpr.
type UnaryOp uint8

const (
	// UnaryInvalid represents an unrecognized or missing unary operator.
	UnaryInvalid UnaryOp = iota
	// UnaryPlus represents unary plus (`+`).
	UnaryPlus
	// UnaryNeg represents arithmetic negation (`-`).
	UnaryNeg
	// UnaryNot represents logical negation (`!`).
	UnaryNot
	// UnaryBitNot represents bitwise complement (`~`).
	UnaryBitNot
	// UnaryAddr represents address-of (`&`).
	UnaryAddr

	unaryOpCount
)

// IsValid reports whether op is a known unary operator.
func (op UnaryOp) IsValid() bool {
	return op > UnaryInvalid && op < unaryOpCount
}

// String returns the Temzunari operator spelling for op.
func (op UnaryOp) String() string {
	names := [...]string{
		UnaryInvalid: invalidName,
		UnaryPlus:    "+",
		UnaryNeg:     "-",
		UnaryNot:     "!",
		UnaryBitNot:  "~",
		UnaryAddr:    "&",
	}

	idx := int(op)
	if idx < 0 || idx >= len(names) {
		return invalidName
	}

	return names[idx]
}

// AssignOp identifies an assignment or compound-assignment operator in an AST AssignStmt.
type AssignOp uint8

const (
	// AssignInvalid represents an unrecognized or missing assignment operator.
	AssignInvalid AssignOp = iota
	// Assign represents plain assignment (`=`).
	Assign
	// AssignAdd represents addition assignment (`+=`).
	AssignAdd
	// AssignSub represents subtraction assignment (`-=`).
	AssignSub
	// AssignMul represents multiplication assignment (`*=`).
	AssignMul
	// AssignDiv represents division assignment (`/=`).
	AssignDiv
	// AssignRem represents remainder assignment (`%=`).
	AssignRem
	// AssignShl represents left-shift assignment (`<<=`).
	AssignShl
	// AssignShr represents right-shift assignment (`>>=`).
	AssignShr
	// AssignBitAnd represents bitwise-AND assignment (`&=`).
	AssignBitAnd
	// AssignBitOr represents bitwise-OR assignment (`|=`).
	AssignBitOr
	// AssignBitXor represents bitwise-XOR assignment (`^=`).
	AssignBitXor

	assignOpCount
)

// IsValid reports whether op is a known assignment operator.
func (op AssignOp) IsValid() bool {
	return op > AssignInvalid && op < assignOpCount
}

// String returns the Temzunari operator spelling for op.
func (op AssignOp) String() string {
	names := [...]string{
		AssignInvalid: invalidName,
		Assign:        "=",
		AssignAdd:     "+=",
		AssignSub:     "-=",
		AssignMul:     "*=",
		AssignDiv:     "/=",
		AssignRem:     "%=",
		AssignShl:     "<<=",
		AssignShr:     ">>=",
		AssignBitAnd:  "&=",
		AssignBitOr:   "|=",
		AssignBitXor:  "^=",
	}

	idx := int(op)
	if idx < 0 || idx >= len(names) {
		return invalidName
	}

	return names[idx]
}

// BinaryOp returns the underlying BinaryOp for a compound assignment operator,
// or (BinaryInvalid, false) for plain `=` or invalid operators.
func (op AssignOp) BinaryOp() (BinaryOp, bool) {
	mapping := [...]BinaryOp{
		AssignInvalid: BinaryInvalid,
		Assign:        BinaryInvalid,
		AssignAdd:     BinaryAdd,
		AssignSub:     BinarySub,
		AssignMul:     BinaryMul,
		AssignDiv:     BinaryDiv,
		AssignRem:     BinaryRem,
		AssignShl:     BinaryShl,
		AssignShr:     BinaryShr,
		AssignBitAnd:  BinaryBitAnd,
		AssignBitOr:   BinaryBitOr,
		AssignBitXor:  BinaryBitXor,
	}

	idx := int(op)
	if idx < 0 || idx >= len(mapping) {
		return BinaryInvalid, false
	}

	mapped := mapping[idx]
	if mapped == BinaryInvalid {
		return BinaryInvalid, false
	}

	return mapped, true
}

// IncDecOp identifies an increment or decrement operator in an AST IncDecStmt.
type IncDecOp uint8

const (
	// IncDecInvalid represents an unrecognized or missing inc/dec operator.
	IncDecInvalid IncDecOp = iota
	// Inc represents increment (`++`).
	Inc
	// Dec represents decrement (`--`).
	Dec

	incDecOpCount
)

// IsValid reports whether op is Inc or Dec.
func (op IncDecOp) IsValid() bool {
	return op > IncDecInvalid && op < incDecOpCount
}

// String returns `++` or `--` for valid operators.
func (op IncDecOp) String() string {
	names := [...]string{
		IncDecInvalid: invalidName,
		Inc:           "++",
		Dec:           "--",
	}

	idx := int(op)
	if idx < 0 || idx >= len(names) {
		return invalidName
	}

	return names[idx]
}

// IntSuffix identifies the explicit integer type suffix on a Temzunari integer literal.
type IntSuffix uint8

const (
	// IntSuffixInvalid represents a missing or unknown integer literal suffix.
	IntSuffixInvalid IntSuffix = iota
	// IntSuffixI8 represents the `i8` (Int8) suffix.
	IntSuffixI8
	// IntSuffixI16 represents the `i16` (Int16) suffix.
	IntSuffixI16
	// IntSuffixI32 represents the `i32` (Int32) suffix.
	IntSuffixI32
	// IntSuffixI64 represents the `i64` (Int64) suffix.
	IntSuffixI64
	// IntSuffixISize represents the `isize` (ISize) suffix.
	IntSuffixISize
	// IntSuffixU8 represents the `u8` (UInt8 / Byte) suffix.
	IntSuffixU8
	// IntSuffixU16 represents the `u16` (UInt16) suffix.
	IntSuffixU16
	// IntSuffixU32 represents the `u32` (UInt32) suffix.
	IntSuffixU32
	// IntSuffixU64 represents the `u64` (UInt64) suffix.
	IntSuffixU64
	// IntSuffixUSize represents the `usize` (USize) suffix.
	IntSuffixUSize

	intSuffixCount
)

// IsValid reports whether suffix is a known integer literal type suffix.
func (suffix IntSuffix) IsValid() bool {
	return suffix > IntSuffixInvalid && suffix < intSuffixCount
}

// IsSigned reports whether suffix represents a signed integer type.
func (suffix IntSuffix) IsSigned() bool {
	return suffix >= IntSuffixI8 && suffix <= IntSuffixISize
}

// BitWidth returns the fixed bit width (8, 16, 32, or 64) for fixed-size suffixes,
// and 0 for pointer-sized (`isize`, `usize`) or invalid suffixes.
func (suffix IntSuffix) BitWidth() int {
	widths := [...]int{
		IntSuffixInvalid: 0,
		IntSuffixI8:      bitWidth8,
		IntSuffixI16:     bitWidth16,
		IntSuffixI32:     bitWidth32,
		IntSuffixI64:     bitWidth64,
		IntSuffixISize:   0,
		IntSuffixU8:      bitWidth8,
		IntSuffixU16:     bitWidth16,
		IntSuffixU32:     bitWidth32,
		IntSuffixU64:     bitWidth64,
		IntSuffixUSize:   0,
	}

	idx := int(suffix)
	if idx < 0 || idx >= len(widths) {
		return 0
	}

	return widths[idx]
}

// String returns the literal suffix spelling (e.g. `i32`, `u8`, `usize`).
func (suffix IntSuffix) String() string {
	names := [...]string{
		IntSuffixInvalid: invalidName,
		IntSuffixI8:      "i8",
		IntSuffixI16:     "i16",
		IntSuffixI32:     "i32",
		IntSuffixI64:     "i64",
		IntSuffixISize:   "isize",
		IntSuffixU8:      "u8",
		IntSuffixU16:     "u16",
		IntSuffixU32:     "u32",
		IntSuffixU64:     "u64",
		IntSuffixUSize:   "usize",
	}

	idx := int(suffix)
	if idx < 0 || idx >= len(names) {
		return invalidName
	}

	return names[idx]
}

// TypeName returns the canonical Temzunari type name corresponding to suffix.
func (suffix IntSuffix) TypeName() string {
	names := [...]string{
		IntSuffixInvalid: invalidName,
		IntSuffixI8:      "Int8",
		IntSuffixI16:     "Int16",
		IntSuffixI32:     "Int32",
		IntSuffixI64:     "Int64",
		IntSuffixISize:   "ISize",
		IntSuffixU8:      "UInt8",
		IntSuffixU16:     "UInt16",
		IntSuffixU32:     "UInt32",
		IntSuffixU64:     "UInt64",
		IntSuffixUSize:   "USize",
	}

	idx := int(suffix)
	if idx < 0 || idx >= len(names) {
		return invalidName
	}

	return names[idx]
}

// ParseIntSuffix maps a raw suffix string (such as "i32" or "usize") to IntSuffix.
func ParseIntSuffix(raw string) (IntSuffix, bool) {
	if suffix, ok := parseSignedSuffix(raw); ok {
		return suffix, true
	}

	return parseUnsignedSuffix(raw)
}

func parseSignedSuffix(raw string) (IntSuffix, bool) {
	switch raw {
	case "i8":
		return IntSuffixI8, true
	case "i16":
		return IntSuffixI16, true
	case "i32":
		return IntSuffixI32, true
	case "i64":
		return IntSuffixI64, true
	case "isize":
		return IntSuffixISize, true
	default:
		return IntSuffixInvalid, false
	}
}

func parseUnsignedSuffix(raw string) (IntSuffix, bool) {
	switch raw {
	case "u8":
		return IntSuffixU8, true
	case "u16":
		return IntSuffixU16, true
	case "u32":
		return IntSuffixU32, true
	case "u64":
		return IntSuffixU64, true
	case "usize":
		return IntSuffixUSize, true
	default:
		return IntSuffixInvalid, false
	}
}

type binaryOpEntry struct {
	token lexer.TokenKind
	op    BinaryOp
}

func binaryOpFromToken(kind lexer.TokenKind) (BinaryOp, bool) {
	entries := [...]binaryOpEntry{
		{token: lexer.TokenPipePipe, op: BinaryOr},
		{token: lexer.TokenAmpAmp, op: BinaryAnd},
		{token: lexer.TokenEqualEqual, op: BinaryEq},
		{token: lexer.TokenBangEqual, op: BinaryNe},
		{token: lexer.TokenLess, op: BinaryLt},
		{token: lexer.TokenLessEqual, op: BinaryLe},
		{token: lexer.TokenGreater, op: BinaryGt},
		{token: lexer.TokenGreaterEqual, op: BinaryGe},
		{token: lexer.TokenPipe, op: BinaryBitOr},
		{token: lexer.TokenCaret, op: BinaryBitXor},
		{token: lexer.TokenAmp, op: BinaryBitAnd},
		{token: lexer.TokenLessLess, op: BinaryShl},
		{token: lexer.TokenGreaterGreater, op: BinaryShr},
		{token: lexer.TokenPlus, op: BinaryAdd},
		{token: lexer.TokenMinus, op: BinarySub},
		{token: lexer.TokenStar, op: BinaryMul},
		{token: lexer.TokenSlash, op: BinaryDiv},
		{token: lexer.TokenPercent, op: BinaryRem},
	}

	for _, entry := range entries {
		if entry.token == kind {
			return entry.op, true
		}
	}

	return BinaryInvalid, false
}

type unaryOpEntry struct {
	token lexer.TokenKind
	op    UnaryOp
}

func unaryOpFromToken(kind lexer.TokenKind) (UnaryOp, bool) {
	entries := [...]unaryOpEntry{
		{token: lexer.TokenPlus, op: UnaryPlus},
		{token: lexer.TokenMinus, op: UnaryNeg},
		{token: lexer.TokenBang, op: UnaryNot},
		{token: lexer.TokenTilde, op: UnaryBitNot},
		{token: lexer.TokenAmp, op: UnaryAddr},
	}

	for _, entry := range entries {
		if entry.token == kind {
			return entry.op, true
		}
	}

	return UnaryInvalid, false
}

type assignOpEntry struct {
	token lexer.TokenKind
	op    AssignOp
}

func assignOpFromToken(kind lexer.TokenKind) (AssignOp, bool) {
	entries := [...]assignOpEntry{
		{token: lexer.TokenEqual, op: Assign},
		{token: lexer.TokenPlusEqual, op: AssignAdd},
		{token: lexer.TokenMinusEqual, op: AssignSub},
		{token: lexer.TokenStarEqual, op: AssignMul},
		{token: lexer.TokenSlashEqual, op: AssignDiv},
		{token: lexer.TokenPercentEqual, op: AssignRem},
		{token: lexer.TokenLessLessEqual, op: AssignShl},
		{token: lexer.TokenGreaterGreaterEqual, op: AssignShr},
		{token: lexer.TokenAmpEqual, op: AssignBitAnd},
		{token: lexer.TokenPipeEqual, op: AssignBitOr},
		{token: lexer.TokenCaretEqual, op: AssignBitXor},
	}

	for _, entry := range entries {
		if entry.token == kind {
			return entry.op, true
		}
	}

	return AssignInvalid, false
}

func incDecOpFromToken(kind lexer.TokenKind) (IncDecOp, bool) {
	if kind == lexer.TokenPlusPlus {
		return Inc, true
	}

	if kind == lexer.TokenMinusMinus {
		return Dec, true
	}

	return IncDecInvalid, false
}
