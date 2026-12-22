package testrunner

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/driver"
	"github.com/temzunari/temzunari/internal/mir"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
)

const (
	defaultFuzzIters        = 128
	defaultFuzzInputTimeout = 2 * time.Second
	maxFuzzInputBytes       = 4096
	fuzzCovMapSize          = 256
	fuzzHeaderBytes         = 4
	fuzzSeedMix             = uint64(0x9e3779b97f4a7c15)
	fuzzDefaultSeed         = uint64(0x544d5a4e)
	fuzzDefaultState        = uint64(0x544d5a4e9e3779b9)
	fuzzXorshiftA           = 12
	fuzzXorshiftB           = 25
	fuzzXorshiftC           = 27
	fuzzXorshiftMult        = uint64(0x2545f4914f6cdd1d)
	fuzzMutationKinds       = 9
	fuzzMutateFlipBit       = 0
	fuzzMutateOverwriteByte = 1
	fuzzMutateInteresting   = 2
	fuzzMutateInsert        = 3
	fuzzMutateDelete        = 4
	fuzzMutateSplice        = 5
	fuzzMutateArith         = 6
	fuzzMutateFreshSlice    = 7
	fuzzMutateDict          = 8
	fuzzMaxDictTokenLen     = 16
	fuzzMaxDictByteVal      = 255
	fuzzBitsPerByte         = 8
	fuzzMaxSliceLen         = 8
	fuzzArithRange          = 16
	fuzzArithBias           = 8
	fuzzDirPerm             = 0o750
	fuzzFilePerm            = 0o600
	fuzzTargetIDStride      = 100
	fuzzHashPrefixBytes     = 8
	fuzzByteMask            = uint64(0xff)
	fuzzU16Mask             = uint64(0xffff)
	fuzzCovLocPrime         = uint64(2654435761)
	fuzzCovLocShift         = 16
	fuzzMinimizeBudget      = 256
	fuzzMinChunkGranularity = 2
	fuzzBucket1             = 0x01
	fuzzBucket2             = 0x02
	fuzzBucket3             = 0x04
	fuzzBucket4To7          = 0x08
	fuzzBucket8To15         = 0x10
	fuzzBucket16To31        = 0x20
	fuzzBucket32To127       = 0x40
	fuzzBucket128Plus       = 0x80
	fuzzCount2              = 2
	fuzzCount4              = 4
	fuzzCount8              = 8
	fuzzCount16             = 16
	fuzzCount32             = 32
	fuzzCount128            = 128
)

// FuzzReport summarizes a `@fuzz` campaign.
type FuzzReport struct {
	TargetName   string
	Executions   int
	CorpusSize   int
	EdgesCovered int
	CrashPath    string
	CrashError   string
}

// RunFuzz discovers `@fuzz` functions, loads seed corpora from `testdata/fuzz/<name>/`,
// runs coverage-feedback-guided in-process batched mutation fuzzing with per-input timeouts,
// automatically minimizes crashing inputs via delta debugging, and saves crashes to disk.
func RunFuzz(opts RunOptions) ([]FuzzReport, error) {
	inputTimeout := opts.Timeout
	if inputTimeout <= 0 {
		inputTimeout = defaultFuzzInputTimeout
	}

	opts = normalizeRunOptions(opts)
	opts.Timeout = inputTimeout
	maxIters, seed := resolveFuzzParams(opts)

	files, err := DiscoverFiles(opts.TargetPath)
	if err != nil {
		return nil, err
	}

	workDir, err := os.MkdirTemp("", "tmznr-fuzz-*")
	if err != nil {
		return nil, fmt.Errorf("create fuzz temp dir: %w", err)
	}

	reports, runErr := runFuzzInWorkDir(files, workDir, maxIters, seed, opts)
	rmErr := os.RemoveAll(workDir)

	if runErr != nil {
		return reports, runErr
	}

	if rmErr != nil {
		return reports, fmt.Errorf("remove fuzz temp dir %q: %w", workDir, rmErr)
	}

	return reports, nil
}

func runFuzzInWorkDir(
	files []string,
	workDir string,
	maxIters int,
	seed uint64,
	opts RunOptions,
) ([]FuzzReport, error) {
	var reports []FuzzReport

	for fileIdx, filePath := range files {
		fileReps, fileErr := runFileFuzzers(opts.Compiler, workDir, fileIdx, filePath, maxIters, seed, opts)
		if fileErr != nil {
			return nil, fileErr
		}

		reports = append(reports, fileReps...)
	}

	writeErr := writeFuzzSummary(opts.Stdout, reports)
	if writeErr != nil {
		return reports, writeErr
	}

	return reports, nil
}

func resolveFuzzParams(opts RunOptions) (int, uint64) {
	maxIters := opts.FuzzIters
	if maxIters <= 0 {
		maxIters = defaultFuzzIters
	}

	seed := opts.Seed
	if seed == 0 {
		seed = fuzzDefaultSeed
	}

	return maxIters, seed
}

