package diag_test

import (
	"testing"

	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/source"
)

func FuzzRenderUnicodeMultiSpan(f *testing.F) {
	f.Add("function main() {\n    const x = \"こんにちは🚀\";\n}\n", 0, 10, 22, 45)
	f.Add("\u65e5\u672c\u8a9e\tタブ\r\nえもじ🎉テスト\n", 3, 18, 12, 30)
	f.Add("", 0, 0, 1, 5)
	f.Add("\xff\xfeinvalid\nutf8", 0, 15, 2, 8)

	f.Fuzz(func(_ *testing.T, src string, start1, end1, start2, end2 int) {
		fileSet := source.NewFileSet()
		srcFile := fileSet.Add("fuzz_unicode.tmznr", src)
		fileID := srcFile.ID()

		clamp := func(val int) int {
			if val < 0 {
				return 0
			}

			if val > len(src) {
				return len(src)
			}

			return val
		}

		pStart, pEnd := clamp(start1), clamp(end1)
		if pStart > pEnd {
			pStart, pEnd = pEnd, pStart
		}

		sStart, sEnd := clamp(start2), clamp(end2)
		if sStart > sEnd {
			sStart, sEnd = sEnd, sStart
		}

		var entry diag.Diagnostic

		entry.Severity = diag.SeverityError
		entry.Code = "E9999"
		entry.Message = "fuzz diagnostic message"
		entry.Labels = []diag.Label{
			{Span: source.Span{File: fileID, Start: pStart, End: pEnd}, Message: "primary label", Style: diag.LabelPrimary},
			{Span: source.Span{File: fileID, Start: sStart, End: sEnd}, Message: "secondary label", Style: diag.LabelSecondary},
		}

		for _, color := range []bool{false, true} {
			opts := diag.DefaultRenderOptions()
			opts.Color = color
			renderer := diag.NewRendererWithOptions(opts)
			_ = renderer.Format(fileSet, entry)
		}
	})
}
