// Package formatter implements a zero-configuration, opinionated Temzunari source
// formatter based on the Wadler–Lindig ("A Prettier Printer" / "Strictly Pretty")
// linear-time pretty-printing intermediate representation over the lossless CST.
package formatter

import (
	"slices"
	"strings"

	"github.com/temzunari/temzunari/internal/diag"
)

// DefaultLineWidth is the opinionated single standard column limit (zero config).
const (
	DefaultLineWidth = 100
	DefaultIndent    = 4
)

type docKind uint8

const (
	docEmpty docKind = iota
	docText
	docLine
	docSoftLine
	docHardLine
	docConcat
	docIndent
	docGroup
)

// Doc represents a Wadler–Lindig pretty-printing document node.
type Doc struct {
	kind      docKind
	text      string
	indent    int
	children  []Doc
	flatWidth int
	hasHard   bool
}

// Empty returns an empty Doc.
func Empty() Doc {
	return Doc{kind: docEmpty, text: "", indent: 0, children: nil, flatWidth: 0, hasHard: false}
}

// Text returns a literal non-breaking text Doc.
func Text(str string) Doc {
	if str == "" {
		return Empty()
	}

	return Doc{
		kind:      docText,
		text:      str,
		indent:    0,
		children:  nil,
		flatWidth: diag.StringDisplayWidth(str, DefaultIndent),
		hasHard:   false,
	}
}

// Line renders as a single space in flat mode or a newline + indent in break mode.
func Line() Doc {
	return Doc{kind: docLine, text: "", indent: 0, children: nil, flatWidth: 1, hasHard: false}
}

// SoftLine renders as empty in flat mode or a newline + indent in break mode.
func SoftLine() Doc {
	return Doc{kind: docSoftLine, text: "", indent: 0, children: nil, flatWidth: 0, hasHard: false}
}

// HardLine always emits a newline + indent and forces enclosing groups to break.
func HardLine() Doc {
	return Doc{kind: docHardLine, text: "", indent: 0, children: nil, flatWidth: 0, hasHard: true}
}

// Concat joins parts sequentially into a single Doc with precomputed flat width.
func Concat(parts ...Doc) Doc {
	flat := 0
	hard := false
	nonEmpty := make([]Doc, 0, len(parts))

	for _, part := range parts {
		if part.kind == docEmpty {
			continue
		}

		flat += part.flatWidth
		hard = hard || part.hasHard
		nonEmpty = append(nonEmpty, part)
	}

	if len(nonEmpty) == 0 {
		return Empty()
	}

	if len(nonEmpty) == 1 {
		return nonEmpty[0]
	}

	return Doc{
		kind:      docConcat,
		text:      "",
		indent:    0,
		children:  nonEmpty,
		flatWidth: flat,
		hasHard:   hard,
	}
}

// Indent increases indentation by spaces for any line breaks inside body.
func Indent(spaces int, body Doc) Doc {
	if body.kind == docEmpty {
		return Empty()
	}

	return Doc{
		kind:      docIndent,
		text:      "",
		indent:    spaces,
		children:  []Doc{body},
		flatWidth: body.flatWidth,
		hasHard:   body.hasHard,
	}
}

// Group attempts to lay out body on a single line if it fits within the remaining line width.
func Group(body Doc) Doc {
	if body.kind == docEmpty {
		return Empty()
	}

	return Doc{
		kind:      docGroup,
		text:      "",
		indent:    0,
		children:  []Doc{body},
		flatWidth: body.flatWidth,
		hasHard:   body.hasHard,
	}
}

type layoutMode uint8

const (
	modeFlat layoutMode = iota
	modeBreak
)

type layoutCmd struct {
	indent int
	mode   layoutMode
	doc    Doc
}

// Render formats root into a string using the O(N) Wadler–Lindig layout algorithm.
func Render(root Doc, maxWidth int) string {
	if maxWidth <= 0 {
		maxWidth = DefaultLineWidth
	}

	var out strings.Builder

	col := 0
	stack := []layoutCmd{{indent: 0, mode: modeBreak, doc: root}}

	for len(stack) > 0 {
		cmd := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		stack, col = renderStep(&out, stack, cmd, col, maxWidth)
	}

	return normalizeTrailingOutput(out.String())
}

func renderStep(
	out *strings.Builder,
	stack []layoutCmd,
	cmd layoutCmd,
	col int,
	maxWidth int,
) ([]layoutCmd, int) {
	switch cmd.doc.kind {
	case docEmpty:
		return stack, col
	case docText:
		out.WriteString(cmd.doc.text)

		return stack, col + cmd.doc.flatWidth
	case docLine:
		return stack, emitLineBreak(out, cmd.mode, cmd.indent, " ", col)
	case docSoftLine:
		return stack, emitLineBreak(out, cmd.mode, cmd.indent, "", col)
	case docHardLine:
		return stack, emitNewline(out, cmd.indent)
	case docConcat:
		return pushChildrenBackward(stack, cmd), col
	case docIndent:
		next := layoutCmd{indent: cmd.indent + cmd.doc.indent, mode: cmd.mode, doc: cmd.doc.children[0]}

		return append(stack, next), col
	case docGroup:
		return pushGroupDoc(stack, cmd, col, maxWidth), col
	}

	return stack, col
}

func pushChildrenBackward(stack []layoutCmd, cmd layoutCmd) []layoutCmd {
	for _, child := range slices.Backward(cmd.doc.children) {
		stack = append(stack, layoutCmd{indent: cmd.indent, mode: cmd.mode, doc: child})
	}

	return stack
}

func pushGroupDoc(stack []layoutCmd, cmd layoutCmd, col, maxWidth int) []layoutCmd {
	nextMode := modeBreak
	if !cmd.doc.hasHard && col+cmd.doc.flatWidth <= maxWidth {
		nextMode = modeFlat
	}

	return append(stack, layoutCmd{indent: cmd.indent, mode: nextMode, doc: cmd.doc.children[0]})
}

func emitLineBreak(out *strings.Builder, mode layoutMode, indent int, flatText string, col int) int {
	if mode == modeFlat {
		out.WriteString(flatText)

		return col + len(flatText)
	}

	return emitNewline(out, indent)
}

func emitNewline(out *strings.Builder, indent int) int {
	out.WriteByte('\n')

	if indent > 0 {
		out.WriteString(strings.Repeat(" ", indent))
	}

	return indent
}

func normalizeTrailingOutput(raw string) string {
	if raw == "" {
		return ""
	}

	lines := strings.Split(raw, "\n")
	for idx, line := range lines {
		lines[idx] = strings.TrimRight(line, " \t")
	}

	joined := strings.TrimRight(strings.Join(lines, "\n"), "\n")
	if joined == "" {
		return ""
	}

	return joined + "\n"
}