func runFileFuzzers(
	compiler *driver.Compiler,
	workDir string,
	fileIdx int,
	filePath string,
	maxIters int,
	seed uint64,
	opts RunOptions,
) ([]FuzzReport, error) {
	raw, readErr := readRunnerFile(filePath)
	if readErr != nil {
		return nil, readErr
	}

	discovered, discErr := DiscoverItems(filePath, string(raw))
	if discErr != nil {
		return nil, discErr
	}

	fuzzers := filterItems(discovered, KindFuzz, opts.Filter)
	reports := make([]FuzzReport, 0, len(fuzzers))

	for fIdx, item := range fuzzers {
		targetID := fileIdx*fuzzTargetIDStride + fIdx

		report, fuzzErr := runSingleFuzzTarget(
			compiler, workDir, targetID, filePath, string(raw), item, maxIters, seed, opts,
		)
		if fuzzErr != nil {
			return nil, fuzzErr
		}

		reports = append(reports, report)
	}

	return reports, nil
}

func writeFuzzSummary(stdout io.Writer, reports []FuzzReport) error {
	if stdout == nil {
		return nil
	}

	for _, rep := range reports {
		status := "OK"
		if rep.CrashPath != "" {
			status = "CRASH -> " + rep.CrashPath
		}

		_, err := fmt.Fprintf(stdout, "fuzz %s: %d execs, corpus=%d, edges=%d, %s\n",
			rep.TargetName, rep.Executions, rep.CorpusSize, rep.EdgesCovered, status)
		if err != nil {
			return fmt.Errorf("write fuzz summary: %w", err)
		}
	}

	return nil
}

func runSingleFuzzTarget(
	compiler *driver.Compiler,
	workDir string,
	targetID int,
	filePath string,
	content string,
	item DiscoveredItem,
	maxIters int,
	seed uint64,
	opts RunOptions,
) (FuzzReport, error) {
	binPath, compErr := compileFuzzHarness(compiler, workDir, targetID, filePath, content, item, opts)
	if compErr != nil {
		return FuzzReport{}, compErr
	}

	corpusDir := resolveFuzzCorpusDir(filePath, item.Name)
	corpus := newFuzzCorpus(corpusDir)
	dict := extractFuzzDict(filePath, content)
	rng := &fuzzRNG{state: seed ^ fuzzSeedMix}
	pool := newFuzzWorkerPool(binPath, opts.Timeout)

	defer pool.close()

	initialSeedCount := len(corpus.entries)

	for execIdx := range maxIters {
		input, isMutated := selectAndMutateInput(rng, corpus.entries, dict, execIdx, initialSeedCount)

		outcome, execErr := pool.exec(input)
		if execErr != nil {
			return FuzzReport{}, fmt.Errorf("fuzz %s worker error: %w", item.DisplayName, execErr)
		}

		if outcome.crashed {
			return handleFuzzCrash(pool, corpus, item, input, outcome, execIdx+1)
		}

		if corpus.recordCoverage(outcome.cov) && isMutated {
			_, addErr := corpus.addInteresting(input, true)
			if addErr != nil {
				return FuzzReport{}, addErr
			}
		}
	}

	return FuzzReport{
		TargetName:   item.DisplayName,
		Executions:   maxIters,
		CorpusSize:   len(corpus.entries),
		EdgesCovered: corpus.edgesCovered,
		CrashPath:    "",
		CrashError:   "",
	}, nil
}

func handleFuzzCrash(
	pool *fuzzWorkerPool,
	corpus *fuzzCorpus,
	item DiscoveredItem,
	crashingInput []byte,
	outcome fuzzExecOutcome,
	execCount int,
) (FuzzReport, error) {
	minimized := crashingInput

	if !outcome.timedOut && len(crashingInput) > 0 {
		minimized = MinimizeCrash(crashingInput, func(cand []byte) bool {
			res, err := pool.exec(cand)
			if err != nil {
				return false
			}

			return res.crashed && !res.timedOut
		})
	}

	crashPath, saveErr := saveFuzzCrash(corpus.corpusDir, minimized)
	if saveErr != nil {
		return FuzzReport{}, saveErr
	}

	return FuzzReport{
		TargetName:   item.DisplayName,
		Executions:   execCount,
		CorpusSize:   len(corpus.entries),
		EdgesCovered: corpus.edgesCovered,
		CrashPath:    crashPath,
		CrashError:   outcome.errMsg,
	}, nil
}

// fuzzExecOutcome records the result of running a single fuzz input in the persistent worker.
type fuzzExecOutcome struct {
	cov      [fuzzCovMapSize]byte
	crashed  bool
	timedOut bool
	errMsg   string
}

type fuzzWorkerPool struct {
	binPath string
	timeout time.Duration
	worker  *fuzzWorker
}

func newFuzzWorkerPool(binPath string, timeout time.Duration) *fuzzWorkerPool {
	return &fuzzWorkerPool{
		binPath: binPath,
		timeout: timeout,
		worker:  nil,
	}
}

func (pool *fuzzWorkerPool) exec(input []byte) (fuzzExecOutcome, error) {
	if pool.worker == nil {
		started, err := startFuzzWorker(pool.binPath)
		if err != nil {
			return fuzzExecOutcome{}, err
		}

		pool.worker = started
	}

	outcome := pool.worker.execInput(pool.timeout, input)
	if outcome.crashed {
		pool.worker = nil
	}

	return outcome, nil
}

