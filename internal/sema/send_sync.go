package sema

type markerVisitKey struct {
	typ      *Type
	wantSend bool
}

// isTypeSend reports whether typ can be safely transferred across OS thread boundaries.
func (state *analyzer) isTypeSend(typ *Type) bool {
	return state.checkAutoMarkerTrait(typ, true, make(map[markerVisitKey]bool))
}

// isTypeSync reports whether `&typ` (`*const T`) can be safely shared across OS thread boundaries.
func (state *analyzer) isTypeSync(typ *Type) bool {
	return state.checkAutoMarkerTrait(typ, false, make(map[markerVisitKey]bool))
}

func (state *analyzer) autoMarkerTrait(wantSend bool) *TraitInfo {
	builtins := state.program.BuiltinTraits
	if builtins == nil {
		return nil
	}

	if wantSend {
		return builtins.Send
	}

	return builtins.Sync
}

func (state *analyzer) checkAutoMarkerTrait(typ *Type, wantSend bool, visited map[markerVisitKey]bool) bool {
	key := markerVisitKey{typ: typ, wantSend: wantSend}
	if typ == nil || typ.IsInvalid() || visited[key] {
		return true
	}

	visited[key] = true

	targetTrait := state.autoMarkerTrait(wantSend)
	if targetTrait != nil {
		if impl, _ := state.program.LookupTraitImpl(targetTrait, typ); impl != nil {
			return true
		}
	}

	return state.checkAutoMarkerByKind(typ, wantSend, targetTrait, visited)
}

func (state *analyzer) checkAutoMarkerByKind(
	typ *Type,
	wantSend bool,
	targetTrait *TraitInfo,
	visited map[markerVisitKey]bool,
) bool {
	switch typ.Kind {
	case TypeVoid, TypeNever, TypeBool, TypeInt, TypeFloat, TypeConstVal:
		return true
	case TypeTypeParam:
		return targetTrait != nil && state.typeParamHasTrait(typ, targetTrait)
	case TypePointer:
		// Raw pointers (`*T`, `*const T`, `[*]T`, `*dyn Trait`) are neither Send nor Sync by default.
		return false
	case TypeSlice:
		return state.checkAutoMarkerSlice(typ, visited)
	case TypeArray:
		return state.checkAutoMarkerTrait(typ.ArrayElem, wantSend, visited)
	case TypeFunc, TypeDistinct, TypeStruct, TypeEnum:
		return state.checkAutoMarkerComposite(typ, wantSend, visited)
	case TypeInvalid, TypeTrait, TypeDynTrait, TypeModule, TypeMeta:
		return false
	}

	return false
}

func (state *analyzer) checkAutoMarkerSlice(typ *Type, visited map[markerVisitKey]bool) bool {
	// Immutable slices (`[]const T`) are shared views and require `T: Sync`.
	// Mutable slices (`[]T`) are copyable/aliasable without borrow exclusivity,
	// so transferring or sharing them across threads requires `T: Send && T: Sync`.
	if typ.SliceConst {
		return state.checkAutoMarkerTrait(typ.SliceElem, false, visited)
	}

	return state.checkAutoMarkerTrait(typ.SliceElem, true, visited) &&
		state.checkAutoMarkerTrait(typ.SliceElem, false, visited)
}

func (state *analyzer) checkAutoMarkerComposite(typ *Type, wantSend bool, visited map[markerVisitKey]bool) bool {
	switch typ.Kind {
	case TypeFunc:
		return state.checkAutoMarkerFunc(typ.Func, wantSend, visited)
	case TypeDistinct:
		return typ.Distinct == nil || state.checkAutoMarkerTrait(typ.Distinct.Underlying, wantSend, visited)
	case TypeStruct:
		return state.checkAutoMarkerStruct(typ.Struct, wantSend, visited)
	case TypeEnum:
		return state.checkAutoMarkerEnum(typ.Enum, wantSend, visited)
	case TypeInvalid, TypeVoid, TypeNever, TypeBool, TypeInt, TypeFloat, TypeSlice, TypeArray,
		TypePointer, TypeTypeParam, TypeTrait, TypeDynTrait, TypeConstVal, TypeModule, TypeMeta:
		return false
	}

	return false
}

func (state *analyzer) checkAutoMarkerFunc(fnInfo *FuncTypeInfo, wantSend bool, visited map[markerVisitKey]bool) bool {
	if fnInfo == nil || !fnInfo.IsClosure {
		return true
	}

	for _, capInfo := range fnInfo.Captures {
		if capInfo != nil && !state.checkAutoMarkerTrait(capInfo.Type, wantSend, visited) {
			return false
		}
	}

	return true
}

func (state *analyzer) checkAutoMarkerStruct(info *StructInfo, wantSend bool, visited map[markerVisitKey]bool) bool {
	if info == nil {
		return true
	}

	// `UnsafeCell<T>` is `!Sync` (ADR-07), while `Send` delegates to `T`.
	if !wantSend && info.Module == BuiltinModuleID && info.Name == typeNameUnsafeCell {
		return false
	}

	for _, field := range info.Fields {
		if !state.checkAutoMarkerTrait(field.Type, wantSend, visited) {
			return false
		}
	}

	return true
}

func (state *analyzer) checkAutoMarkerEnum(info *EnumInfo, wantSend bool, visited map[markerVisitKey]bool) bool {
	if info == nil {
		return true
	}

	for _, variant := range info.Variants {
		for _, field := range variant.Fields {
			if !state.checkAutoMarkerTrait(field.Type, wantSend, visited) {
				return false
			}
		}
	}

	return true
}
