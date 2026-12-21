package mir

import (
	"fmt"
	"strconv"
	"strings"
)

// Format renders prog into a human-readable textual MIR representation for `--emit=mir`.
func Format(prog *Program) string {
	if prog == nil {
		return ""
	}

	var out strings.Builder

	fmt.Fprintf(&out, "; MIR (mode=%s, entry=fn%d)\n", prog.Mode.String(), prog.EntryFunc)

	for _, fn := range prog.Funcs {
		out.WriteByte('\n')
		formatFunc(&out, prog, fn)
	}

	return out.String()
}

func formatFunc(out *strings.Builder, prog *Program, mirFunc *Func) {
	if mirFunc.IsExtern {
		fmt.Fprintf(out, "extern fn %s (%s) -> %s;\n", mirFunc.LinkName, mirFunc.DisplayName, mirFunc.ReturnType.String())

		return
	}

	fmt.Fprintf(out, "fn %s (%s) -> %s {\n", mirFunc.LinkName, mirFunc.DisplayName, mirFunc.ReturnType.String())

	for _, local := range mirFunc.Locals {
		role := "let"
		if local.IsParam {
			role = "param"
		} else if local.Mutable {
			role = "var"
		}

		if local.Name != "" {
			fmt.Fprintf(out, "    %s _%d (%s): %s\n", role, local.ID, local.Name, local.Type.String())
		} else {
			fmt.Fprintf(out, "    %s _%d: %s\n", role, local.ID, local.Type.String())
		}
	}

	for blockIdx := range mirFunc.Blocks {
		block := &mirFunc.Blocks[blockIdx]
		fmt.Fprintf(out, "\n  bb%d:\n", block.ID)

		for _, stmt := range block.Stmts {
			if stmt.Kind == StmtNop {
				out.WriteString("    nop\n")

				continue
			}

			fmt.Fprintf(out, "    %s = %s\n", formatPlace(stmt.Dst), formatRvalue(stmt.Value))
		}

		fmt.Fprintf(out, "    %s\n", formatTerminator(prog, block.Term))
	}

	out.WriteString("}\n")
}

func formatPlace(place Place) string {
	var out strings.Builder

	if place.IsGlobal {
		fmt.Fprintf(&out, "@g%d", place.Global)
	} else {
		fmt.Fprintf(&out, "_%d", place.Local)
	}

	for _, proj := range place.Projections {
		switch proj.Kind {
		case ProjField:
			fmt.Fprintf(&out, ".%d", proj.FieldIndex)
		case ProjDeref:
			out.WriteString(".*")
		case ProjIndex:
			fmt.Fprintf(&out, "[_%d]", proj.IndexLocal)
		case ProjEnumField:
			fmt.Fprintf(&out, ".variant#%d.%d", proj.VariantTag, proj.FieldIndex)
		}
	}

	return out.String()
}

func formatOperand(operand Operand) string {
	switch operand.Kind {
	case OperandPlace:
		return formatPlace(operand.Place)
	case OperandConstInt:
		return fmt.Sprintf("const %d:%s", operand.IntVal, operand.Type.String())
	case OperandConstBool:
		return "const " + strconv.FormatBool(operand.BoolVal)
	case OperandConstBytes:
		return fmt.Sprintf("const %q", string(operand.Bytes))
	case OperandConstZero:
		return "zero:" + operand.Type.String()
	case OperandConstFloat:
		return fmt.Sprintf("const %g:%s", operand.FloatVal, operand.Type.String())
	case OperandFuncAddr:
		return fmt.Sprintf("fn_addr(fn%d)", operand.FuncID)
	default:
		return "<invalid>"
	}
}

const invalidRvalueText = "<invalid rvalue>"

func formatRvalue(rval Rvalue) string {
	switch rval.Kind {
	case RvalueUse:
		return formatOperand(rval.Operand)
	case RvalueBinary:
		return formatBinaryRvalue(rval)
	case RvalueUnary:
		return fmt.Sprintf("%s%s", rval.UnOp.String(), formatOperand(rval.Operand))
	case RvalueSliceLen:
		return fmt.Sprintf("len(%s)", formatOperand(rval.Operand))
	case RvalueSliceIndex:
		return fmt.Sprintf("%s[%s]", formatOperand(rval.LHS), formatOperand(rval.RHS))
	case RvalueSubslice:
		return fmt.Sprintf("%s[%s:%s]", formatOperand(rval.Operand), formatOperand(rval.Low), formatOperand(rval.High))
	case RvalueAddrOf:
		return "&" + formatPlace(rval.Place)
	case RvalueStruct, RvalueArray, RvalueEnum, RvalueEnumTag, RvalueCast, RvalueClosure, RvalueMakeDyn:
		return formatAggregateRvalue(rval)
	default:
		return invalidRvalueText
	}
}

