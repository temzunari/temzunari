package driver

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/temzunari/temzunari/internal/ir"
	"github.com/temzunari/temzunari/internal/layout"
	"github.com/temzunari/temzunari/internal/linker"
	"github.com/temzunari/temzunari/internal/sema"
)

const (
	profileSchemaVersion = 1
	defaultTopSymbols    = 20
	msPerSec             = 1_000.0
	percentScale         = 100.0
	kibDivisor           = 1024
	jsonKeySchemaVersion = "schema_version"
	jsonKeyName          = "name"
)

// TimingEvent records a single named compilation phase span for `--timings` and Perfetto trace JSON.
type TimingEvent struct {
	Name    string
	StartUs int64
	DurUs   int64
}

// CompileTimings collects thread-safe compiler phase durations.
type CompileTimings struct {
	mu     sync.Mutex
	origin time.Time
	events []TimingEvent
}

// NewCompileTimings creates a CompileTimings anchored at the current time.
func NewCompileTimings() *CompileTimings {
	return &CompileTimings{
		mu:     sync.Mutex{},
		origin: time.Now(),
		events: nil,
	}
}

// Events returns a snapshot of recorded phase timing events.
func (timings *CompileTimings) Events() []TimingEvent {
	if timings == nil {
		return nil
	}

	timings.mu.Lock()
	defer timings.mu.Unlock()

	return slices.Clone(timings.events)
}

// WriteSummary writes a human-readable phase timing breakdown to writer.
func (timings *CompileTimings) WriteSummary(writer io.Writer) error {
	if timings == nil || writer == nil {
		return nil
	}

	events := timings.Events()

	var totalUs int64
	for _, ev := range events {
		totalUs += ev.DurUs
	}

	_, err := fmt.Fprintf(writer, "Compilation timings (total %.2f ms):\n", float64(totalUs)/msPerSec)
	if err != nil {
		return fmt.Errorf("write timing header: %w", err)
	}

	for _, event := range events {
		pct := 0.0
		if totalUs > 0 {
			pct = float64(event.DurUs) * percentScale / float64(totalUs)
		}

		_, err = fmt.Fprintf(writer, "  %-20s %8.2f ms (%5.1f%%)\n", event.Name, float64(event.DurUs)/msPerSec, pct)
		if err != nil {
			return fmt.Errorf("write timing row: %w", err)
		}
	}

	return nil
}

// WriteChromeTraceJSON writes a Chrome Trace Event / Perfetto-compatible JSON file to writer.
func (timings *CompileTimings) WriteChromeTraceJSON(writer io.Writer) error {
	if timings == nil || writer == nil {
		return nil
	}

	events := timings.Events()
	traceEvents := make([]map[string]any, 0, len(events))

	for _, event := range events {
		traceEvents = append(traceEvents, map[string]any{
			jsonKeyName: event.Name,
			"cat":       "temzunari",
			"ph":        "X",
			"ts":        event.StartUs,
			"dur":       event.DurUs,
			"pid":       1,
			"tid":       1,
		})
	}

	payload := map[string]any{
		jsonKeySchemaVersion: profileSchemaVersion,
		"displayTimeUnit":    "ms",
		"traceEvents":        traceEvents,
	}

	enc := json.NewEncoder(writer)
	enc.SetIndent("", "  ")

	err := enc.Encode(payload)
	if err != nil {
		return fmt.Errorf("encode chrome trace json: %w", err)
	}

	return nil
}

func (timings *CompileTimings) startPhase(name string) func() {
	if timings == nil {
		return func() {}
	}

	start := time.Now()

	return func() {
		elapsed := time.Since(start)
		startUs := start.Sub(timings.origin).Microseconds()

		timings.mu.Lock()
		timings.events = append(timings.events, TimingEvent{
			Name:    name,
			StartUs: startUs,
			DurUs:   elapsed.Microseconds(),
		})
		timings.mu.Unlock()
	}
}

// CompileStats collects compiler metrics for `--stats`.
type CompileStats struct {
	ASTDecls         int
	MonoFuncs        int
	IRInstsBeforeOpt int
	IRInstsAfterOpt  int
	CacheHits        int
	CacheMisses      int
	PeakAllocBytes   uint64
	TotalAllocBytes  uint64
}

