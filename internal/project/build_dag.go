package project

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

var (
	// ErrBuildDAGCycle indicates a cycle in the declarative `build.tmznr` step DAG.
	ErrBuildDAGCycle = errors.New("cycle detected in build step DAG")
	// ErrMissingBuildStep indicates a step depends on an undeclared upstream step ID.
	ErrMissingBuildStep = errors.New("build step depends on unknown step")
	// ErrDuplicateBuildStep indicates two steps share the same ID in a BuildDAG.
	ErrDuplicateBuildStep = errors.New("duplicate build step ID")
	// ErrInvalidBuildStep indicates a build step has an empty ID or invalid configuration.
	ErrInvalidBuildStep = errors.New("invalid build step")
)

// BuildStep represents a single declarative node in a `build.tmznr` build graph.
type BuildStep struct {
	ID             string
	Kind           string
	DependsOn      []string
	Inputs         []string
	Outputs        []string
	Defines        map[string]string
	LinkPaths      []string
	GeneratedFiles map[string]string
	Run            func(ctx context.Context) error
}

// DAGExecutionResult aggregates outputs produced by executing a BuildDAG in topological order.
type DAGExecutionResult struct {
	Order          []string
	Defines        map[string]string
	ExtraLinkPaths []string
	GeneratedFiles []string
}

// BuildDAG manages declarative build steps, acyclicity validation, topological ordering, and execution.
type BuildDAG struct {
	steps map[string]*BuildStep
}

// NewBuildDAG creates an empty declarative build step DAG.
func NewBuildDAG() *BuildDAG {
	return &BuildDAG{
		steps: make(map[string]*BuildStep),
	}
}

// AddStep registers a new declarative build step in the DAG.
func (dag *BuildDAG) AddStep(step BuildStep) error {
	stepID := strings.TrimSpace(step.ID)
	if stepID == "" {
		return fmt.Errorf("%w: step ID must not be empty", ErrInvalidBuildStep)
	}

	if _, exists := dag.steps[stepID]; exists {
		return fmt.Errorf("%w: %q", ErrDuplicateBuildStep, stepID)
	}

	copied := step
	copied.ID = stepID
	copied.DependsOn = slices.Clone(step.DependsOn)
	copied.Inputs = slices.Clone(step.Inputs)
	copied.Outputs = slices.Clone(step.Outputs)
	copied.LinkPaths = slices.Clone(step.LinkPaths)

	if step.Defines != nil {
		copied.Defines = maps.Clone(step.Defines)
	}

	if step.GeneratedFiles != nil {
		copied.GeneratedFiles = maps.Clone(step.GeneratedFiles)
	}

	dag.steps[stepID] = &copied

	return nil
}

// Steps returns all registered steps sorted by ID.
func (dag *BuildDAG) Steps() []BuildStep {
	ids := make([]string, 0, len(dag.steps))
	for id := range dag.steps {
		ids = append(ids, id)
	}

	slices.Sort(ids)

	out := make([]BuildStep, 0, len(ids))
	for _, id := range ids {
		out = append(out, *dag.steps[id])
	}

	return out
}

// TopoSort validates dependency references and returns steps in deterministic topological order
// (lexicographically smallest ready step first via Kahn's algorithm).
func (dag *BuildDAG) TopoSort() ([]*BuildStep, error) {
	inDegree, dependents, err := dag.buildAdjacency()
	if err != nil {
		return nil, err
	}

	ready := initialReadyStepIDs(inDegree)
	ordered := make([]*BuildStep, 0, len(dag.steps))

	for len(ready) > 0 {
		curID := ready[0]
		ready = ready[1:]

		ordered = append(ordered, dag.steps[curID])

		for _, nextID := range dependents[curID] {
			inDegree[nextID]--
			if inDegree[nextID] == 0 {
				ready = insertSortedString(ready, nextID)
			}
		}
	}

	if len(ordered) != len(dag.steps) {
		return nil, formatCycleError(inDegree)
	}

	return ordered, nil
}

