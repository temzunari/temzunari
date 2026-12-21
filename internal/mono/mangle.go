package mono

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/temzunari/temzunari/internal/sema"
)

const linkNamePrefix = "tmznr__"

func buildInstanceKey(
	symID sema.SymbolID,
	typeArgs []*sema.Type,
	extraBindings map[*sema.Type]*sema.Type,
) string {
	var builder strings.Builder

	builder.WriteString(strconv.FormatUint(uint64(symID), 10))

	if len(typeArgs) > 0 {
		builder.WriteByte('<')

		for idx, arg := range typeArgs {
			if idx > 0 {
				builder.WriteByte(',')
			}

			writeKeyType(&builder, arg)
		}

		builder.WriteByte('>')
	}

	if len(extraBindings) > 0 {
		entries := make([]string, 0, len(extraBindings))

		for typeParam, concrete := range extraBindings {
			owner := sema.NoSymbolID
			name := ""

			if typeParam != nil && typeParam.TypeParam != nil {
				owner = typeParam.TypeParam.Owner
				name = typeParam.TypeParam.Name
			}

			var concreteBuf strings.Builder

			writeKeyType(&concreteBuf, concrete)
			entries = append(entries, fmt.Sprintf("%d:%s=%s", owner, name, concreteBuf.String()))
		}

		slices.Sort(entries)
		builder.WriteByte('|')
		builder.WriteString(strings.Join(entries, ";"))
	}

	return builder.String()
}

func writeKeyType(builder *strings.Builder, typ *sema.Type) {
	if typ == nil {
		builder.WriteString("<nil>")

		return
	}

	if writeCompositeKeyType(builder, typ) {
		return
	}

	builder.WriteString(typ.String())
}

func writeCompositeKeyType(builder *strings.Builder, typ *sema.Type) bool {
	if writeNamedOrClosureKeyType(builder, typ) {
		return true
	}

	return writeRefKeyType(builder, typ)
}

func writeNamedOrClosureKeyType(builder *strings.Builder, typ *sema.Type) bool {
	if typ.Kind == sema.TypeFunc && typ.Func != nil {
		writeFuncKeyType(builder, typ.Func)

		return true
	}

	if typ.Kind == sema.TypeStruct && typ.Struct != nil {
		writeNominalKeyType(builder, "S", typ.Struct.Origin, typ.Struct.ModulePath, typ.Struct.Name, typ.Struct.TypeArgs)

		return true
	}

	if typ.Kind == sema.TypeEnum && typ.Enum != nil {
		writeNominalKeyType(builder, "E", typ.Enum.Origin, typ.Enum.ModulePath, typ.Enum.Name, typ.Enum.TypeArgs)

		return true
	}

	if typ.Kind == sema.TypeDistinct && typ.Distinct != nil {
		writeNominalKeyType(builder, "D", typ.Distinct.Origin, typ.Distinct.ModulePath, typ.Distinct.Name, nil)

		return true
	}

	return false
}

func writeNominalKeyType(
	builder *strings.Builder,
	tag string,
	origin *sema.Symbol,
	modPath, name string,
	typeArgs []*sema.Type,
) {
	builder.WriteString(tag)
	builder.WriteByte('(')

	if origin != nil {
		builder.WriteString(strconv.FormatUint(uint64(origin.ID), 10))
		builder.WriteByte(':')
	}

	builder.WriteString(modPath)
	builder.WriteByte('.')
	builder.WriteString(name)

	if len(typeArgs) > 0 {
		builder.WriteByte('<')

		for idx, arg := range typeArgs {
			if idx > 0 {
				builder.WriteByte(',')
			}

			writeKeyType(builder, arg)
		}

		builder.WriteByte('>')
	}

	builder.WriteByte(')')
}

func writeFuncKeyType(builder *strings.Builder, info *sema.FuncTypeInfo) {
	builder.WriteString("fn(")

	for idx, param := range info.Params {
		if idx > 0 {
			builder.WriteByte(',')
		}

		writeKeyType(builder, param.Type)
	}

	builder.WriteString(")->")
	writeKeyType(builder, info.Return)

	if info.IsClosure {
		builder.WriteString("[cap:")

		for idx, capInfo := range info.Captures {
			if idx > 0 {
				builder.WriteByte(',')
			}

			if capInfo.ByPointer {
				builder.WriteByte('&')
			}

			if capInfo.Symbol != nil {
				builder.WriteString(strconv.FormatUint(uint64(capInfo.Symbol.ID), 10))
				builder.WriteByte(':')
			}

			writeKeyType(builder, capInfo.Type)
		}

		builder.WriteByte(']')
	}
}