// CaptureMemStats snapshots Go runtime heap allocation statistics.
func (stats *CompileStats) CaptureMemStats() {
	if stats == nil {
		return
	}

	var mem runtime.MemStats

	runtime.ReadMemStats(&mem)
	stats.PeakAllocBytes = mem.HeapInuse
	stats.TotalAllocBytes = mem.TotalAlloc
}

// WriteHuman writes a readable summary of stats to writer.
func (stats *CompileStats) WriteHuman(writer io.Writer) error {
	if stats == nil || writer == nil {
		return nil
	}

	delta := stats.IRInstsAfterOpt - stats.IRInstsBeforeOpt

	_, err := fmt.Fprintf(
		writer,
		"Compiler stats:\n"+
			"  AST top-level decls : %d\n"+
			"  Monomorphized funcs : %d\n"+
			"  SSA IR insts        : %d -> %d (delta %+d)\n"+
			"  Build cache         : %d hits / %d misses\n"+
			"  Memory (heap/total) : %d KiB / %d KiB\n",
		stats.ASTDecls,
		stats.MonoFuncs,
		stats.IRInstsBeforeOpt,
		stats.IRInstsAfterOpt,
		delta,
		stats.CacheHits,
		stats.CacheMisses,
		stats.PeakAllocBytes/kibDivisor,
		stats.TotalAllocBytes/kibDivisor,
	)
	if err != nil {
		return fmt.Errorf("write compiler stats: %w", err)
	}

	return nil
}

// WriteJSON writes stats as JSON with `schema_version` to writer.
func (stats *CompileStats) WriteJSON(writer io.Writer) error {
	if stats == nil || writer == nil {
		return nil
	}

	payload := map[string]any{
		jsonKeySchemaVersion:  profileSchemaVersion,
		"ast_decls":           stats.ASTDecls,
		"monomorphized_funcs": stats.MonoFuncs,
		"ir_insts_before_opt": stats.IRInstsBeforeOpt,
		"ir_insts_after_opt":  stats.IRInstsAfterOpt,
		"ir_insts_delta":      stats.IRInstsAfterOpt - stats.IRInstsBeforeOpt,
		"ir_insts_reduced":    max(0, stats.IRInstsBeforeOpt-stats.IRInstsAfterOpt),
		"cache_hits":          stats.CacheHits,
		"cache_misses":        stats.CacheMisses,
		"peak_alloc_bytes":    stats.PeakAllocBytes,
		"total_alloc_bytes":   stats.TotalAllocBytes,
	}

	enc := json.NewEncoder(writer)
	enc.SetIndent("", "  ")

	err := enc.Encode(payload)
	if err != nil {
		return fmt.Errorf("encode stats json: %w", err)
	}

	return nil
}

func countIRInsts(irMod *ir.Module) int {
	if irMod == nil {
		return 0
	}

	total := 0

	for _, fn := range irMod.Funcs {
		for _, blk := range fn.Blocks {
			total += len(blk.Insts)
		}
	}

	return total
}

// WriteSizeReport renders a `--size-report` breakdown of sections and Top-N symbols.
func WriteSizeReport(writer io.Writer, report *linker.LinkReport, asJSON bool, topN int) error {
	if report == nil || writer == nil {
		return nil
	}

	if topN <= 0 {
		topN = defaultTopSymbols
	}

	sortedSyms := slices.Clone(report.Symbols)
	slices.SortFunc(sortedSyms, func(left, right linker.SymbolSize) int {
		if order := cmp.Compare(right.Size, left.Size); order != 0 {
			return order
		}

		return strings.Compare(left.Name, right.Name)
	})

	if len(sortedSyms) > topN {
		sortedSyms = sortedSyms[:topN]
	}

	if asJSON {
		return writeSizeReportJSON(writer, report, sortedSyms)
	}

	return writeSizeReportHuman(writer, report, sortedSyms)
}