func (pool *fuzzWorkerPool) close() {
	if pool.worker != nil {
		pool.worker.closeGraceful()
		pool.worker = nil
	}
}

type fuzzWorker struct {
	cmd    *exec.Cmd
	stdinW *os.File
	respR  *os.File
	stdout *bytes.Buffer
	stderr *bytes.Buffer
	waitCh chan error
}

func startFuzzWorker(binPath string) (*fuzzWorker, error) {
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("create fuzz stdin pipe: %w", err)
	}

	respR, respW, err := os.Pipe()
	if err != nil {
		closeErr := closePipePair(stdinR, stdinW)
		if closeErr != nil {
			return nil, fmt.Errorf("create fuzz response pipe (%w): %w", closeErr, err)
		}

		return nil, fmt.Errorf("create fuzz response pipe: %w", err)
	}

	var (
		cmd    exec.Cmd
		stdout bytes.Buffer
		stderr bytes.Buffer
	)

	cmd.Path = binPath
	cmd.Args = []string{binPath}
	cmd.Stdin = stdinR
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.ExtraFiles = []*os.File{respW}

	startErr := cmd.Start()

	childCloseErr := closePipePair(stdinR, respW)

	if startErr != nil {
		parentCloseErr := closePipePair(stdinW, respR)
		if parentCloseErr != nil {
			return nil, fmt.Errorf("start fuzz worker %q (close failed: %w): %w", binPath, parentCloseErr, startErr)
		}

		return nil, fmt.Errorf("start fuzz worker %q: %w", binPath, startErr)
	}

	if childCloseErr != nil {
		return nil, fmt.Errorf("close child pipe ends for %q: %w", binPath, childCloseErr)
	}

	waitCh := make(chan error, 1)

	go func() {
		waitCh <- cmd.Wait()
	}()

	return &fuzzWorker{
		cmd:    &cmd,
		stdinW: stdinW,
		respR:  respR,
		stdout: &stdout,
		stderr: &stderr,
		waitCh: waitCh,
	}, nil
}

func closePipePair(first, second *os.File) error {
	var errs []error

	if first != nil {
		closeErr := first.Close()
		if closeErr != nil && !errors.Is(closeErr, os.ErrClosed) {
			errs = append(errs, closeErr)
		}
	}

	if second != nil {
		closeErr := second.Close()
		if closeErr != nil && !errors.Is(closeErr, os.ErrClosed) {
			errs = append(errs, closeErr)
		}
	}

	return errors.Join(errs...)
}

type fuzzIOResult struct {
	cov [fuzzCovMapSize]byte
	err error
}

func (worker *fuzzWorker) execInput(timeout time.Duration, input []byte) fuzzExecOutcome {
	if len(input) > maxFuzzInputBytes {
		input = input[:maxFuzzInputBytes]
	}

	payload := encodeFuzzPacket(input)

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	ioCh := make(chan fuzzIOResult, 1)

	go func() {
		var res fuzzIOResult

		_, writeErr := worker.stdinW.Write(payload)
		if writeErr != nil {
			res.err = writeErr
			ioCh <- res

			return
		}

		_, readErr := io.ReadFull(worker.respR, res.cov[:])
		res.err = readErr

		ioCh <- res
	}()

	select {
	case ioRes := <-ioCh:
		if ioRes.err == nil {
			return fuzzExecOutcome{cov: ioRes.cov, crashed: false, timedOut: false, errMsg: ""}
		}

		msg := worker.collectCrashOutput(ioRes.err)

		return fuzzExecOutcome{cov: ioRes.cov, crashed: true, timedOut: false, errMsg: msg}
	case <-ctx.Done():
		worker.killAndDrain(ioCh)

		return fuzzExecOutcome{
			cov:      [fuzzCovMapSize]byte{},
			crashed:  true,
			timedOut: true,
			errMsg:   fmt.Sprintf("timed out after %s", timeout),
		}
	}
}

func encodeFuzzPacket(input []byte) []byte {
	clampedLen := min(max(len(input), 0), maxFuzzInputBytes)
	packet := make([]byte, fuzzHeaderBytes+clampedLen)

	var headerLen uint32
	if clampedLen <= math.MaxUint32 {
		headerLen = uint32(clampedLen)
	}

	binary.LittleEndian.PutUint32(packet[:fuzzHeaderBytes], headerLen)
	copy(packet[fuzzHeaderBytes:], input[:clampedLen])

	return packet
}

func (worker *fuzzWorker) collectCrashOutput(ioErr error) string {
	closeErr := closePipePair(worker.stdinW, worker.respR)

	waitErr := <-worker.waitCh

	msg := strings.TrimSpace(worker.stderr.String())
	if msg != "" {
		return msg
	}

	if waitErr != nil {
		return waitErr.Error()
	}

	if closeErr != nil {
		return closeErr.Error()
	}

	return ioErr.Error()
}

