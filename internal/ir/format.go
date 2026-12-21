package ir

import (
	"fmt"
	"strings"
)

// Format renders mod into a readable Cranelift/MLIR-style textual SSA IR dump for `--emit=ir`.
func Format(mod *Module) string {
	if mod == nil {
		return ""
	}

	var out strings.Builder

	fmt.Fprintf(&out, "; SSA LIR (entry=fn%d)\n", mod.EntryFunc)

	for _, rodata := range mod.ReadOnlyData {
		fmt.Fprintf(&out, "rodata %s = %q\n", rodata.Symbol, string(rodata.Bytes))
	}

	for _, fn := range mod.Funcs {
		out.WriteByte('\n')
		formatFunc(&out, mod, fn)
	}

	return out.String()
}

func formatFunc(out *strings.Builder, mod *Module, irFunc *Func) {
	paramTypes := make([]string, len(irFunc.ParamTypes))
	for idx, typ := range irFunc.ParamTypes {
		paramTypes[idx] = typ.String()
	}

	retTypes := make([]string, len(irFunc.ReturnTypes))
	for idx, typ := range irFunc.ReturnTypes {
		retTypes[idx] = typ.String()
	}

	retSig := "void"
	if len(retTypes) > 0 {
		retSig = "(" + strings.Join(retTypes, ", ") + ")"
	}

	if irFunc.IsExtern {
		fmt.Fprintf(out, "extern func %s(%s) -> %s;\n", irFunc.LinkName, strings.Join(paramTypes, ", "), retSig)

		return
	}

	fmt.Fprintf(out, "func %s(%s) -> %s {\n", irFunc.LinkName, strings.Join(paramTypes, ", "), retSig)

	for blockIdx := range irFunc.Blocks {
		block := &irFunc.Blocks[blockIdx]
		formatBlockHeader(out, irFunc, block)

		for _, instID := range block.Insts {
			out.WriteString("    ")
			formatInst(out, mod, irFunc, &irFunc.Insts[instID])
			out.WriteByte('\n')
		}

		if block.Term != NoInstID {
			out.WriteString("    ")
			formatInst(out, mod, irFunc, &irFunc.Insts[block.Term])
			out.WriteByte('\n')
		}
	}

	out.WriteString("}\n")
}

func formatBlockHeader(out *strings.Builder, irFunc *Func, block *Block) {
	fmt.Fprintf(out, "  bb%d", block.ID)

	if len(block.Params) > 0 {
		params := make([]string, len(block.Params))
		for idx, param := range block.Params {
			params[idx] = fmt.Sprintf("v%d: %s", param, irFunc.Values[param].Type.String())
		}

		fmt.Fprintf(out, "(%s)", strings.Join(params, ", "))
	}

	out.WriteString(":\n")
}

func formatInst(out *strings.Builder, mod *Module, irFunc *Func, inst *Inst) {
	if inst.Result != NoValueID {
		results := make([]string, 0, 1+len(inst.ExtraResults))
		results = append(results, fmt.Sprintf("v%d:%s", inst.Result, irFunc.Values[inst.Result].Type.String()))

		for _, extra := range inst.ExtraResults {
			results = append(results, fmt.Sprintf("v%d:%s", extra, irFunc.Values[extra].Type.String()))
		}

		out.WriteString(strings.Join(results, ", "))
		out.WriteString(" = ")
	}

	if formatCallInst(out, mod, inst) || formatTermInst(out, mod, inst) {
		return
	}

	if formatConstOrAddrInst(out, mod, inst) || formatMemInst(out, inst) {
		return
	}

	formatOpInst(out, mod, inst)
}

func formatCallInst(out *strings.Builder, mod *Module, inst *Inst) bool {
	if inst.Op == OpCall {
		prefix := "call"
		if inst.IsTailCall {
			prefix = "tail_call"
		}

		fmt.Fprintf(out, "%s %s(%s)", prefix, mod.Funcs[inst.Callee].LinkName, formatValueList(inst.Args))

		return true
	}

	if inst.Op == OpCallIndirect {
		fmt.Fprintf(out, "call_indirect %s(%s)", formatValue(inst.Args[0]), formatValueList(inst.Args[1:]))

		return true
	}

	if inst.Op == OpCallRuntime {
		fmt.Fprintf(out, "call_runtime %s(%s)", inst.RuntimeSym, formatValueList(inst.Args))

		return true
	}

	if inst.Op == OpSyscall {
		fmt.Fprintf(out, "syscall(%s)", formatValueList(inst.Args))

		return true
	}

	return false
}

