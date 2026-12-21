package x86_64_test

import (
	"maps"
	"testing"

	"github.com/temzunari/temzunari/internal/codegen/x86_64"
)

func FuzzParallelCopy(f *testing.F) {
	f.Add([]byte{0, 1, 1, 0, 2, 3, 3, 2}, false)
	f.Add([]byte{0, 1, 1, 2, 2, 0, 5, 6, 6, 5}, false)
	f.Add([]byte{0, 1, 1, 0, 2, 3, 3, 2}, true)
	f.Add([]byte{4, 0, 5, 1, 6, 4, 7, 5}, false)

	f.Fuzz(func(t *testing.T, data []byte, useXMM bool) {
		locs := buildParallelCopyLocations(useXMM)
		pairs := decodeParallelCopyPairs(data, locs)

		if len(pairs) == 0 {
			return
		}

		cycleScratch := x86_64.ScratchRegA
		memScratch := x86_64.ScratchRegB

		if useXMM {
			cycleScratch = x86_64.ScratchXMM0
			memScratch = x86_64.ScratchXMM1
		}

		seq := x86_64.ResolveParallelCopies(pairs, cycleScratch, memScratch)
		verifyParallelCopySimulation(t, locs, pairs, seq, cycleScratch, memScratch)
	})
}

func buildParallelCopyLocations(useXMM bool) []x86_64.CopyLoc {
	if useXMM {
		return []x86_64.CopyLoc{
			x86_64.RegLoc(x86_64.XMM0),
			x86_64.RegLoc(x86_64.XMM1),
			x86_64.RegLoc(x86_64.XMM2),
			x86_64.RegLoc(x86_64.XMM3),
			x86_64.StackXMMLoc(-16),
			x86_64.StackXMMLoc(-32),
			x86_64.StackXMMLoc(-48),
			x86_64.StackXMMLoc(-64),
		}
	}

	return []x86_64.CopyLoc{
		x86_64.RegLoc(x86_64.RAX),
		x86_64.RegLoc(x86_64.RBX),
		x86_64.RegLoc(x86_64.RCX),
		x86_64.RegLoc(x86_64.RDX),
		x86_64.StackLoc(-8),
		x86_64.StackLoc(-16),
		x86_64.StackLoc(-24),
		x86_64.StackLoc(-32),
	}
}

func decodeParallelCopyPairs(data []byte, locs []x86_64.CopyLoc) []x86_64.CopyPair {
	const pairStride = 2

	usedDst := make(map[x86_64.CopyLoc]bool, len(locs))
	pairs := make([]x86_64.CopyPair, 0, len(locs))

	for idx := 0; idx+1 < len(data) && len(pairs) < len(locs); idx += pairStride {
		dst := locs[int(data[idx])%len(locs)]
		src := locs[int(data[idx+1])%len(locs)]

		if usedDst[dst] {
			continue
		}

		usedDst[dst] = true

		pairs = append(pairs, x86_64.CopyPair{Dst: dst, Src: src})
	}

	return pairs
}

func verifyParallelCopySimulation(
	t *testing.T,
	locs []x86_64.CopyLoc,
	pairs []x86_64.CopyPair,
	seq []x86_64.CopyPair,
	cycleScratch, memScratch x86_64.PhysReg,
) {
	t.Helper()

	initial := make(map[x86_64.CopyLoc]int, len(locs)+2)
	for idx, loc := range locs {
		initial[loc] = idx + 100
	}

	initial[x86_64.RegLoc(cycleScratch)] = -1
	initial[x86_64.RegLoc(memScratch)] = -2

	expected := make(map[x86_64.CopyLoc]int, len(locs))
	for _, loc := range locs {
		expected[loc] = initial[loc]
	}

	for _, pair := range pairs {
		expected[pair.Dst] = initial[pair.Src]
	}

	actual := make(map[x86_64.CopyLoc]int, len(initial))
	maps.Copy(actual, initial)

	for stepIdx, move := range seq {
		if move.Dst.IsStack && move.Src.IsStack {
			t.Fatalf("step %d emitted illegal stack-to-stack move %+v -> %+v", stepIdx, move.Src, move.Dst)
		}

		actual[move.Dst] = actual[move.Src]
	}

	for _, loc := range locs {
		if actual[loc] != expected[loc] {
			t.Fatalf("location %+v = %d, want %d\npairs=%+v\nseq=%+v", loc, actual[loc], expected[loc], pairs, seq)
		}
	}
}
