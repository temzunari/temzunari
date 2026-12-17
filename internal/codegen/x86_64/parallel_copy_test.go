package x86_64_test

import (
	"maps"
	"testing"

	"github.com/temzunari/temzunari/internal/codegen/x86_64"
)

func simulateParallelCopies(
	t *testing.T,
	initState map[x86_64.CopyLoc]int64,
	pairs []x86_64.CopyPair,
) {
	t.Helper()

	expected := make(map[x86_64.CopyLoc]int64, len(initState))
	maps.Copy(expected, initState)

	for _, pair := range pairs {
		expected[pair.Dst] = initState[pair.Src]
	}

	moves := x86_64.ResolveParallelCopies(pairs, x86_64.ScratchRegA, x86_64.ScratchRegB)

	actual := make(map[x86_64.CopyLoc]int64, len(initState))
	maps.Copy(actual, initState)

	for _, move := range moves {
		if move.Dst.IsStack && move.Src.IsStack {
			t.Fatalf("illegal stack-to-stack move emitted: %+v", move)
		}

		actual[move.Dst] = actual[move.Src]
	}

	for _, pair := range pairs {
		if actual[pair.Dst] != expected[pair.Dst] {
			t.Fatalf("loc %+v: got %d, want %d (moves=%+v)", pair.Dst, actual[pair.Dst], expected[pair.Dst], moves)
		}
	}
}

func TestWindmillParallelCopyPatterns(t *testing.T) {
	t.Parallel()

	regA := x86_64.RegLoc(x86_64.RAX)
	regC := x86_64.RegLoc(x86_64.RCX)
	regD := x86_64.RegLoc(x86_64.RDX)
	regS := x86_64.RegLoc(x86_64.RSI)
	slotA := x86_64.StackLoc(-8)
	slotB := x86_64.StackLoc(-16)

	initState := map[x86_64.CopyLoc]int64{
		regA: 10, regC: 20, regD: 30, regS: 40, slotA: 50, slotB: 60,
	}

	cases := []struct {
		name  string
		pairs []x86_64.CopyPair
	}{
		{name: "self_copy", pairs: []x86_64.CopyPair{{Dst: regA, Src: regA}}},
		{name: "chain", pairs: []x86_64.CopyPair{{Dst: regC, Src: regA}, {Dst: regD, Src: regC}, {Dst: regS, Src: regD}}},
		{name: "two_cycle_swap", pairs: []x86_64.CopyPair{{Dst: regA, Src: regC}, {Dst: regC, Src: regA}}},
		{
			name: "three_cycle_with_tail_windmill",
			pairs: []x86_64.CopyPair{
				{Dst: regA, Src: regC}, {Dst: regC, Src: regD}, {Dst: regD, Src: regA}, {Dst: regS, Src: regA},
			},
		},
		{
			name: "stack_swap_and_reg_cycle",
			pairs: []x86_64.CopyPair{
				{Dst: slotA, Src: slotB}, {Dst: slotB, Src: slotA}, {Dst: regA, Src: slotA}, {Dst: regC, Src: regA},
			},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			simulateParallelCopies(t, initState, testCase.pairs)
		})
	}
}