func resolveFuzzCorpusDir(filePath, targetName string) string {
	dir := filepath.Dir(filePath)
	cur := dir

	for {
		_, err := os.Stat(filepath.Join(cur, "temzunari.toml"))
		if err == nil {
			return filepath.Join(cur, "testdata", "fuzz", targetName)
		}

		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}

		cur = parent
	}

	return filepath.Join(dir, "testdata", "fuzz", targetName)
}

func (worker *fuzzWorker) killAndDrain(ioCh <-chan fuzzIOResult) {
	var killErr error
	if worker.cmd.Process != nil {
		killErr = worker.cmd.Process.Kill()
	}

	closeErr := closePipePair(worker.stdinW, worker.respR)

	<-ioCh

	waitErr := <-worker.waitCh

	if killErr != nil && !errors.Is(killErr, os.ErrProcessDone) {
		worker.stderr.WriteString(killErr.Error())
	}

	if closeErr != nil && waitErr == nil {
		worker.stderr.WriteString(closeErr.Error())
	}
}

func (worker *fuzzWorker) closeGraceful() {
	var stdinCloseErr error
	if worker.stdinW != nil {
		stdinCloseErr = worker.stdinW.Close()
	}

	waitErr := <-worker.waitCh

	if stdinCloseErr != nil && !errors.Is(stdinCloseErr, os.ErrClosed) {
		worker.stderr.WriteString(stdinCloseErr.Error())
	}

	if waitErr != nil {
		worker.stderr.WriteString(waitErr.Error())
	}

	if worker.respR != nil {
		closeErr := worker.respR.Close()
		if closeErr != nil && !errors.Is(closeErr, os.ErrClosed) {
			worker.stderr.WriteString(closeErr.Error())
		}
	}
}

const fuzzHarnessHeader = `import std.os as __tmznr_fuzz_os;
import std.result as __tmznr_fuzz_result;

var __tmznr_cov_map: [256usize]Byte;
var __tmznr_cov_prev: USize = 0usize;

function __tmznr_cov_reset() {
    var __ci = 0usize;
    for (__ci < 256usize) {
        __tmznr_cov_map[__ci] = 0u8;
        __ci++;
    }
    __tmznr_cov_prev = 0usize;
}

function __tmznr_cov_hit(loc: USize) {
    const __idx = (__tmznr_cov_prev ^ loc) & 255usize;
    if (__tmznr_cov_map[__idx] < 255u8) {
        __tmznr_cov_map[__idx] = __tmznr_cov_map[__idx] + 1u8;
    }
    __tmznr_cov_prev = loc >> 1usize;
}
`

const fuzzHarnessIOHelpers = `

function __tmznr_fuzz_read_exact(fd: UInt32, dst: []Byte): Bool {
    const total = len(value: dst);
    var off = 0usize;
    for (off < total) {
        const res = __tmznr_fuzz_os.read(fd: fd, buf: dst[off:total]);
        switch (res) {
            case __tmznr_fuzz_result.Result.Ok(value: got): {
                if (got == 0usize) {
                    return false;
                }
                off += got;
            }
            case __tmznr_fuzz_result.Result.Err(error: _): {
                return false;
            }
        }
    }
    return true;
}

function __tmznr_fuzz_write_all(fd: UInt32, data: []const Byte): Bool {
    const total = len(value: data);
    var off = 0usize;
    for (off < total) {
        const res = __tmznr_fuzz_os.write(fd: fd, data: data[off:total]);
        switch (res) {
            case __tmznr_fuzz_result.Result.Ok(value: wrote): {
                if (wrote == 0usize) {
                    return false;
                }
                off += wrote;
            }
            case __tmznr_fuzz_result.Result.Err(error: _): {
                return false;
            }
        }
    }
    return true;
}
`

func synthesizeFuzzHarness(filePath, userSrc string, item DiscoveredItem) string {
	shebang, body := SplitShebang(userSrc)
	instrumented := instrumentFuzzSource(filePath, body)

	paramName := item.ParamName
	if paramName == "" {
		paramName = "data"
	}

	var builder strings.Builder

	builder.WriteString(shebang)
	builder.WriteString(fuzzHarnessHeader)
	builder.WriteString(instrumented)
	builder.WriteString(fuzzHarnessIOHelpers)
	fmt.Fprintf(&builder,
		"\nfunction main() {\n"+
			"    var hdr: [4usize]Byte;\n"+
			"    var buf: [%dusize]Byte;\n"+
			"    for (true) {\n"+
			"        if (!__tmznr_fuzz_read_exact(fd: 0u32, dst: hdr[0usize:4usize])) {\n"+
			"            break;\n"+
			"        }\n"+
			"        const input_len = USize(value: UInt32(value: hdr[0usize])\n"+
			"            | (UInt32(value: hdr[1usize]) << 8u32)\n"+
			"            | (UInt32(value: hdr[2usize]) << 16u32)\n"+
			"            | (UInt32(value: hdr[3usize]) << 24u32));\n"+
			"        if (input_len > %dusize) {\n"+
			"            break;\n"+
			"        }\n"+
			"        if (input_len > 0usize) {\n"+
			"            if (!__tmznr_fuzz_read_exact(fd: 0u32, dst: buf[0usize:input_len])) {\n"+
			"                break;\n"+
			"            }\n"+
			"        }\n"+
			"        __tmznr_cov_reset();\n"+
			"        %s(%s: buf[0usize:input_len]);\n"+
			"        if (!__tmznr_fuzz_write_all(fd: 3u32, data: __tmznr_cov_map[0usize:%dusize])) {\n"+
			"            break;\n"+
			"        }\n"+
			"    }\n"+
			"}\n",
		maxFuzzInputBytes, maxFuzzInputBytes, item.Name, paramName, fuzzCovMapSize,
	)

	return builder.String()
}

