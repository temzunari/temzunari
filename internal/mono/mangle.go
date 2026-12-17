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
	if typ.Kind == sema.TypeFunc && typ.Func != nil && typ.Func.IsClosure {
		fmt.Fprintf(builder, "closure@%p", typ.Func)

		return true
	}

	if typ.Kind == sema.TypeStruct && typ.Struct != nil && len(typ.Struct.TypeArgs) > 0 {
		writeGenericKeyType(builder, typ.Struct.Name, typ.Struct.TypeArgs)

		return true
	}

	if typ.Kind == sema.TypeEnum && typ.Enum != nil && len(typ.Enum.TypeArgs) > 0 {
		writeGenericKeyType(builder, typ.Enum.Name, typ.Enum.TypeArgs)

		return true
	}

	return false
}

func writeRefKeyType(builder *strings.Builder, typ *sema.Type) bool {
	if typ.Kind == sema.TypePointer {
		builder.WriteByte('*')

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

	return false
}

func writeGenericKeyType(builder *strings.Builder, name string, typeArgs []*sema.Type) {
	builder.WriteString(name)
	builder.WriteByte('<')

	for idx, arg := range typeArgs {
		if idx > 0 {
			builder.WriteByte(',')
		}

		writeKeyType(builder, arg)
	}

	builder.WriteByte('>')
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
	case sema.TypeBool:
		return "bool", true
	case sema.TypeInt:
		return strings.ToLower(typ.IntKind.String()), true
	case sema.TypeFloat:
		return strings.ToLower(typ.FloatKind.String()), true
	case sema.TypeFunc:
		return "fn", true
	case sema.TypeSlice, sema.TypeArray, sema.TypePointer, sema.TypeStruct, sema.TypeEnum,
		sema.TypeDistinct, sema.TypeInvalid, sema.TypeTypeParam, sema.TypeTrait, sema.TypeModule, sema.TypeMeta:
		return "", false
	}

	return "", false
}

func mangleCompositeType(typ *sema.Type) string {
	switch typ.Kind {
	case sema.TypeSlice:
		return mangleSliceType(typ)
	case sema.TypeArray:
		return "arr_" + strconv.FormatUint(typ.ArrayLen, 10) + "_" + mangleType(typ.ArrayElem)
	case sema.TypePointer:
		return manglePointerType(typ)
	case sema.TypeStruct:
		return mangleStructType(typ.Struct)
	case sema.TypeEnum:
		return mangleEnumType(typ.Enum)
	case sema.TypeDistinct:
		return "dist_" + sanitizeIdent(typ.Name)
	case sema.TypeInvalid, sema.TypeVoid, sema.TypeBool, sema.TypeInt, sema.TypeFloat,
		sema.TypeFunc, sema.TypeTypeParam, sema.TypeTrait, sema.TypeModule, sema.TypeMeta:
		return sanitizeIdent(typ.String())
	}

	return sanitizeIdent(typ.String())
}

func mangleSliceType(typ *sema.Type) string {
	if typ.SliceConst {
		return "cslice_" + mangleType(typ.SliceElem)
	}

	return "slice_" + mangleType(typ.SliceElem)
}

func manglePointerType(typ *sema.Type) string {
	if typ.PtrConst {
		return "cptr_" + mangleType(typ.PtrElem)
	}

	return "ptr_" + mangleType(typ.PtrElem)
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
