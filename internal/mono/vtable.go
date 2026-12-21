package mono

import (
	"fmt"
	"strings"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/sema"
)

func (col *collector) resolveDynCoercion(inst *Instance, expr ast.Expr, rawDst *sema.Type) error {
	dstType := inst.ResolveType(col.prog.Types, rawDst)
	if dstType == nil || !dstType.IsDynPointer() || dstType.PtrElem.DynTrait == nil {
		return nil
	}

	rawSrc := inst.Module.Info.ExprTypes[expr]

	srcType := inst.ResolveType(col.prog.Types, rawSrc)
	if srcType == nil || !srcType.IsSinglePointer() || srcType.IsDynPointer() {
		return nil
	}

	vtable, err := col.ensureVTable(srcType.PtrElem, dstType.PtrElem.DynTrait)
	if err != nil {
		return err
	}

	inst.DynCoercions[expr] = vtable.Symbol

	return nil
}

func (col *collector) ensureVTable(concrete *sema.Type, dynInfo *sema.DynTraitInfo) (*VTableInfo, error) {
	if concrete == nil || dynInfo == nil || dynInfo.Trait == nil {
		return nil, fmt.Errorf("%w: invalid vtable target", ErrInvariant)
	}

	var keyBuf strings.Builder

	writeKeyType(&keyBuf, concrete)
	keyBuf.WriteString("|dyn:")
	keyBuf.WriteString(mangleDynTraitType(dynInfo))
	key := keyBuf.String()

	if existing, ok := col.vtableMap[key]; ok {
		return existing, nil
	}

	symName := linkNamePrefix + "vtable__" + mangleType(concrete) + "__as__" + mangleDynTraitType(dynInfo)
	symName = col.deduplicateLinkName(symName)

	entries := sema.CollectDynMethods(dynInfo.Trait)
	methods := make([]InstanceID, 0, len(entries))

	vtable := &VTableInfo{
		Symbol:       symName,
		ConcreteType: concrete,
		Trait:        dynInfo.Trait,
		Methods:      nil,
	}
	col.vtableMap[key] = vtable

	for _, entry := range entries {
		calleeID, err := col.resolveVTableMethod(concrete, dynInfo, entry)
		if err != nil {
			return nil, err
		}

		methods = append(methods, calleeID)
	}

	vtable.Methods = methods
	col.unit.VTables = append(col.unit.VTables, vtable)

	return vtable, nil
}

func (col *collector) resolveVTableMethod(
	concrete *sema.Type,
	dynInfo *sema.DynTraitInfo,
	entry sema.DynMethodEntry,
) (InstanceID, error) {
	var traitArgs []*sema.Type
	if entry.Trait == dynInfo.Trait {
		traitArgs = dynInfo.TypeArgs
	}

	impl, implBindings := col.lookupTraitImplForMethodWithArgs(entry.Trait, traitArgs, concrete, entry.Method.Name)
	if impl == nil {
		return NoInstanceID, fmt.Errorf(
			"%w: no impl of trait `%s` for `%s` (vtable method `%s`)",
			ErrInvariant, entry.Trait.Name, concrete.String(), entry.Method.Name,
		)
	}

	methodSym := impl.Methods[entry.Method.Name]
	if methodSym == nil {
		return NoInstanceID, fmt.Errorf(
			"%w: impl `%s` for `%s` missing vtable method `%s`",
			ErrInvariant, entry.Trait.Name, concrete.String(), entry.Method.Name,
		)
	}

	return col.ensureInstance(methodSym, nil, implBindings)
}
