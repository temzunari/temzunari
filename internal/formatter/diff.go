package formatter

import (
	"fmt"
	"strings"
)

const (
	diffContextLines = 3
	maxLCSCells      = 4_000_000
)

type diffOpKind uint8

const (
	diffEqual diffOpKind = iota
	diffDelete
	diffInsert
)

type diffOp struct {
	kind   diffOpKind
	oldIdx int
	newIdx int
	line   string
}

type diffHunk struct {
	oldStart int
	oldCount int
	newStart int
	newCount int
	ops      []diffOp
}

// UnifiedDiff produces a minimal unified diff string comparing before and after for path.
func UnifiedDiff(path, before, after string) string {
	if before == after {
		return ""
	}

	oldLines := splitLinesKeepEmpty(before)
	newLines := splitLinesKeepEmpty(after)
	ops := computeLineDiffOps(oldLines, newLines)
	hunks := groupDiffHunks(ops)

	var builder strings.Builder

	fmt.Fprintf(&builder, "--- a/%s\n+++ b/%s\n", path, path)

	for _, hunk := range hunks {
		fmt.Fprintf(&builder, "@@ -%d,%d +%d,%d @@\n", hunk.oldStart, hunk.oldCount, hunk.newStart, hunk.newCount)
		writeDiffHunkOps(&builder, hunk.ops)
	}

	return builder.String()
}

func computeLineDiffOps(oldLines, newLines []string) []diffOp {
	prefix := commonDiffPrefix(oldLines, newLines)
	oldEnd, newEnd := commonDiffSuffix(oldLines, newLines, prefix)

	ops := make([]diffOp, 0, len(oldLines)+len(newLines))

	for idx := range prefix {
		ops = append(ops, diffOp{kind: diffEqual, oldIdx: idx, newIdx: idx, line: oldLines[idx]})
	}

	midOld := oldLines[prefix:oldEnd]
	midNew := newLines[prefix:newEnd]

	if len(midOld)*len(midNew) <= maxLCSCells {
		ops = append(ops, computeLCSOps(midOld, midNew, prefix, prefix)...)
	} else {
		ops = appendFallbackMidOps(ops, midOld, midNew, prefix)
	}

	for off := 0; oldEnd+off < len(oldLines); off++ {
		ops = append(ops, diffOp{
			kind:   diffEqual,
			oldIdx: oldEnd + off,
			newIdx: newEnd + off,
			line:   oldLines[oldEnd+off],
		})
	}

	return ops
}

func appendFallbackMidOps(ops []diffOp, midOld, midNew []string, prefix int) []diffOp {
	for idx, line := range midOld {
		ops = append(ops, diffOp{kind: diffDelete, oldIdx: prefix + idx, newIdx: prefix, line: line})
	}

	for idx, line := range midNew {
		ops = append(ops, diffOp{kind: diffInsert, oldIdx: prefix + len(midOld), newIdx: prefix + idx, line: line})
	}

	return ops
}

func computeLCSOps(oldMid, newMid []string, oldBase, newBase int) []diffOp {
	rows := len(oldMid)
	cols := len(newMid)
	stride := cols + 1
	table := make([]int, (rows+1)*stride)

	for row := rows - 1; row >= 0; row-- {
		for col := cols - 1; col >= 0; col-- {
			if oldMid[row] == newMid[col] {
				table[row*stride+col] = table[(row+1)*stride+col+1] + 1
			} else {
				down := table[(row+1)*stride+col]
				right := table[row*stride+col+1]
				table[row*stride+col] = max(down, right)
			}
		}
	}

	return backtrackLCSOps(table, stride, oldMid, newMid, oldBase, newBase)
}