func writeRefKeyType(builder *strings.Builder, typ *sema.Type) bool {
	if typ.Kind == sema.TypePointer {
		if typ.PtrMulti {
			builder.WriteString("[*]")
		} else {
			builder.WriteByte('*')
		}

		if typ.PtrConst {
			builder.WriteString("const ")
		}

		writeKeyType(builder, typ.PtrElem)

		return true
	}

	if typ.Kind == sema.TypeSlice {
		builder.WriteString("[]")

		if typ.SliceConst {
			builder.WriteString("const ")
		}

		writeKeyType(builder, typ.SliceElem)

		return true
	}

	if typ.Kind == sema.TypeArray {
		builder.WriteByte('[')
		builder.WriteString(strconv.FormatUint(typ.ArrayLen, 10))
		builder.WriteByte(']')
		writeKeyType(builder, typ.ArrayElem)

		return true
	}

	return false
}

func mangleInstanceName(
	mod *sema.Module,
	fnInfo *sema.FuncInfo,
	typeArgs []*sema.Type,
	bindings map[*sema.Type]*sema.Type,
	types *sema.TypeTable,
) (string, string) {
	modPart := sanitizeIdent(mod.Path)
	fnName := fnInfo.Symbol.Name

	var (
		linkBuilder    strings.Builder
		displayBuilder strings.Builder
	)

	linkBuilder.WriteString(linkNamePrefix)
	linkBuilder.WriteString(modPart)

	displayBuilder.WriteString(mod.Path)
	displayBuilder.WriteByte('.')

	if fnInfo.OwnerImpl != nil {
		appendImplPrefix(&linkBuilder, &displayBuilder, fnInfo.OwnerImpl, bindings, types)
	}

	linkBuilder.WriteString("__")
	linkBuilder.WriteString(sanitizeIdent(fnName))
	displayBuilder.WriteString(fnName)

	if len(typeArgs) > 0 {
		linkBuilder.WriteString("__T")
		displayBuilder.WriteByte('<')

		for idx, arg := range typeArgs {
			linkBuilder.WriteByte('_')
			linkBuilder.WriteString(mangleType(arg))

			if idx > 0 {
				displayBuilder.WriteString(", ")
			}

			displayBuilder.WriteString(arg.String())
		}

		displayBuilder.WriteByte('>')
	}

	return linkBuilder.String(), displayBuilder.String()
}

func appendImplPrefix(
	linkBuilder *strings.Builder,
	displayBuilder *strings.Builder,
	impl *sema.ImplInfo,
	bindings map[*sema.Type]*sema.Type,
	types *sema.TypeTable,
) {
	concreteTarget := impl.Target
	if len(bindings) > 0 && types != nil {
		concreteTarget = types.Substitute(impl.Target, bindings)
	}

	if impl.Trait != nil {
		linkBuilder.WriteString("__impl__")
		linkBuilder.WriteString(sanitizeIdent(impl.Trait.Name))
		linkBuilder.WriteString("__for__")
		linkBuilder.WriteString(mangleType(concreteTarget))

		displayBuilder.WriteByte('<')
		displayBuilder.WriteString(concreteTarget.String())
		displayBuilder.WriteString(" as ")
		displayBuilder.WriteString(impl.Trait.Name)
		displayBuilder.WriteString(">.")

		return
	}

	linkBuilder.WriteString("__")
	linkBuilder.WriteString(mangleType(concreteTarget))

	displayBuilder.WriteString(concreteTarget.String())
	displayBuilder.WriteByte('.')
}

func mangleType(typ *sema.Type) string {
	if typ == nil {
		return "nil"
	}

	if scalar, ok := mangleScalarType(typ); ok {
		return scalar
	}

	return mangleCompositeType(typ)
}

func mangleScalarType(typ *sema.Type) (string, bool) {
	switch typ.Kind {
	case sema.TypeVoid:
		return "void", true
	case sema.TypeNever:
		return "never", true
	case sema.TypeBool:
		return "bool", true
	case sema.TypeInt:
		return strings.ToLower(typ.IntKind.String()), true
	case sema.TypeFloat:
		return strings.ToLower(typ.FloatKind.String()), true
	case sema.TypeFunc, sema.TypeSlice, sema.TypeArray, sema.TypePointer, sema.TypeStruct, sema.TypeEnum,
		sema.TypeDistinct, sema.TypeInvalid, sema.TypeTypeParam, sema.TypeTrait, sema.TypeDynTrait,
		sema.TypeConstVal, sema.TypeModule, sema.TypeMeta:
		return "", false
	}

	return "", false
}

func mangleCompositeType(typ *sema.Type) string {
	if res, ok := mangleContainerType(typ); ok {
		return res
	}

	switch typ.Kind {
	case sema.TypeStruct:
		return mangleStructType(typ.Struct)
	case sema.TypeEnum:
		return mangleEnumType(typ.Enum)
	case sema.TypeDistinct:
		return mangleDistinctType(typ)
	case sema.TypeDynTrait:
		return mangleDynTraitType(typ.DynTrait)
	case sema.TypeConstVal:
		return mangleConstValType(typ.ConstVal)
	case sema.TypeSlice, sema.TypeArray, sema.TypePointer, sema.TypeFunc,
		sema.TypeInvalid, sema.TypeVoid, sema.TypeNever, sema.TypeBool, sema.TypeInt, sema.TypeFloat,
		sema.TypeTypeParam, sema.TypeTrait, sema.TypeModule, sema.TypeMeta:
		return sanitizeIdent(typ.String())
	}

	return sanitizeIdent(typ.String())
}

