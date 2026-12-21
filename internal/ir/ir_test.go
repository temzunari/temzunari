package ir_test

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/ir"
	"github.com/temzunari/temzunari/internal/layout"
	"github.com/temzunari/temzunari/internal/mir"
	"github.com/temzunari/temzunari/internal/mono"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
	"github.com/temzunari/temzunari/internal/target"
)

const testEntryModule = "main"

func analyzeHelloForIR(t *testing.T) *sema.Program {
	t.Helper()

	helloDir := filepath.Join("..", "..", "e2e", "hello")

	root, err := os.OpenRoot(helloDir)
	if err != nil {
		t.Fatalf("open hello dir: %v", err)
	}

	defer func() {
		closeErr := root.Close()
		if closeErr != nil {
			t.Errorf("close hello dir: %v", closeErr)
		}
	}()

	content, err := root.ReadFile("hello.tmznr")
	if err != nil {
		t.Fatalf("read hello.tmznr: %v", err)
	}

	fileSet := source.NewFileSet()
	srcFile := fileSet.Add(filepath.Join(helloDir, "hello.tmznr"), string(content))
	bag := diag.NewBag()

	tree, err := parser.Parse(srcFile, bag)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}

	astFile, err := ast.Lower(tree, bag)
	if err != nil {
		t.Fatalf("lower failed: %v", err)
	}

	semaProg, err := sema.AnalyzeFile(fileSet, astFile, bag, sema.Options{
		Loader:          sema.NewFSLoader(helloDir),
		EntryModulePath: testEntryModule,
		RequireMain:     true,
		Target:          target.LinuxAMD64(),
		AllowUnused:     false,
		TestMode:        false,
	})
	if err != nil {
		t.Fatalf("analyze failed: %v", err)
	}

	if bag.HasErrors() {
		t.Fatalf("unexpected diagnostics: %v", bag.Diagnostics())
	}

	return semaProg
}

func buildHelloSSA(t *testing.T, mode mir.BuildMode) *ir.Module {
	t.Helper()

	semaProg := analyzeHelloForIR(t)

	unit, err := mono.Collect(semaProg)
	if err != nil {
		t.Fatalf("mono.Collect failed: %v", err)
	}

	engine := layout.NewEngine(layout.TargetLinuxAMD64())

	mirProg, err := mir.Build(unit, engine, mode)
	if err != nil {
		t.Fatalf("mir.Build failed: %v", err)
	}

	mod, err := ir.LowerFromMIR(mirProg, engine)
	if err != nil {
		t.Fatalf("ir.LowerFromMIR failed: %v", err)
	}

	return mod
}

func TestLowerAndVerifyHelloWorldSSA(t *testing.T) {
	t.Parallel()

	for _, mode := range []mir.BuildMode{mir.ModeDebug, mir.ModeReleaseSafe, mir.ModeReleaseFast} {
		mod := buildHelloSSA(t, mode)

		err := ir.Verify(mod)
		if err != nil {
			t.Fatalf("mode %s: ir.Verify failed: %v\n%s", mode.String(), err, ir.Format(mod))
		}

		text := ir.Format(mod)
		if !strings.Contains(text, "func tmznr__main__main") {
			t.Fatalf("mode %s: missing main function in SSA dump:\n%s", mode.String(), text)
		}

		if !strings.Contains(text, "hello world") {
			t.Fatalf("mode %s: missing rodata string in SSA dump:\n%s", mode.String(), text)
		}
	}
}

func makeTestInst(op ir.Op, typ ir.Type, res ir.ValueID, args []ir.ValueID) ir.Inst {
	return ir.Inst{
		ID:           ir.NoInstID,
		Op:           op,
		Type:         typ,
		Result:       res,
		ExtraResults: nil,
		Args:         args,
		CallArgABI:   nil,
		ImmInt:       0,
		CmpPred:      ir.CmpEq,
		Signed:       false,
		IsTailCall:   false,
		Target:       ir.NoBlockID,
		TargetArgs:   nil,
		ElseTarget:   ir.NoBlockID,
		ElseArgs:     nil,
		SwitchCases:  nil,
		Callee:       0,
		RuntimeSym:   "",
		DataID:       ir.NoDataID,
		SlotID:       0,
	}
}