func formatTermInst(out *strings.Builder, mod *Module, inst *Inst) bool {
	if inst.Op == OpTrap {
		fmt.Fprintf(out, "trap %s", mod.ReadOnlyData[inst.DataID].Symbol)

		return true
	}

	if inst.Op == OpJump {
		fmt.Fprintf(out, "jump %s", formatBlockTarget(inst.Target, inst.TargetArgs))

		return true
	}

	if inst.Op == OpBranch {
		fmt.Fprintf(
			out,
			"branch %s, %s, %s",
			formatValue(inst.Args[0]),
			formatBlockTarget(inst.Target, inst.TargetArgs),
			formatBlockTarget(inst.ElseTarget, inst.ElseArgs),
		)

		return true
	}

	if inst.Op == OpSwitch {
		fmt.Fprintf(out, "switch %s, default bb%d [", formatValue(inst.Args[0]), inst.Target)

		for idx, sc := range inst.SwitchCases {
			if idx > 0 {
				out.WriteString(", ")
			}

			fmt.Fprintf(out, "%d -> bb%d", sc.Value, sc.Target)
		}

		out.WriteString("]")

		return true
	}

	if inst.Op == OpReturn {
		if len(inst.Args) == 0 {
			out.WriteString("return")
		} else {
			fmt.Fprintf(out, "return %s", formatValueList(inst.Args))
		}

		return true
	}

	if inst.Op == OpUnreachable {
		out.WriteString("unreachable")

		return true
	}

	return false
}

func formatConstOrAddrInst(out *strings.Builder, mod *Module, inst *Inst) bool {
	if inst.Op == OpConstInt {
		fmt.Fprintf(out, "const.%s %d", inst.Type.String(), inst.ImmInt)

		return true
	}

	if inst.Op == OpConstFloat {
		fmt.Fprintf(out, "const_float.%s 0x%x", inst.Type.String(), inst.ImmInt)

		return true
	}

	if inst.Op == OpDataAddr {
		fmt.Fprintf(out, "data_addr %s", mod.ReadOnlyData[inst.DataID].Symbol)

		return true
	}

	if inst.Op == OpGlobalAddr {
		fmt.Fprintf(out, "global_addr %s", inst.RuntimeSym)

		return true
	}

	if inst.Op == OpFuncAddr {
		fmt.Fprintf(out, "func_addr %s", mod.Funcs[inst.Callee].LinkName)

		return true
	}

	if inst.Op == OpStackAddr {
		fmt.Fprintf(out, "stack_addr ss%d", inst.SlotID)

		return true
	}

	return false
}

func formatMemInst(out *strings.Builder, inst *Inst) bool {
	if inst.Op == OpLoad {
		fmt.Fprintf(out, "load.%s [%s + %d]", inst.Type.String(), formatValueList(inst.Args), inst.ImmInt)

		return true
	}

	if inst.Op.IsAtomicOrVolatile() {
		fmt.Fprintf(out, "%s.%s (%s) order=%d", inst.Op.String(), inst.Type.String(), formatValueList(inst.Args), inst.ImmInt)

		return true
	}

	if inst.Op == OpStore {
		fmt.Fprintf(out, "store [%s + %d], %s", formatValue(inst.Args[0]), inst.ImmInt, formatValue(inst.Args[1]))

		return true
	}

	if inst.Op == OpMemCopy {
		fmt.Fprintf(out, "memcopy %s <- %s (%d bytes)", formatValue(inst.Args[0]), formatValue(inst.Args[1]), inst.ImmInt)

		return true
	}

	if inst.Op == OpMemZero {
		fmt.Fprintf(out, "memzero %s (%d bytes)", formatValue(inst.Args[0]), inst.ImmInt)

		return true
	}

	return false
}

func formatOpInst(out *strings.Builder, mod *Module, inst *Inst) {
	if inst.Op == OpICmp {
		fmt.Fprintf(out, "icmp.%s %s", inst.CmpPred.String(), formatValueList(inst.Args))

		return
	}

	if inst.Op == OpFCmp {
		fmt.Fprintf(out, "fcmp.%s %s", inst.CmpPred.String(), formatValueList(inst.Args))

		return
	}

	if inst.Op == OpCheckedAdd || inst.Op == OpCheckedSub || inst.Op == OpCheckedMul {
		sign := "u"
		if inst.Signed {
			sign = "s"
		}

		fmt.Fprintf(
			out,
			"%s.%s.%s %s, trap %s",
			inst.Op.String(), sign, inst.Type.String(),
			formatValueList(inst.Args), mod.ReadOnlyData[inst.DataID].Symbol,
		)

		return
	}

	fmt.Fprintf(out, "%s.%s %s", inst.Op.String(), inst.Type.String(), formatValueList(inst.Args))
}

func formatValue(val ValueID) string {
	return fmt.Sprintf("v%d", val)
}

func formatValueList(vals []ValueID) string {
	parts := make([]string, len(vals))
	for idx, val := range vals {
		parts[idx] = formatValue(val)
	}

	return strings.Join(parts, ", ")
}

func formatBlockTarget(target BlockID, args []ValueID) string {
	if len(args) == 0 {
		return fmt.Sprintf("bb%d", target)
	}

	return fmt.Sprintf("bb%d(%s)", target, formatValueList(args))
}