func compileFuzzHarness(
	compiler *driver.Compiler,
	workDir string,
	targetID int,
	filePath string,
	content string,
	item DiscoveredItem,
	opts RunOptions,
) (string, error) {
	stripped := StripMainFunction(filePath, content)
	harness := synthesizeFuzzHarness(filePath, stripped, item)
	binPath := filepath.Join(workDir, fmt.Sprintf("fuzzbin_%d", targetID))

	compOpts := driver.DefaultCompileOptions(nil, opts.Stderr)
	compOpts.OutputPath = binPath
	compOpts.Mode = mir.ModeReleaseSafe
	compOpts.AllowUnused = true
	compOpts.TestMode = true

	loader := opts.Loader
	if loader == nil {
		loader = sema.NewFSLoader(filepath.Dir(filePath))
	}

	compErr := compiler.CompileSource(filePath, harness, loader, compOpts)
	if compErr != nil {
		return "", fmt.Errorf("compile fuzz target %s: %w", item.DisplayName, compErr)
	}

	return binPath, nil
}

type covInsert struct {
	offset int
	locID  uint64
}

func instrumentFuzzSource(filePath, body string) string {
	fileSet := source.NewFileSet()
	srcFile := fileSet.Add(filePath, body)
	bag := diag.NewBag()

	tree, err := parser.Parse(srcFile, bag)
	if err != nil || bag.HasErrors() {
		return body
	}

	astFile, err := ast.Lower(tree, bag)
	if err != nil || bag.HasErrors() {
		return body
	}

	var (
		inserts []covInsert
		seq     uint64
	)

	for _, decl := range astFile.Decls {
		collectDeclCovInserts(decl, body, &inserts, &seq)
	}

	if len(inserts) == 0 {
		return body
	}

	return applyCovInserts(body, inserts)
}

func collectDeclCovInserts(decl ast.Decl, src string, inserts *[]covInsert, seq *uint64) {
	switch typed := decl.(type) {
	case *ast.FunctionDecl:
		if !typed.IsConst && typed.ExternABI == "" && typed.Body != nil {
			collectStmtCovInserts(typed.Body, src, inserts, seq)
		}
	case *ast.ImplementDecl:
		for _, method := range typed.Methods {
			if !method.IsConst && method.ExternABI == "" && method.Body != nil {
				collectStmtCovInserts(method.Body, src, inserts, seq)
			}
		}
	}
}

func nextCovLocID(seq *uint64) uint64 {
	*seq++

	return ((*seq * fuzzCovLocPrime) >> fuzzCovLocShift) & (fuzzCovMapSize - 1)
}

func collectStmtCovInserts(stmt ast.Stmt, src string, inserts *[]covInsert, seq *uint64) {
	if stmt == nil {
		return
	}

	switch typed := stmt.(type) {
	case *ast.BlockStmt:
		collectBlockCovInserts(typed, src, inserts, seq)
	case *ast.IfStmt:
		collectStmtCovInserts(typed.Then, src, inserts, seq)
		collectStmtCovInserts(typed.Else, src, inserts, seq)
	case *ast.ForStmt:
		collectStmtCovInserts(typed.Body, src, inserts, seq)
	case *ast.ForInStmt:
		collectStmtCovInserts(typed.Body, src, inserts, seq)
	case *ast.WhileLetStmt:
		collectStmtCovInserts(typed.Body, src, inserts, seq)
	case *ast.SwitchStmt:
		collectSwitchCovInserts(typed, src, inserts, seq)
	}
}

func collectBlockCovInserts(block *ast.BlockStmt, src string, inserts *[]covInsert, seq *uint64) {
	span := block.Span()
	if span.Start >= 0 && span.Start < len(src) && src[span.Start] == '{' {
		*inserts = append(*inserts, covInsert{offset: span.Start + 1, locID: nextCovLocID(seq)})
	}

	for _, child := range block.Stmts {
		collectStmtCovInserts(child, src, inserts, seq)
	}
}

func collectSwitchCovInserts(sw *ast.SwitchStmt, src string, inserts *[]covInsert, seq *uint64) {
	for _, swCase := range sw.Cases {
		if len(swCase.Stmts) == 0 {
			continue
		}

		if _, isBlock := swCase.Stmts[0].(*ast.BlockStmt); !isBlock {
			firstSpan := swCase.Stmts[0].Span()
			if firstSpan.Start >= 0 && firstSpan.Start <= len(src) {
				*inserts = append(*inserts, covInsert{offset: firstSpan.Start, locID: nextCovLocID(seq)})
			}
		}

		for _, child := range swCase.Stmts {
			collectStmtCovInserts(child, src, inserts, seq)
		}
	}
}

