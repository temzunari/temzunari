package mir

import "slices"

// escape_scc.go implements Tarjan's strongly connected components algorithm over the
// MIR call graph so interprocedural escape summaries are solved bottom-up in O(V+E)
// topological order instead of O(F^2) whole-program fixed-point sweeps.

func buildEscapeCallGraph(ctx *escapeProgramCtx) [][]int {
	numFuncs := len(ctx.prog.Funcs)
	callees := make([][]int, numFuncs)

	for idx, mirFunc := range ctx.prog.Funcs {
		if mirFunc == nil || mirFunc.IsExtern || len(mirFunc.Blocks) == 0 {
			continue
		}

		callees[idx] = collectFuncCallees(ctx, mirFunc, numFuncs)
	}

	return callees
}

func collectFuncCallees(ctx *escapeProgramCtx, mirFunc *Func, numFuncs int) []int {
	seen := make(map[int]bool)

	var out []int

	addTarget := func(fnID FuncID) {
		target := int(fnID)
		if target >= 0 && target < numFuncs && !seen[target] {
			seen[target] = true

			out = append(out, target)
		}
	}

	for blockIdx := range mirFunc.Blocks {
		term := &mirFunc.Blocks[blockIdx].Term
		collectTermCallees(ctx, term, addTarget)
	}

	return out
}

func collectTermCallees(ctx *escapeProgramCtx, term *Terminator, addTarget func(FuncID)) {
	switch term.Kind {
	case TermCall:
		addTarget(term.Callee)
	case TermCallDyn:
		for _, fnID := range ctx.vtableTargetsFor(term.DynTrait, term.VTableSlot) {
			addTarget(fnID)
		}
	case TermCallIndirect:
		if term.CalleeOp.Kind == OperandFuncAddr {
			addTarget(term.CalleeOp.FuncID)

			return
		}

		for _, fnID := range ctx.addrTaken {
			addTarget(fnID)
		}
	case TermInvalid, TermGoto, TermBranch, TermCallBuiltin, TermAssert, TermReturn, TermUnreachable:
		return
	}
}

type tarjanSCC struct {
	graph   [][]int
	index   int
	indices []int
	lowlink []int
	onStack []bool
	stack   []int
	sccs    [][]int
}

// computeCallGraphSCCs returns SCCs in reverse topological order (callees before callers).
func computeCallGraphSCCs(graph [][]int) [][]int {
	numNodes := len(graph)
	state := &tarjanSCC{
		graph:   graph,
		index:   1,
		indices: make([]int, numNodes),
		lowlink: make([]int, numNodes),
		onStack: make([]bool, numNodes),
		stack:   make([]int, 0, numNodes),
		sccs:    make([][]int, 0, numNodes),
	}

	for node := range numNodes {
		if state.indices[node] == 0 {
			state.strongConnect(node)
		}
	}

	return state.sccs
}

func (st *tarjanSCC) strongConnect(node int) {
	st.indices[node] = st.index
	st.lowlink[node] = st.index
	st.index++

	st.stack = append(st.stack, node)
	st.onStack[node] = true

	for _, next := range st.graph[node] {
		if st.indices[next] == 0 {
			st.strongConnect(next)
			st.lowlink[node] = min(st.lowlink[node], st.lowlink[next])
		} else if st.onStack[next] {
			st.lowlink[node] = min(st.lowlink[node], st.indices[next])
		}
	}

	if st.lowlink[node] != st.indices[node] {
		return
	}

	var comp []int

	for {
		top := st.stack[len(st.stack)-1]
		st.stack = st.stack[:len(st.stack)-1]
		st.onStack[top] = false

		comp = append(comp, top)

		if top == node {
			break
		}
	}

	st.sccs = append(st.sccs, comp)
}

func isSelfRecursive(graph [][]int, node int) bool {
	return slices.Contains(graph[node], node)
}

func runSingleEscapeFunc(ctx *escapeProgramCtx, idx int) bool {
	mirFunc := ctx.prog.Funcs[idx]
	if mirFunc == nil || mirFunc.IsExtern || len(mirFunc.Blocks) == 0 {
		return false
	}

	return runFuncPointsTo(ctx, mirFunc, ctx.summaries[idx]).summaryChanged
}

func solveEscapeSCC(ctx *escapeProgramCtx, graph [][]int, comp []int) {
	if len(comp) == 1 && !isSelfRecursive(graph, comp[0]) {
		_ = runSingleEscapeFunc(ctx, comp[0])

		return
	}

	maxIters := len(comp) + escapeSummaryExtraIt

	for range maxIters {
		changed := false

		for _, idx := range comp {
			if runSingleEscapeFunc(ctx, idx) {
				changed = true
			}
		}

		if !changed {
			return
		}
	}
}
