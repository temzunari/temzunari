// Package mono performs reachability-based monomorphization of a type-checked sema.Program,
// collecting all concrete function and trait method instances reachable from `main`
// and assigning deterministic ELF-safe link names.
package mono

import (
	"errors"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/sema"
)

// InstanceID uniquely identifies a concrete monomorphized function instance within a Unit.
type InstanceID uint32

// NoInstanceID indicates the absence of a monomorphized function target.
const NoInstanceID InstanceID = ^InstanceID(0)

var (
	// ErrNilProgram indicates Collect received a nil *sema.Program.
	ErrNilProgram = errors.New("mono.Collect requires a non-nil sema.Program")
	// ErrMissingMain indicates the entry module does not define `function main()`.
	ErrMissingMain = errors.New("entry module does not define `function main()`")
	// ErrInvariant indicates an unexpected semantic invariant violation during monomorphization.
	ErrInvariant = errors.New("monomorphization invariant violated")
)

// ResolvedCall records the concrete monomorphized target for an AST CallExpr inside an Instance.
type ResolvedCall struct {
	Kind        sema.CallKind
	Callee      InstanceID
	Builtin     sema.BuiltinID
	TypeArgs    []*sema.Type
	TargetType  *sema.Type
	ReturnType  *sema.Type
	EnumVariant *sema.VariantInfo
	Trait       *sema.TraitInfo
	TraitMethod string
	Receiver    ast.Expr
	AutoAddr    bool
	AutoDeref   bool
}

// VTableInfo describes a compiler-generated vtable for coercing a concrete type to `*dyn Trait`.
type VTableInfo struct {
	Symbol       string
	ConcreteType *sema.Type
	Trait        *sema.TraitInfo
	Methods      []InstanceID
}

// Instance represents a single concrete function, inherent method, or trait method instantiation.
type Instance struct {
	ID           InstanceID
	LinkName     string
	DisplayName  string
	Module       *sema.Module
	FuncInfo     *sema.FuncInfo
	IsExtern     bool
	IsVariadic   bool
	ExternSymbol string
	TypeArgs     []*sema.Type
	TypeBindings map[*sema.Type]*sema.Type
	ParamTypes   []*sema.Type
	CaptureTypes []*sema.Type
	ReturnType   *sema.Type
	Calls         map[*ast.CallExpr]ResolvedCall
	FuncValues    map[ast.Expr]InstanceID
	ForInNext     map[*ast.ForInStmt]InstanceID
	TraitOps      map[*ast.BinaryExpr]ResolvedCall
	TryFromCalls  map[*ast.TryExpr]ResolvedCall
	IndexCalls    map[*ast.IndexExpr]ResolvedCall
	IndexMutCalls map[*ast.IndexExpr]ResolvedCall
	DynCoercions  map[ast.Expr]string
}

// Body returns the AST BlockStmt body of inst, or nil if unavailable.
func (inst *Instance) Body() *ast.BlockStmt {
	if inst == nil || inst.FuncInfo == nil {
		return nil
	}

	if inst.FuncInfo.IsClosure && inst.FuncInfo.ClosureLit != nil {
		return inst.FuncInfo.ClosureLit.Body
	}

	if inst.FuncInfo.Decl != nil {
		return inst.FuncInfo.Decl.Body
	}

	return nil
}

// ResolveType substitutes inst's generic type bindings into typ using types.
func (inst *Instance) ResolveType(types *sema.TypeTable, typ *sema.Type) *sema.Type {
	if typ == nil || inst == nil || len(inst.TypeBindings) == 0 {
		return typ
	}

	return types.Substitute(typ, inst.TypeBindings)
}

// Unit is the complete set of reachable monomorphized functions and globals for a Program.
type Unit struct {
	Program            *sema.Program
	Entry              InstanceID
	Instances          []*Instance
	VTables            []*VTableInfo
	Globals            []*sema.Symbol
	AsmImports         []*sema.AsmImportInfo
	GlobalCalls        map[*ast.CallExpr]ResolvedCall
	GlobalFuncValues   map[ast.Expr]InstanceID
	GlobalForInNext    map[*ast.ForInStmt]InstanceID
	GlobalTraitOps     map[*ast.BinaryExpr]ResolvedCall
	GlobalTryFromCalls map[*ast.TryExpr]ResolvedCall
	GlobalIndexCalls   map[*ast.IndexExpr]ResolvedCall
	GlobalIndexMutCalls map[*ast.IndexExpr]ResolvedCall
	GlobalDynCoercions map[ast.Expr]string
}

// EntryInstance returns the concrete `main` Instance, or nil if unavailable.
func (unit *Unit) EntryInstance() *Instance {
	if unit == nil || int(unit.Entry) >= len(unit.Instances) {
		return nil
	}

	return unit.Instances[unit.Entry]
}