func applyCovInserts(src string, inserts []covInsert) string {
	slices.SortFunc(inserts, func(left, right covInsert) int {
		return cmp.Compare(left.offset, right.offset)
	})

	var builder strings.Builder

	cursor := 0
	lastOff := -1

	for _, ins := range inserts {
		if ins.offset == lastOff || ins.offset < cursor || ins.offset > len(src) {
			continue
		}

		builder.WriteString(src[cursor:ins.offset])
		fmt.Fprintf(&builder, " __tmznr_cov_hit(loc: %dusize); ", ins.locID)
		cursor = ins.offset
		lastOff = ins.offset
	}

	builder.WriteString(src[cursor:])

	return builder.String()
}

type fuzzCorpus struct {
	corpusDir    string
	entries      [][]byte
	seenHashes   map[[sha256.Size]byte]struct{}
	seenCov      [fuzzCovMapSize]byte
	edgesCovered int
}

func newFuzzCorpus(corpusDir string) *fuzzCorpus {
	corpus := &fuzzCorpus{
		corpusDir:    corpusDir,
		entries:      nil,
		seenHashes:   make(map[[sha256.Size]byte]struct{}),
		seenCov:      [fuzzCovMapSize]byte{},
		edgesCovered: 0,
	}

	defaultSeeds := [][]byte{
		{},
		{0},
		{'A'},
		{'A', 'B', 'C', 'D'},
		{0xff, 0x00, 0x7f, 0x80},
	}
	for _, seed := range defaultSeeds {
		corpus.addInMemory(seed)
	}

	corpus.loadSeedDir(corpusDir)

	return corpus
}

func (corpus *fuzzCorpus) addInMemory(input []byte) bool {
	sum := sha256.Sum256(input)
	if _, exists := corpus.seenHashes[sum]; exists {
		return false
	}

	corpus.seenHashes[sum] = struct{}{}
	corpus.entries = append(corpus.entries, slices.Clone(input))

	return true
}

func (corpus *fuzzCorpus) addInteresting(input []byte, persist bool) (bool, error) {
	if !corpus.addInMemory(input) {
		return false, nil
	}

	if !persist {
		return true, nil
	}

	mkErr := os.MkdirAll(corpus.corpusDir, fuzzDirPerm)
	if mkErr != nil {
		return true, fmt.Errorf("create fuzz corpus dir: %w", mkErr)
	}

	sum := sha256.Sum256(input)
	path := filepath.Join(corpus.corpusDir, "corpus-"+hex.EncodeToString(sum[:fuzzHashPrefixBytes]))

	writeErr := os.WriteFile(path, input, fuzzFilePerm)
	if writeErr != nil {
		return true, fmt.Errorf("write fuzz corpus input: %w", writeErr)
	}

	return true, nil
}

func (corpus *fuzzCorpus) loadSeedDir(corpusDir string) {
	entries, err := os.ReadDir(corpusDir)
	if err != nil {
		return
	}

	names := make([]string, 0, len(entries))

	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), "crash-") {
			continue
		}

		names = append(names, entry.Name())
	}

	slices.Sort(names)

	for _, name := range names {
		data, readErr := readRunnerFile(filepath.Join(corpusDir, name))
		if readErr == nil {
			corpus.addInMemory(data)
		}
	}
}

func (corpus *fuzzCorpus) recordCoverage(cov [fuzzCovMapSize]byte) bool {
	novel := false

	for idx, cnt := range cov {
		bucket := classifyCovBucket(cnt)
		if bucket == 0 {
			continue
		}

		prev := corpus.seenCov[idx]
		if (prev & bucket) == 0 {
			if prev == 0 {
				corpus.edgesCovered++
			}

			corpus.seenCov[idx] = prev | bucket
			novel = true
		}
	}

	return novel
}

func classifyCovBucket(cnt byte) byte {
	switch {
	case cnt == 0:
		return 0
	case cnt == 1:
		return fuzzBucket1
	case cnt == fuzzCount2:
		return fuzzBucket2
	case cnt < fuzzCount4:
		return fuzzBucket3
	case cnt < fuzzCount8:
		return fuzzBucket4To7
	case cnt < fuzzCount16:
		return fuzzBucket8To15
	case cnt < fuzzCount32:
		return fuzzBucket16To31
	case cnt < fuzzCount128:
		return fuzzBucket32To127
	default:
		return fuzzBucket128Plus
	}
}

type fuzzRNG struct {
	state uint64
}

func (rng *fuzzRNG) nextU64() uint64 {
	val := rng.state
	if val == 0 {
		val = fuzzDefaultState
	}

	val ^= val >> fuzzXorshiftA
	val ^= val << fuzzXorshiftB
	val ^= val >> fuzzXorshiftC
	rng.state = val

	return val * fuzzXorshiftMult
}

func (rng *fuzzRNG) nextByte() byte {
	return byte(rng.nextU64() & fuzzByteMask)
}

func (rng *fuzzRNG) nextU16() uint16 {
	return uint16(rng.nextU64() & fuzzU16Mask)
}