func backtrackLCSOps(
	table []int,
	stride int,
	oldMid, newMid []string,
	oldBase, newBase int,
) []diffOp {
	var ops []diffOp

	row, col := 0, 0
	for row < len(oldMid) && col < len(newMid) {
		switch {
		case oldMid[row] == newMid[col]:
			ops = append(ops, diffOp{
				kind:   diffEqual,
				oldIdx: oldBase + row,
				newIdx: newBase + col,
				line:   oldMid[row],
			})
			row++
			col++
		case table[(row+1)*stride+col] >= table[row*stride+col+1]:
			ops = append(ops, diffOp{kind: diffDelete, oldIdx: oldBase + row, newIdx: newBase + col, line: oldMid[row]})
			row++
		default:
			ops = append(ops, diffOp{kind: diffInsert, oldIdx: oldBase + row, newIdx: newBase + col, line: newMid[col]})
			col++
		}
	}

	for row < len(oldMid) {
		ops = append(ops, diffOp{kind: diffDelete, oldIdx: oldBase + row, newIdx: newBase + col, line: oldMid[row]})
		row++
	}

	for col < len(newMid) {
		ops = append(ops, diffOp{kind: diffInsert, oldIdx: oldBase + row, newIdx: newBase + col, line: newMid[col]})
		col++
	}

	return ops
}

func groupDiffHunks(ops []diffOp) []diffHunk {
	var hunks []diffHunk

	pos := 0
	for pos < len(ops) {
		changeStart := findNextChange(ops, pos)
		if changeStart < 0 {
			break
		}

		start := max(0, changeStart-diffContextLines)
		end := findHunkEnd(ops, changeStart)
		hunks = append(hunks, buildDiffHunk(ops[start:end]))
		pos = end
	}

	return hunks
}

func findNextChange(ops []diffOp, from int) int {
	for idx := from; idx < len(ops); idx++ {
		if ops[idx].kind != diffEqual {
			return idx
		}
	}

	return -1
}

func findHunkEnd(ops []diffOp, changeStart int) int {
	lastChange := changeStart

	for idx := changeStart; idx < len(ops); idx++ {
		if ops[idx].kind != diffEqual {
			lastChange = idx
		} else if idx-lastChange > diffContextLines*2 {
			return lastChange + diffContextLines + 1
		}
	}

	return min(len(ops), lastChange+diffContextLines+1)
}

func buildDiffHunk(slice []diffOp) diffHunk {
	oldStart := slice[0].oldIdx + 1
	newStart := slice[0].newIdx + 1
	oldCount := 0
	newCount := 0

	for _, op := range slice {
		switch op.kind {
		case diffEqual:
			oldCount++
			newCount++
		case diffDelete:
			oldCount++
		case diffInsert:
			newCount++
		}
	}

	if oldCount == 0 {
		oldStart = slice[0].oldIdx
	}

	if newCount == 0 {
		newStart = slice[0].newIdx
	}

	return diffHunk{
		oldStart: oldStart,
		oldCount: oldCount,
		newStart: newStart,
		newCount: newCount,
		ops:      slice,
	}
}

func writeDiffHunkOps(builder *strings.Builder, ops []diffOp) {
	for _, entry := range ops {
		switch entry.kind {
		case diffEqual:
			builder.WriteByte(' ')
		case diffDelete:
			builder.WriteByte('-')
		case diffInsert:
			builder.WriteByte('+')
		}

		builder.WriteString(entry.line)
		builder.WriteByte('\n')
	}
}

func commonDiffPrefix(oldLines, newLines []string) int {
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}

	return prefix
}

func commonDiffSuffix(oldLines, newLines []string, prefix int) (int, int) {
	oldEnd := len(oldLines)
	newEnd := len(newLines)

	for oldEnd > prefix && newEnd > prefix && oldLines[oldEnd-1] == newLines[newEnd-1] {
		oldEnd--
		newEnd--
	}

	return oldEnd, newEnd
}

func splitLinesKeepEmpty(text string) []string {
	if text == "" {
		return nil
	}

	trimmed := strings.TrimSuffix(text, "\n")

	return strings.Split(trimmed, "\n")
}