func TestVerifyRejectsDominanceViolation(t *testing.T) {
	t.Parallel()

	mod := ir.NewModule()
	badFunc := &ir.Func{
		ID:          0,
		LinkName:    "bad_dom",
		DisplayName: "bad_dom",
		IsExtern:    false,
		IsVariadic:  false,
		ParamTypes:  []ir.Type{ir.TypeI8},
		ParamABI:    nil,
		ReturnTypes: []ir.Type{ir.TypeI64},
		EntryBlock:  0,
		Blocks:      nil,
		Insts:       nil,
		Values:      nil,
		StackSlots:  nil,
	}
	mod.Funcs = append(mod.Funcs, badFunc)

	entry := badFunc.NewBlock()
	left := badFunc.NewBlock()
	right := badFunc.NewBlock()

	cond := badFunc.NewBlockParam(entry, ir.TypeI8)
	branch := makeTestInst(ir.OpBranch, ir.TypeVoid, ir.NoValueID, []ir.ValueID{cond})
	branch.Target = left
	branch.ElseTarget = right
	badFunc.AppendInst(entry, branch)

	leftVal := badFunc.NewValue(ir.TypeI64, left, ir.NoInstID)
	constInst := makeTestInst(ir.OpConstInt, ir.TypeI64, leftVal, nil)
	constInst.ImmInt = 1
	badFunc.AppendInst(left, constInst)
	badFunc.AppendInst(left, makeTestInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, []ir.ValueID{leftVal}))

	// Illegal use of leftVal in right block (left does not dominate right).
	badFunc.AppendInst(right, makeTestInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, []ir.ValueID{leftVal}))

	err := ir.Verify(mod)
	if !errors.Is(err, ir.ErrVerify) {
		t.Fatalf("expected ErrVerify for dominance violation, got %v", err)
	}
}

func TestVerifyRejectsBrokenArityDataIDAndDefMetadata(t *testing.T) {
	t.Parallel()

	t.Run("bad_checked_arith_data_id", func(t *testing.T) {
		t.Parallel()

		mod := buildHelloSSA(t, mir.ModeDebug)
		found := false

		for _, fn := range mod.Funcs {
			for instIdx := range fn.Insts {
				if fn.Insts[instIdx].Op == ir.OpCheckedAdd || fn.Insts[instIdx].Op == ir.OpCheckedSub {
					fn.Insts[instIdx].DataID = 9999
					found = true

					break
				}
			}

			if found {
				break
			}
		}

		if !found {
			t.Fatal("expected at least one checked arith instruction in hello world debug IR")
		}

		err := ir.Verify(mod)
		if !errors.Is(err, ir.ErrVerify) {
			t.Fatalf("expected ErrVerify for bad DataID, got %v", err)
		}
	})

	t.Run("corrupted_def_block_metadata", func(t *testing.T) {
		t.Parallel()

		mod := buildHelloSSA(t, mir.ModeDebug)
		entryFunc := mod.Funcs[mod.EntryFunc]

		if len(entryFunc.Values) == 0 {
			t.Fatal("expected values in entry func")
		}

		entryFunc.Values[0].DefBlock = ir.NoBlockID

		err := ir.Verify(mod)
		if !errors.Is(err, ir.ErrVerify) {
			t.Fatalf("expected ErrVerify for corrupted DefBlock, got %v", err)
		}
	})
}

func TestLowerAndVerifyAllE2ESSA(t *testing.T) {
	t.Parallel()

	e2eRoot := filepath.Join("..", "..", "e2e")

	root, err := os.OpenRoot(e2eRoot)
	if err != nil {
		t.Fatalf("open e2e root: %v", err)
	}

	defer func() { _ = root.Close() }()

	walkErr := filepath.WalkDir(e2eRoot, func(path string, entry fs.DirEntry, stepErr error) error {
		if stepErr != nil || entry.IsDir() || !strings.HasSuffix(entry.Name(), ".tmznr") {
			return stepErr
		}

		rel, relErr := filepath.Rel(e2eRoot, path)
		if relErr != nil {
			return fmt.Errorf("relative path %s: %w", path, relErr)
		}

		data, readErr := root.ReadFile(rel)
		if readErr != nil {
			return fmt.Errorf("read %s: %w", rel, readErr)
		}

		src := string(data)
		if !isRunnableE2ESource(src) {
			return nil
		}

		relSlash := filepath.ToSlash(rel)
		t.Run(relSlash, func(t *testing.T) {
			t.Parallel()
			lowerAndVerifyE2EFile(t, path, src)
		})

		return nil
	})
	if walkErr != nil {
		t.Fatalf("walk e2e: %v", walkErr)
	}
}