func (rng *fuzzRNG) intN(limit int) int {
	if limit <= 1 {
		return 0
	}

	return int(rng.nextU16()) % limit
}

func selectAndMutateInput(rng *fuzzRNG, corpus, dict [][]byte, iter, initialSeeds int) ([]byte, bool) {
	if iter < initialSeeds && iter < len(corpus) {
		return corpus[iter], false
	}

	out := slices.Clone(corpus[rng.intN(len(corpus))])
	out = applySingleMutation(rng, corpus, dict, out)

	return out, true
}

func applySingleMutation(rng *fuzzRNG, corpus, dict [][]byte, out []byte) []byte {
	kind := rng.intN(fuzzMutationKinds)
	if kind <= fuzzMutateDelete {
		return applyBasicMutation(rng, kind, out)
	}

	return applyAdvancedMutation(rng, kind, corpus, dict, out)
}

func applyBasicMutation(rng *fuzzRNG, kind int, out []byte) []byte {
	switch kind {
	case fuzzMutateFlipBit:
		return mutateFlipBit(rng, out)
	case fuzzMutateOverwriteByte:
		return mutateOverwriteByte(rng, out)
	case fuzzMutateInteresting:
		return mutateInterestingByte(rng, out)
	case fuzzMutateInsert:
		return mutateInsertByte(rng, out)
	case fuzzMutateDelete:
		return mutateDeleteByte(rng, out)
	default:
		return out
	}
}

func applyAdvancedMutation(rng *fuzzRNG, kind int, corpus, dict [][]byte, out []byte) []byte {
	switch kind {
	case fuzzMutateSplice:
		return mutateSplice(rng, corpus, out)
	case fuzzMutateArith:
		return mutateArithByte(rng, out)
	case fuzzMutateFreshSlice:
		return mutateFreshSlice(rng)
	case fuzzMutateDict:
		return mutateDictToken(rng, dict, out)
	default:
		return out
	}
}

func mutateDictToken(rng *fuzzRNG, dict [][]byte, out []byte) []byte {
	if len(dict) == 0 {
		return mutateOverwriteByte(rng, out)
	}

	tok := dict[rng.intN(len(dict))]
	if len(out) == 0 || rng.intN(fuzzMinChunkGranularity) == 0 {
		if len(out)+len(tok) > maxFuzzInputBytes {
			return out
		}

		pos := rng.intN(len(out) + 1)

		return slices.Insert(out, pos, tok...)
	}

	pos := rng.intN(len(out))
	for idx := range tok {
		if pos+idx >= len(out) {
			if len(out) < maxFuzzInputBytes {
				out = append(out, tok[idx])
			}

			continue
		}

		out[pos+idx] = tok[idx]
	}

	return out
}

func extractFuzzDict(filePath, content string) [][]byte {
	_, body := SplitShebang(content)

	astFile := parseASTForStrip(filePath, body)
	if astFile == nil {
		return nil
	}

	collector := fuzzDictCollector{
		seen: make(map[string]struct{}),
		dict: nil,
	}

	ast.Walk(astFile, func(node ast.Node) bool {
		collector.visit(node)

		return true
	})

	return collector.dict
}

type fuzzDictCollector struct {
	seen map[string]struct{}
	dict [][]byte
}

func (col *fuzzDictCollector) add(tok []byte) {
	if len(tok) == 0 || len(tok) > fuzzMaxDictTokenLen {
		return
	}

	key := string(tok)
	if _, exists := col.seen[key]; exists {
		return
	}

	col.seen[key] = struct{}{}

	cloned := slices.Clone(tok)
	col.dict = append(col.dict, cloned)
}

func (col *fuzzDictCollector) visit(node ast.Node) {
	switch typed := node.(type) {
	case *ast.ByteLit:
		col.add([]byte{typed.Value})
	case *ast.IntLit:
		if typed.Value <= fuzzMaxDictByteVal {
			col.add([]byte{byte(typed.Value)})
		}
	}
}

func mutateFlipBit(rng *fuzzRNG, out []byte) []byte {
	if len(out) == 0 {
		return append(out, rng.nextByte())
	}

	pos := rng.intN(len(out))
	bit := rng.nextByte() % fuzzBitsPerByte
	out[pos] ^= byte(1 << bit)

	return out
}

func mutateOverwriteByte(rng *fuzzRNG, out []byte) []byte {
	if len(out) == 0 {
		return append(out, rng.nextByte())
	}

	pos := rng.intN(len(out))
	out[pos] = rng.nextByte()

	return out
}

func mutateInterestingByte(rng *fuzzRNG, out []byte) []byte {
	interesting := [...]byte{0x00, 0x01, 0x7f, 0x80, 0xff, ' ', '\n', '0', 'A', 'Z', 'a', 'z'}
	chosen := interesting[rng.intN(len(interesting))]

	if len(out) == 0 {
		return append(out, chosen)
	}

	pos := rng.intN(len(out))
	out[pos] = chosen

	return out
}

func mutateInsertByte(rng *fuzzRNG, out []byte) []byte {
	if len(out) >= maxFuzzInputBytes {
		return out
	}

	pos := rng.intN(len(out) + 1)

	return slices.Insert(out, pos, rng.nextByte())
}