func mangleContainerType(typ *sema.Type) (string, bool) {
	switch typ.Kind {
	case sema.TypeSlice:
		return mangleSliceType(typ), true
	case sema.TypeArray:
		return "arr_" + strconv.FormatUint(typ.ArrayLen, 10) + "_" + mangleType(typ.ArrayElem), true
	case sema.TypePointer:
		return manglePointerType(typ), true
	case sema.TypeFunc:
		return mangleFuncType(typ.Func), true
	case sema.TypeStruct, sema.TypeEnum, sema.TypeDistinct, sema.TypeDynTrait, sema.TypeConstVal,
		sema.TypeInvalid, sema.TypeVoid, sema.TypeNever, sema.TypeBool, sema.TypeInt, sema.TypeFloat,
		sema.TypeTypeParam, sema.TypeTrait, sema.TypeModule, sema.TypeMeta:
		return "", false
	}

	return "", false
}

func mangleDistinctType(typ *sema.Type) string {
	if typ.Distinct != nil && typ.Distinct.ModulePath != "" {
		return "dist_" + sanitizeIdent(typ.Distinct.ModulePath) + "_" + sanitizeIdent(typ.Distinct.Name)
	}

	return "dist_" + sanitizeIdent(typ.Name)
}

func mangleFuncType(info *sema.FuncTypeInfo) string {
	if info == nil {
		return "fn"
	}

	var builder strings.Builder

	builder.WriteString("fn")

	for _, param := range info.Params {
		builder.WriteByte('_')
		builder.WriteString(mangleType(param.Type))
	}

	builder.WriteString("_ret_")
	builder.WriteString(mangleType(info.Return))

	return builder.String()
}

func mangleSliceType(typ *sema.Type) string {
	if typ.SliceConst {
		return "cslice_" + mangleType(typ.SliceElem)
	}

	return "slice_" + mangleType(typ.SliceElem)
}

func manglePointerType(typ *sema.Type) string {
	prefix := "ptr_"
	if typ.PtrMulti {
		prefix = "mptr_"
	}

	if typ.PtrConst {
		return "c" + prefix + mangleType(typ.PtrElem)
	}

	return prefix + mangleType(typ.PtrElem)
}

func mangleDynTraitType(info *sema.DynTraitInfo) string {
	if info == nil || info.Trait == nil {
		return "dyn_invalid"
	}

	var builder strings.Builder

	builder.WriteString("dyn_")

	if info.Trait.ModulePath != "" {
		builder.WriteString(sanitizeIdent(info.Trait.ModulePath))
		builder.WriteByte('_')
	}

	builder.WriteString(sanitizeIdent(info.Trait.Name))

	for _, arg := range info.TypeArgs {
		builder.WriteByte('_')
		builder.WriteString(mangleType(arg))
	}

	return builder.String()
}

func mangleConstValType(info *sema.ConstValInfo) string {
	if info == nil {
		return "const_0"
	}

	if info.Type != nil && info.Type.IsBool() {
		if info.BoolVal {
			return "const_true"
		}

		return "const_false"
	}

	if info.IsSigned {
		if info.IntVal < 0 {
			return "const_neg_" + strconv.FormatUint(uint64(-info.IntVal), 10)
		}

		return "const_i_" + strconv.FormatInt(info.IntVal, 10)
	}

	return "const_u_" + strconv.FormatUint(info.UintVal, 10)
}

func mangleStructType(info *sema.StructInfo) string {
	if info == nil {
		return "struct"
	}

	var builder strings.Builder

	if info.ModulePath != "" {
		builder.WriteString(sanitizeIdent(info.ModulePath))
		builder.WriteByte('_')
	}

	builder.WriteString(sanitizeIdent(info.Name))

	for _, arg := range info.TypeArgs {
		builder.WriteByte('_')
		builder.WriteString(mangleType(arg))
	}

	return builder.String()
}

func mangleEnumType(info *sema.EnumInfo) string {
	if info == nil {
		return "enum"
	}

	var builder strings.Builder

	if info.ModulePath != "" {
		builder.WriteString(sanitizeIdent(info.ModulePath))
		builder.WriteByte('_')
	}

	builder.WriteString(sanitizeIdent(info.Name))

	for _, arg := range info.TypeArgs {
		builder.WriteByte('_')
		builder.WriteString(mangleType(arg))
	}

	return builder.String()
}

func sanitizeIdent(raw string) string {
	if raw == "" {
		return "anon"
	}

	var builder strings.Builder

	builder.Grow(len(raw))

	for idx := range len(raw) {
		ch := raw[idx]
		if isIdentChar(ch) {
			builder.WriteByte(ch)
		} else {
			builder.WriteByte('_')
		}
	}

	return builder.String()
}

func isIdentChar(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_'
}
