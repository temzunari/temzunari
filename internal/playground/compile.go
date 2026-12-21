// Package playground provides a pure in-memory Temzunari -> wasm32-wasi compilation bridge
// compiled to WebAssembly (`GOOS=js GOARCH=wasm`) for the server-free browser Playground.
package playground

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/codegen/wasm"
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

const playgroundSchemaVersion = 1

// Result is the structured JSON output returned to the browser Playground UI.
type Result struct {
	SchemaVersion int    `json:"schemaVersion"`
	OK            bool   `json:"ok"`
	Diagnostics   string `json:"diagnostics"`
	MIR           string `json:"mir"`
	IR            string `json:"ir"`
	WasmInfo      string `json:"wasmInfo"`
	WasmBase64    string `json:"wasmBase64"`
	Error         string `json:"error"`
}

// CompileToWasm compiles Temzunari source completely in-memory to `wasm32-wasi` bytes,
// capturing MIR, SSA IR, Wasm disassembly info, and rendered diagnostics.
func CompileToWasm(src, modeRaw string) Result {
	res := Result{
		SchemaVersion: playgroundSchemaVersion,
		OK:            false,
		Diagnostics:   "",
		MIR:           "",
		IR:            "",
		WasmInfo:      "",
		WasmBase64:    "",
		Error:         "",
	}

	mode, err := mir.ParseBuildMode(modeRaw)
	if err != nil {
		res.Error = err.Error()

		return res
	}

	spec, err := target.Parse("wasm32-wasi")
	if err != nil {
		res.Error = err.Error()

		return res
	}

	fileSet := source.NewFileSet()
	srcFile := fileSet.Add("playground.tmznr", src)
	bag := diag.NewBag()

	prog, res, ok := analyzePlaygroundFrontend(fileSet, srcFile, bag, spec, res)
	if !ok {
		return res
	}

	return compileVerifiedToWasm(prog, spec, mode, res)
}

func analyzePlaygroundFrontend(
	fileSet *source.FileSet,
	srcFile *source.File,
	bag *diag.Bag,
	spec target.Spec,
	res Result,
) (*sema.Program, Result, bool) {
	tree, err := parser.Parse(srcFile, bag)
	if err != nil {
		res.Error = fmt.Sprintf("parse: %v", err)

		return nil, res, false
	}

	astFile, err := ast.Lower(tree, bag)
	if err != nil {
		res.Error = fmt.Sprintf("lower: %v", err)

		return nil, res, false
	}

	prog, err := sema.AnalyzeFile(fileSet, astFile, bag, sema.Options{
		Loader:          nil,
		EntryModulePath: "main",
		RequireMain:     true,
		Target:          spec,
		AllowUnused:     false,
		TestMode:        false,
	})
	if err != nil {
		res.Error = fmt.Sprintf("sema: %v", err)

		return nil, res, false
	}

	if !bag.IsEmpty() {
		bag.Deduplicate()
		bag.Sort()

		var diagBuf bytes.Buffer

		_ = diag.RenderFormatted(&diagBuf, diag.FormatHuman, false, fileSet, bag.Diagnostics())
		res.Diagnostics = diagBuf.String()
	}

	if bag.HasErrors() {
		res.Error = "compilation failed with diagnostics"

		return nil, res, false
	}

	return prog, res, true
}

func compileVerifiedToWasm(prog *sema.Program, spec target.Spec, mode mir.BuildMode, res Result) Result {
	irMod, res, ok := lowerVerifiedToIR(prog, spec, mode, res)
	if !ok {
		return res
	}

	wasmBytes, err := wasm.Compile(irMod, wasm.Options{WASI: true})
	if err != nil {
		res.Error = fmt.Sprintf("wasm codegen: %v", err)

		return res
	}

	res.WasmInfo = wasm.FormatInfo(wasmBytes)
	res.WasmBase64 = base64.StdEncoding.EncodeToString(wasmBytes)
	res.OK = true

	return res
}

func lowerVerifiedToIR(
	prog *sema.Program,
	spec target.Spec,
	mode mir.BuildMode,
	res Result,
) (*ir.Module, Result, bool) {
	unit, err := mono.Collect(prog)
	if err != nil {
		res.Error = fmt.Sprintf("mono: %v", err)

		return nil, res, false
	}

	layouts := layout.NewEngine(layout.TargetFromSpec(spec))

	mirProg, err := mir.Build(unit, layouts, mode)
	if err != nil {
		res.Error = fmt.Sprintf("mir: %v", err)

		return nil, res, false
	}

	err = mir.Verify(mirProg)
	if err != nil {
		res.Error = fmt.Sprintf("mir verify: %v", err)

		return nil, res, false
	}

	res.MIR = mir.Format(mirProg)

	irMod, err := ir.LowerFromMIR(mirProg, layouts)
	if err != nil {
		res.Error = fmt.Sprintf("ir: %v", err)

		return nil, res, false
	}

	err = ir.Verify(irMod)
	if err != nil {
		res.Error = fmt.Sprintf("ir verify: %v", err)

		return nil, res, false
	}

	if mode != mir.ModeDebug {
		optErr := ir.OptimizeAndVerify(irMod, ir.OptRelease)
		if optErr != nil {
			res.Error = fmt.Sprintf("ir opt: %v", optErr)

			return nil, res, false
		}
	}

	res.IR = ir.Format(irMod)

	return irMod, res, true
}

// CompileToJSON compiles src and returns a JSON string containing `schema_version` and all tabs.
func CompileToJSON(src, modeRaw string) string {
	res := CompileToWasm(src, modeRaw)
	payload := map[string]any{
		"schema_version": res.SchemaVersion,
		"ok":             res.OK,
		"diagnostics":    res.Diagnostics,
		"mir":            res.MIR,
		"ir":             res.IR,
		"wasm_info":      res.WasmInfo,
		"wasm_base64":    res.WasmBase64,
		"error":          res.Error,
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return `{"schema_version":1,"ok":false,"error":"marshal error"}`
	}

	return string(raw)
}