func mutateDeleteByte(rng *fuzzRNG, out []byte) []byte {
	if len(out) == 0 {
		return out
	}

	pos := rng.intN(len(out))

	return append(out[:pos], out[pos+1:]...)
}

func mutateSplice(rng *fuzzRNG, corpus [][]byte, out []byte) []byte {
	other := corpus[rng.intN(len(corpus))]
	if len(other) == 0 {
		return mutateInsertByte(rng, out)
	}

	splitA := rng.intN(len(out) + 1)
	splitB := rng.intN(len(other))

	spliced := make([]byte, 0, splitA+len(other)-splitB)
	spliced = append(spliced, out[:splitA]...)
	spliced = append(spliced, other[splitB:]...)

	if len(spliced) > maxFuzzInputBytes {
		return spliced[:maxFuzzInputBytes]
	}

	return spliced
}

func mutateArithByte(rng *fuzzRNG, out []byte) []byte {
	if len(out) == 0 {
		return append(out, rng.nextByte())
	}

	pos := rng.intN(len(out))
	step := rng.nextByte() % fuzzArithRange
	out[pos] = out[pos] + step - fuzzArithBias

	return out
}

func mutateFreshSlice(rng *fuzzRNG) []byte {
	sliceLen := 1 + rng.intN(fuzzMaxSliceLen)
	out := make([]byte, sliceLen)

	for idx := range sliceLen {
		out[idx] = rng.nextByte()
	}

	return out
}

// MinimizeCrash reduces a crashing input using delta debugging (ddmin: chunk removal,
// single-byte deletion, and byte value simplification) while preserving crash reproduction.
func MinimizeCrash(input []byte, reproduces func([]byte) bool) []byte {
	if len(input) == 0 || reproduces == nil {
		return slices.Clone(input)
	}

	budget := fuzzMinimizeBudget
	tryCand := func(cand []byte) bool {
		if budget <= 0 {
			return false
		}

		budget--

		return reproduces(cand)
	}

	if tryCand([]byte{}) {
		return []byte{}
	}

	best := slices.Clone(input)
	best = ddminChunks(best, tryCand)
	best = minimizeDeleteBytes(best, tryCand)
	best = minimizeSimplifyBytes(best, tryCand)

	return best
}

func ddminChunks(best []byte, tryCand func([]byte) bool) []byte {
	granularity := fuzzMinChunkGranularity

	for len(best) >= fuzzMinChunkGranularity {
		reduced, nextGran := ddminStep(best, granularity, tryCand)
		if reduced != nil {
			best = reduced
			granularity = nextGran

			continue
		}

		if granularity >= len(best) {
			break
		}

		granularity = min(granularity*fuzzMinChunkGranularity, len(best))
	}

	return best
}

func ddminStep(best []byte, granularity int, tryCand func([]byte) bool) ([]byte, int) {
	chunkSize := (len(best) + granularity - 1) / granularity

	for start := 0; start < len(best); start += chunkSize {
		end := min(start+chunkSize, len(best))
		if end-start == len(best) {
			continue
		}

		chunk := slices.Clone(best[start:end])
		if tryCand(chunk) {
			return chunk, fuzzMinChunkGranularity
		}
	}

	for start := 0; start < len(best); start += chunkSize {
		end := min(start+chunkSize, len(best))

		comp := make([]byte, 0, len(best)-(end-start))
		comp = append(comp, best[:start]...)
		comp = append(comp, best[end:]...)

		if tryCand(comp) {
			return comp, max(granularity-1, fuzzMinChunkGranularity)
		}
	}

	return nil, granularity
}

func minimizeDeleteBytes(best []byte, tryCand func([]byte) bool) []byte {
	for idx := 0; idx < len(best); {
		cand := make([]byte, 0, len(best)-1)
		cand = append(cand, best[:idx]...)
		cand = append(cand, best[idx+1:]...)

		if tryCand(cand) {
			best = cand

			continue
		}

		idx++
	}

	return best
}

func minimizeSimplifyBytes(best []byte, tryCand func([]byte) bool) []byte {
	candidates := [...]byte{0x00, '0', 'A', 'a'}

	for idx := range best {
		orig := best[idx]

		for _, simple := range candidates {
			if simple >= orig {
				continue
			}

			cand := slices.Clone(best)
			cand[idx] = simple

			if tryCand(cand) {
				best = cand

				break
			}
		}
	}

	return best
}

func saveFuzzCrash(corpusDir string, input []byte) (string, error) {
	mkErr := os.MkdirAll(corpusDir, fuzzDirPerm)
	if mkErr != nil {
		return "", fmt.Errorf("create fuzz crash dir: %w", mkErr)
	}

	sum := sha256.Sum256(input)
	path := filepath.Join(corpusDir, "crash-"+hex.EncodeToString(sum[:fuzzHashPrefixBytes]))

	writeErr := os.WriteFile(path, input, fuzzFilePerm)
	if writeErr != nil {
		return "", fmt.Errorf("write fuzz crash input: %w", writeErr)
	}

	return path, nil
}