func writeSizeReportJSON(writer io.Writer, report *linker.LinkReport, topSyms []linker.SymbolSize) error {
	secs := make([]map[string]any, 0, len(report.Sections))
	for _, sec := range report.Sections {
		secs = append(secs, map[string]any{jsonKeyName: sec.Name, "size": sec.Size})
	}

	syms := make([]map[string]any, 0, len(topSyms))
	for _, sym := range topSyms {
		syms = append(syms, map[string]any{
			jsonKeyName: sym.Name,
			"section":   sym.Section,
			"size":      sym.Size,
		})
	}

	payload := map[string]any{
		jsonKeySchemaVersion: profileSchemaVersion,
		"total_bytes":    report.TotalBytes,
		"build_id":       report.BuildIDHex,
		"sections":       secs,
		"top_symbols":    syms,
	}

	enc := json.NewEncoder(writer)
	enc.SetIndent("", "  ")

	err := enc.Encode(payload)
	if err != nil {
		return fmt.Errorf("encode size report json: %w", err)
	}

	return nil
}

func writeSizeReportHuman(writer io.Writer, report *linker.LinkReport, topSyms []linker.SymbolSize) error {
	_, err := fmt.Fprintf(writer, "Binary size report (total %d bytes, build-id %s):\n",
		report.TotalBytes, report.BuildIDHex)
	if err != nil {
		return fmt.Errorf("write size report header: %w", err)
	}

	_, err = fmt.Fprintln(writer, "\nSections:")
	if err != nil {
		return fmt.Errorf("write sections header: %w", err)
	}

	for _, sec := range report.Sections {
		_, err = fmt.Fprintf(writer, "  %-20s %10d bytes\n", sec.Name, sec.Size)
		if err != nil {
			return fmt.Errorf("write section row: %w", err)
		}
	}

	_, err = fmt.Fprintln(writer, "\nTop symbols:")
	if err != nil {
		return fmt.Errorf("write top symbols header: %w", err)
	}

	for _, sym := range topSyms {
		_, err = fmt.Fprintf(writer, "  %-10s %10d bytes  %s\n", sym.Section, sym.Size, sym.Name)
		if err != nil {
			return fmt.Errorf("write symbol row: %w", err)
		}
	}

	return nil
}

// FormatLayoutDump produces a human-readable dump of struct and enum sizes, alignments,
// field offsets, and internal/trailing padding for `--emit=layout`.
func FormatLayoutDump(prog *sema.Program, layouts *layout.Engine) string {
	if prog == nil || layouts == nil {
		return ""
	}

	var builder strings.Builder

	for _, mod := range prog.Modules {
		if mod == nil || strings.HasPrefix(mod.Path, "std.") || mod.Path == "builtin" {
			continue
		}

		for _, sym := range mod.TypeDecls {
			appendTypeLayoutDump(&builder, mod.Path, sym, layouts)
		}
	}

	return builder.String()
}

func appendTypeLayoutDump(builder *strings.Builder, modPath string, sym *sema.Symbol, layouts *layout.Engine) {
	if sym == nil || sym.Type == nil {
		return
	}

	if sym.Type.Struct != nil && len(sym.Type.Struct.TypeParams) == 0 {
		lay, err := layouts.LayoutOf(sym.Type)
		if err != nil {
			return
		}

		fmt.Fprintf(builder, "type %s.%s (struct): size=%d align=%d\n", modPath, sym.Name, lay.Size, lay.Align)
		appendStructFieldLayouts(builder, sym.Type.Struct, lay, layouts)

		return
	}

	if sym.Type.Enum != nil && len(sym.Type.Enum.TypeParams) == 0 {
		lay, err := layouts.LayoutOf(sym.Type)
		if err != nil {
			return
		}

		fmt.Fprintf(builder, "type %s.%s (enum): size=%d align=%d tag_size=%d payload_offset=%d\n",
			modPath, sym.Name, lay.Size, lay.Align, lay.TagSize, lay.PayloadOffset)
	}
}

func appendStructFieldLayouts(
	builder *strings.Builder,
	_ *sema.StructInfo,
	lay *layout.TypeLayout,
	_ *layout.Engine,
) {
	cursor := uint64(0)

	for _, field := range lay.Fields {
		if field.Offset > cursor {
			fmt.Fprintf(builder, "  [padding: %d bytes]\n", field.Offset-cursor)
		}

		typeName := "<unknown>"
		if field.Type != nil {
			typeName = field.Type.String()
		}

		fmt.Fprintf(builder, "  +%d  %s: %s (size=%d align=%d)\n",
			field.Offset, field.Name, typeName, field.Size, field.Align)

		cursor = field.Offset + field.Size
	}

	if lay.Size > cursor {
		fmt.Fprintf(builder, "  [tail padding: %d bytes]\n", lay.Size-cursor)
	}
}
