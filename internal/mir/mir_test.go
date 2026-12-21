package mir_test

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
	"github.com/temzunari/temzunari/internal/layout"
	"github.com/temzunari/temzunari/internal/mir"
	"github.com/temzunari/temzunari/internal/mono"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
	"github.com/temzunari/temzunari/internal/target"
)

func readHelloSource(t *testing.T) (string, string) {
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

	return helloDir, string(content)
}

func buildHelloMIR(t *testing.T, mode mir.BuildMode) *mir.Program {
	t.Helper()

	helloDir, content := readHelloSource(t)
	helloPath := filepath.Join(helloDir, "hello.tmznr")
	fileSet := source.NewFileSet()
	srcFile := fileSet.Add(helloPath, content)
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
		EntryModulePath: "main",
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

	unit, err := mono.Collect(semaProg)
	if err != nil {
		t.Fatalf("mono.Collect failed: %v", err)
	}

	engine := layout.NewEngine(layout.TargetLinuxAMD64())

	prog, err := mir.Build(unit, engine, mode)
	if err != nil {
		t.Fatalf("mir.Build failed: %v", err)
	}

	return prog
}

func TestBuildAndVerifyHelloWorldMIR(t *testing.T) {
	t.Parallel()

	for _, mode := range []mir.BuildMode{mir.ModeDebug, mir.ModeReleaseSafe, mir.ModeReleaseFast} {
		prog := buildHelloMIR(t, mode)

		err := mir.Verify(prog)
		if err != nil {
			t.Fatalf("mode %s: mir.Verify failed: %v", mode.String(), err)
		}

		text := mir.Format(prog)
		if !strings.Contains(text, "fn tmznr__main__main") {
			t.Fatalf("mode %s: missing main function in MIR dump:\n%s", mode.String(), text)
		}

		hasAssert := strings.Contains(text, "assert ")
		if mode.ChecksEnabled() && !hasAssert {
			t.Fatalf("mode %s: expected safety assertions in MIR dump", mode.String())
		}

		if !mode.ChecksEnabled() && hasAssert {
			t.Fatalf("mode %s: unexpected safety assertions in release-fast MIR dump", mode.String())
		}
	}
}

func TestVerifyRejectsUnterminatedBlock(t *testing.T) {
	t.Parallel()

	prog := buildHelloMIR(t, mir.ModeDebug)
	prog.Funcs[0].Blocks[0].Term.Kind = mir.TermInvalid

	err := mir.Verify(prog)
	if !errors.Is(err, mir.ErrVerify) {
		t.Fatalf("expected ErrVerify, got %v", err)
	}
}

func testZeroRvalue(kind mir.RvalueKind, resType *sema.Type) mir.Rvalue {
	return mir.Rvalue{
		Kind:       kind,
		Operand:    mir.ZeroOperand(resType),
		LHS:        mir.ZeroOperand(nil),
		RHS:        mir.ZeroOperand(nil),
		Low:        mir.ZeroOperand(nil),
		High:       mir.ZeroOperand(nil),
		Place:      mir.LocalPlace(0),
		BinOp:      0,
		UnOp:       0,
		CastKind:   mir.CastIntWiden,
		VariantTag: 0,
		FuncID:     0,
		Checked:    false,
		Operands:   nil,
		DynVTable:  "",
		ResultType: resType,
	}
}

func TestVerifyRejectsInvalidGlobalAndAddrTaken(t *testing.T) {
	t.Parallel()

	t.Run("out_of_range_global", func(t *testing.T) {
		t.Parallel()

		prog := buildHelloMIR(t, mir.ModeDebug)
		prog.Funcs[0].Blocks[0].Stmts = append(prog.Funcs[0].Blocks[0].Stmts, mir.Stmt{
			Kind:  mir.StmtAssign,
			Dst:   mir.GlobalPlace(999),
			Value: testZeroRvalue(mir.RvalueUse, prog.Funcs[0].Locals[0].Type),
			Span:  source.Span{File: 0, Start: 0, End: 0},
		})

		err := mir.Verify(prog)
		if !errors.Is(err, mir.ErrVerify) {
			t.Fatalf("expected ErrVerify for invalid global, got %v", err)
		}
	})

	t.Run("addr_of_without_addr_taken", func(t *testing.T) {
		t.Parallel()

		prog := buildHelloMIR(t, mir.ModeDebug)
		for _, mirFunc := range prog.Funcs {
			for idx := range mirFunc.Locals {
				mirFunc.Locals[idx].AddrTaken = false
			}
		}

		prog.Funcs[0].Blocks[0].Stmts = append(prog.Funcs[0].Blocks[0].Stmts, mir.Stmt{
			Kind:  mir.StmtAssign,
			Dst:   mir.LocalPlace(0),
			Value: testZeroRvalue(mir.RvalueAddrOf, prog.Funcs[0].Locals[0].Type),
			Span:  source.Span{File: 0, Start: 0, End: 0},
		})

		err := mir.Verify(prog)
		if !errors.Is(err, mir.ErrVerify) {
			t.Fatalf("expected ErrVerify when AddrTaken is cleared, got %v", err)
		}
	})
}

func shouldRunE2EMIRTest(src string) bool {
	if strings.Contains(src, "// CompileError:") {
		return false
	}

	return strings.Contains(src, "// Output:") || strings.Contains(src, "// Trap:")
}

func buildAndVerifyE2EFile(t *testing.T, path, src string) {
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
		EntryModulePath: "main",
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

	engine := layout.NewEngine(layout.TargetLinuxAMD64())

	for _, mode := range []mir.BuildMode{mir.ModeDebug, mir.ModeReleaseSafe, mir.ModeReleaseFast} {
		mirProg, mirErr := mir.Build(unit, engine, mode)
		if mirErr != nil {
			t.Fatalf("mode %s mir.Build: %v", mode.String(), mirErr)
		}

		verifyErr := mir.Verify(mirProg)
		if verifyErr != nil {
			t.Fatalf("mode %s mir.Verify: %v\n%s", mode.String(), verifyErr, mir.Format(mirProg))
		}
	}
}

func TestBuildAndVerifyAllE2EMIR(t *testing.T) {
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
			return fmt.Errorf("relative path for %s: %w", path, relErr)
		}

		data, readErr := root.ReadFile(rel)
		if readErr != nil {
			return fmt.Errorf("read %s: %w", rel, readErr)
		}

		src := string(data)
		if !shouldRunE2EMIRTest(src) {
			return nil
		}

		relSlash := filepath.ToSlash(rel)
		t.Run(relSlash, func(t *testing.T) {
			t.Parallel()
			buildAndVerifyE2EFile(t, path, src)
		})

		return nil
	})
	if walkErr != nil {
		t.Fatalf("walk e2e: %v", walkErr)
	}
}