func isRunnableE2ESource(src string) bool {
	if strings.Contains(src, "// CompileError:") {
		return false
	}

	return strings.Contains(src, "// Output:") || strings.Contains(src, "// Trap:")
}

func lowerAndVerifyE2EFile(t *testing.T, path, src string) {
	t.Helper()

	unit := collectE2EMonoUnit(t, path, src)
	engine := layout.NewEngine(layout.TargetLinuxAMD64())
	isTrapSample := strings.Contains(src, "// Trap:")

	for _, mode := range []mir.BuildMode{mir.ModeDebug, mir.ModeReleaseSafe, mir.ModeReleaseFast} {
		verifyE2EMode(t, unit, engine, mode, isTrapSample)
	}
}

func collectE2EMonoUnit(t *testing.T, path, src string) *mono.Unit {
	t.Helper()

	fileSet := source.NewFileSet()
	srcFile := fileSet.Add(path, src)
	bag := diag.NewBag()

	tree, parseErr := parser.Parse(srcFile, bag)
	if parseErr != nil {
		t.Fatalf("parse: %v", parseErr)
	}

	astFile, lowerErr := ast.Lower(tree, bag)
	if lowerErr != nil {
		t.Fatalf("lower: %v", lowerErr)
	}

	semaProg, semaErr := sema.AnalyzeFile(fileSet, astFile, bag, sema.Options{
		Loader:          sema.NewFSLoader(filepath.Dir(path)),
		EntryModulePath: testEntryModule,
		RequireMain:     true,
		Target:          target.LinuxAMD64(),
		AllowUnused:     false,
		TestMode:        false,
	})
	if semaErr != nil || bag.HasErrors() {
		t.Fatalf("sema failed: err=%v diags=%v", semaErr, bag.Diagnostics())
	}

	unit, monoErr := mono.Collect(semaProg)
	if monoErr != nil {
		t.Fatalf("mono.Collect: %v", monoErr)
	}

	return unit
}

func verifyE2EMode(
	t *testing.T,
	unit *mono.Unit,
	engine *layout.Engine,
	mode mir.BuildMode,
	isTrapSample bool,
) {
	t.Helper()

	unoptMod, optMod := lowerAndOptimizeE2E(t, unit, engine, mode)

	if moduleHasExternFuncs(unoptMod) || moduleEntryNeedsArgs(unoptMod) || (isTrapSample && mode == mir.ModeReleaseFast) {
		return
	}

	unoptRes, runErr := newIRInterpreter(unoptMod).run()
	if errors.Is(runErr, errInterpUnsupportedSyscall) {
		return
	}

	if runErr != nil {
		t.Fatalf("mode %s interp unopt: %v", mode.String(), runErr)
	}

	optRes, runOptErr := newIRInterpreter(optMod).run()
	if errors.Is(runOptErr, errInterpUnsupportedSyscall) {
		return
	}

	if runOptErr != nil {
		t.Fatalf("mode %s interp opt: %v", mode.String(), runOptErr)
	}

	compareExecResults(t, mode.String(), unoptRes, optRes)
}

func lowerAndOptimizeE2E(
	t *testing.T,
	unit *mono.Unit,
	engine *layout.Engine,
	mode mir.BuildMode,
) (*ir.Module, *ir.Module) {
	t.Helper()

	mirProg, mirErr := mir.Build(unit, engine, mode)
	if mirErr != nil {
		t.Fatalf("mode %s mir.Build: %v", mode.String(), mirErr)
	}

	unoptMod, irErr := ir.LowerFromMIR(mirProg, engine)
	if irErr != nil {
		t.Fatalf("mode %s ir.LowerFromMIR: %v", mode.String(), irErr)
	}

	verifyErr := ir.Verify(unoptMod)
	if verifyErr != nil {
		t.Fatalf("mode %s unopt ir.Verify: %v\n%s", mode.String(), verifyErr, ir.Format(unoptMod))
	}

	optMod, optLowerErr := ir.LowerFromMIR(mirProg, engine)
	if optLowerErr != nil {
		t.Fatalf("mode %s ir.LowerFromMIR (opt): %v", mode.String(), optLowerErr)
	}

	optErr := ir.OptimizeAndVerifyPerPass(optMod, ir.OptRelease)
	if optErr != nil {
		t.Fatalf("mode %s ir.OptimizeAndVerifyPerPass: %v\n%s", mode.String(), optErr, ir.Format(optMod))
	}

	return unoptMod, optMod
}