// Execute runs all registered build steps in deterministic topological order, writing any
// generated files safely under outDir and collecting all emitted Defines and ExtraLinkPaths.
func (dag *BuildDAG) Execute(ctx context.Context, outDir string) (*DAGExecutionResult, error) {
	ordered, err := dag.TopoSort()
	if err != nil {
		return nil, err
	}

	res := &DAGExecutionResult{
		Order:          make([]string, 0, len(ordered)),
		Defines:        make(map[string]string),
		ExtraLinkPaths: nil,
		GeneratedFiles: nil,
	}

	for _, step := range ordered {
		ctxErr := ctx.Err()
		if ctxErr != nil {
			return nil, fmt.Errorf("build DAG canceled before step %q: %w", step.ID, ctxErr)
		}

		if step.Run != nil {
			runErr := step.Run(ctx)
			if runErr != nil {
				return nil, fmt.Errorf("build step %q failed: %w", step.ID, runErr)
			}
		}

		genPaths, genErr := materializeStepGeneratedFiles(outDir, step)
		if genErr != nil {
			return nil, genErr
		}

		res.GeneratedFiles = append(res.GeneratedFiles, genPaths...)
		maps.Copy(res.Defines, step.Defines)
		res.ExtraLinkPaths = append(res.ExtraLinkPaths, step.LinkPaths...)
		res.Order = append(res.Order, step.ID)
	}

	return res, nil
}

func (dag *BuildDAG) buildAdjacency() (map[string]int, map[string][]string, error) {
	inDegree := make(map[string]int, len(dag.steps))
	dependents := make(map[string][]string, len(dag.steps))

	for stepID := range dag.steps {
		inDegree[stepID] = 0
	}

	for stepID, step := range dag.steps {
		for _, depID := range step.DependsOn {
			if _, ok := dag.steps[depID]; !ok {
				return nil, nil, fmt.Errorf("%w: step %q depends on %q", ErrMissingBuildStep, stepID, depID)
			}

			inDegree[stepID]++
			dependents[depID] = append(dependents[depID], stepID)
		}
	}

	return inDegree, dependents, nil
}

func initialReadyStepIDs(inDegree map[string]int) []string {
	ready := make([]string, 0, len(inDegree))

	for stepID, deg := range inDegree {
		if deg == 0 {
			ready = append(ready, stepID)
		}
	}

	slices.Sort(ready)

	return ready
}

func formatCycleError(inDegree map[string]int) error {
	var remaining []string

	for stepID, deg := range inDegree {
		if deg > 0 {
			remaining = append(remaining, stepID)
		}
	}

	slices.Sort(remaining)

	return fmt.Errorf("%w: involving steps [%s]", ErrBuildDAGCycle, strings.Join(remaining, ", "))
}

func materializeStepGeneratedFiles(outDir string, step *BuildStep) ([]string, error) {
	if len(step.GeneratedFiles) == 0 {
		return nil, nil
	}

	relNames := make([]string, 0, len(step.GeneratedFiles))
	for rel := range step.GeneratedFiles {
		relNames = append(relNames, rel)
	}

	slices.Sort(relNames)

	written := make([]string, 0, len(relNames))

	for _, rel := range relNames {
		targetPath, skip, err := safeArchiveEntryPath(outDir, rel)
		if err != nil {
			return nil, fmt.Errorf("build step %q generated path %q: %w", step.ID, rel, err)
		}

		if skip {
			continue
		}

		writeErr := writeLocalFileSafe(targetPath, []byte(step.GeneratedFiles[rel]), copiedFilePerm)
		if writeErr != nil {
			return nil, fmt.Errorf("build step %q write %q: %w", step.ID, rel, writeErr)
		}

		written = append(written, targetPath)
	}

	return written, nil
}

func insertSortedString(sorted []string, value string) []string {
	idx, _ := slices.BinarySearch(sorted, value)

	return slices.Insert(sorted, idx, value)
}
