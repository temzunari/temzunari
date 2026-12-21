package layout_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/layout"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
	"github.com/temzunari/temzunari/internal/target"
)

func FuzzLayout(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7})
	f.Add([]byte{1, 0, 8, 2, 9, 3, 10})
	f.Add([]byte{4, 4, 4, 4, 0, 1})
	f.Add([]byte{7, 6, 5, 4, 3, 2, 1, 0})

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) == 0 {
			return
		}

		src := buildFuzzLayoutSource(data)
		prog := analyzeFuzzLayoutSource(src)

		if prog == nil {
			return
		}

		engine := layout.NewEngine(layout.TargetLinuxAMD64())
		verifyFuzzModuleLayouts(t, engine, prog)
	})
}

func buildFuzzLayoutSource(data []byte) string {
	const (
		maxFields    = 6
		maxArrayLen  = 4
		primTypeCnt  = 11
		cAttrFlagBit = 0x80
	)

	prims := [primTypeCnt]string{
		"Bool", "Byte", "Int8", "Int16", "Int32", "Int64",
		"UInt8", "UInt16", "UInt32", "UInt64", "Float64",
	}

	var builder strings.Builder

	if data[0]&cAttrFlagBit != 0 {
		builder.WriteString("#[layout(c)]\n")
	}

	builder.WriteString("type S struct {\n")

	fieldCount := int(data[0]%maxFields) + 1
	for idx := range fieldCount {
		selector := data[idx%len(data)]
		typName := prims[int(selector)%primTypeCnt]

		if selector&0x40 != 0 {
			arrLen := int((selector>>2)%maxArrayLen) + 1
			typName = "[" + strconv.Itoa(arrLen) + "usize]" + typName
		}

		builder.WriteString("    f")
		builder.WriteString(strconv.Itoa(idx))
		builder.WriteString(": ")
		builder.WriteString(typName)
		builder.WriteString("\n")
	}

	builder.WriteString("}\n\ntype E enum {\n    Unit,\n    Wrap(S),\n    Val(Int32)\n}\n")
	builder.WriteString("function main() {}\n")

	return builder.String()
}

func analyzeFuzzLayoutSource(src string) *sema.Program {
	fileSet := source.NewFileSet()
	srcFile := fileSet.Add("layout_fuzz.tmznr", src)
	bag := diag.NewBag()

	tree, err := parser.Parse(srcFile, bag)
	if err != nil || tree == nil {
		return nil
	}

	astFile, err := ast.Lower(tree, bag)
	if err != nil || astFile == nil {
		return nil
	}

	prog, err := sema.AnalyzeFile(fileSet, astFile, bag, sema.Options{
		Loader:          nil,
		EntryModulePath: "main",
		RequireMain:     false,
		Target:          target.LinuxAMD64(),
		AllowUnused:     false,
		TestMode:        false,
	})
	if err != nil || bag.HasErrors() {
		return nil
	}

	return prog
}

func verifyFuzzModuleLayouts(t *testing.T, engine *layout.Engine, prog *sema.Program) {
	t.Helper()

	for _, mod := range prog.Modules {
		if mod == nil {
			continue
		}

		for _, decl := range mod.TypeDecls {
			if decl == nil || decl.Type == nil {
				continue
			}

			tLayout, err := engine.LayoutOf(decl.Type)
			if err != nil {
				t.Fatalf("LayoutOf(%s) failed: %v", decl.Name, err)
			}

			verifyLayoutInvariants(t, decl.Name, tLayout)

			_, abiErr := engine.ClassifySysVAMD64(decl.Type)
			if abiErr != nil {
				t.Fatalf("ClassifySysVAMD64(%s) failed: %v", decl.Name, abiErr)
			}
		}
	}
}

func verifyLayoutInvariants(t *testing.T, name string, tLayout *layout.TypeLayout) {
	t.Helper()

	if tLayout.Align == 0 || (tLayout.Align&(tLayout.Align-1)) != 0 {
		t.Fatalf("type %s has non-power-of-two align %d", name, tLayout.Align)
	}

	if tLayout.Size%tLayout.Align != 0 {
		t.Fatalf("type %s size %d not multiple of align %d", name, tLayout.Size, tLayout.Align)
	}

	for _, field := range tLayout.Fields {
		if field.Align > 0 && field.Offset%field.Align != 0 {
			t.Fatalf("type %s field %s offset %d misaligned for align %d", name, field.Name, field.Offset, field.Align)
		}

		if field.Offset+field.Size > tLayout.Size {
			t.Fatalf(
				"type %s field %s [%d..%d) exceeds size %d",
				name, field.Name, field.Offset, field.Offset+field.Size, tLayout.Size,
			)
		}
	}
}