func formatBinaryRvalue(rval Rvalue) string {
	prefix := ""
	if rval.Checked {
		prefix = "checked "
	}

	return fmt.Sprintf("%s%s %s %s", prefix, formatOperand(rval.LHS), rval.BinOp.String(), formatOperand(rval.RHS))
}

func formatAggregateRvalue(rval Rvalue) string {
	switch rval.Kind {
	case RvalueStruct:
		return fmt.Sprintf("struct %s { %s }", rval.ResultType.String(), formatOperands(rval.Operands))
	case RvalueArray:
		return fmt.Sprintf("array %s [ %s ]", rval.ResultType.String(), formatOperands(rval.Operands))
	case RvalueEnum:
		return fmt.Sprintf("enum %s#%d { %s }", rval.ResultType.String(), rval.VariantTag, formatOperands(rval.Operands))
	case RvalueEnumTag:
		return fmt.Sprintf("tag(%s)", formatOperand(rval.Operand))
	case RvalueCast:
		return fmt.Sprintf("cast(%s as %s)", formatOperand(rval.Operand), rval.ResultType.String())
	case RvalueClosure:
		return fmt.Sprintf("closure(fn%d, [%s])", rval.FuncID, formatOperands(rval.Operands))
	case RvalueMakeDyn:
		return fmt.Sprintf("make_dyn(%s, %s)", formatOperand(rval.Operand), rval.DynVTable)
	case RvalueUse, RvalueBinary, RvalueUnary, RvalueSliceLen, RvalueSliceIndex, RvalueSubslice, RvalueAddrOf:
		return invalidRvalueText
	default:
		return invalidRvalueText
	}
}

func formatOperands(ops []Operand) string {
	parts := make([]string, len(ops))
	for idx, op := range ops {
		parts[idx] = formatOperand(op)
	}

	return strings.Join(parts, ", ")
}

func formatTerminator(prog *Program, term Terminator) string {
	switch term.Kind {
	case TermInvalid:
		return "<invalid terminator>"
	case TermGoto:
		return fmt.Sprintf("goto bb%d", term.Target)
	case TermBranch:
		return fmt.Sprintf("if %s -> bb%d else bb%d", formatOperand(term.Cond), term.TrueTarget, term.FalseTarget)
	case TermCall, TermCallIndirect, TermCallDyn, TermCallBuiltin:
		return formatAnyCallTerminator(prog, term)
	case TermAssert:
		return fmt.Sprintf(
			"assert %s, trap %s %q -> bb%d",
			formatOperand(term.Cond), term.Trap.Code(), term.TrapMsg, term.Target,
		)
	case TermReturn:
		return formatReturnTerminator(term)
	case TermUnreachable:
		return "unreachable"
	}

	return "<unknown terminator>"
}

func formatReturnTerminator(term Terminator) string {
	if term.HasValue {
		return "return " + formatOperand(term.Value)
	}

	return "return"
}

func formatAnyCallTerminator(prog *Program, term Terminator) string {
	if term.Kind == TermCall {
		return formatCallTerminator(prog, term)
	}

	if term.Kind == TermCallIndirect {
		return formatCallIndirectTerminator(term)
	}

	if term.Kind == TermCallDyn {
		return fmt.Sprintf(
			"call_dyn %s[slot %d](%s) -> bb%d",
			formatOperand(term.CalleeOp), term.VTableSlot, formatOperands(term.Args), term.Target,
		)
	}

	return formatBuiltinTerminator(term)
}

func formatCallTerminator(prog *Program, term Terminator) string {
	calleeName := fmt.Sprintf("fn%d", term.Callee)
	if int(term.Callee) < len(prog.Funcs) {
		calleeName = prog.Funcs[term.Callee].LinkName
	}

	prefix := ""
	if term.HasDst {
		prefix = formatPlace(term.Dst) + " = "
	}

	return fmt.Sprintf("%scall %s(%s) -> bb%d", prefix, calleeName, formatOperands(term.Args), term.Target)
}

func formatCallIndirectTerminator(term Terminator) string {
	prefix := ""
	if term.HasDst {
		prefix = formatPlace(term.Dst) + " = "
	}

	return fmt.Sprintf(
		"%scall_indirect %s(%s) -> bb%d",
		prefix, formatOperand(term.CalleeOp), formatOperands(term.Args), term.Target,
	)
}

func formatBuiltinTerminator(term Terminator) string {
	prefix := ""
	if term.HasDst {
		prefix = formatPlace(term.Dst) + " = "
	}

	return fmt.Sprintf("%sbuiltin.%s(%s) -> bb%d", prefix, term.Builtin.String(), formatOperands(term.Args), term.Target)
}
