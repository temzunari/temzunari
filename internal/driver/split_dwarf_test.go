package driver_test

import (
	"bytes"
	"debug/elf"
	"os"
	"path/filepath"
	"testing"

	"github.com/temzunari/temzunari/internal/driver"
	"github.com/temzunari/temzunari/internal/mir"
)

func TestEmitObjAndDeterministicArchive(t *testing.T) {
	t.Parallel()

	src := `public extern "C" function add_pair(a: Int64, b: Int64): Int64 {
    return a + b;
}

function main() {
    const _r = add_pair(a: 20i64, b: 22i64);
}
`
	dir := t.TempDir()
	compiler := driver.NewCompiler()

	verifyEmitRelocObj(t, compiler, src, filepath.Join(dir, "sample.o"))
	verifyDeterministicArchive(t, compiler, src, dir)
}

func verifyEmitRelocObj(t *testing.T, compiler *driver.Compiler, src, objPath string) {
	t.Helper()

	opts := driver.DefaultCompileOptions(nil, nil)
	opts.Emit = driver.EmitObj
	opts.OutputPath = objPath

	err := compiler.CompileSource("sample.tmznr", src, nil, opts)
	if err != nil {
		t.Fatalf("CompileSource(--emit=obj) failed: %v", err)
	}

	elfObj, openErr := elf.Open(objPath)
	if openErr != nil {
		t.Fatalf("elf.Open(.o) failed: %v", openErr)
	}

	defer func() { _ = elfObj.Close() }()

	if elfObj.Type != elf.ET_REL {
		t.Fatalf("expected ET_REL object, got %v", elfObj.Type)
	}
}

func verifyDeterministicArchive(t *testing.T, compiler *driver.Compiler, src, dir string) {
	t.Helper()

	arPath1 := filepath.Join(dir, "libsample1.a")
	arPath2 := filepath.Join(dir, "libsample2.a")

	opts := driver.DefaultCompileOptions(nil, nil)
	opts.Emit = driver.EmitArchive
	opts.OutputPath = arPath1

	err := compiler.CompileSource("sample.tmznr", src, nil, opts)
	if err != nil {
		t.Fatalf("CompileSource(--emit=archive #1) failed: %v", err)
	}

	opts.OutputPath = arPath2

	err = compiler.CompileSource("sample.tmznr", src, nil, opts)
	if err != nil {
		t.Fatalf("CompileSource(--emit=archive #2) failed: %v", err)
	}

	root, rootErr := os.OpenRoot(dir)
	if rootErr != nil {
		t.Fatalf("open root dir: %v", rootErr)
	}

	defer func() { _ = root.Close() }()

	raw1, err1 := root.ReadFile("libsample1.a")
	raw2, err2 := root.ReadFile("libsample2.a")

	if err1 != nil || err2 != nil {
		t.Fatalf("read archives failed: err1=%v err2=%v", err1, err2)
	}

	if !bytes.HasPrefix(raw1, []byte("!<arch>\n")) {
		t.Fatalf("archive missing !<arch>\\n header")
	}

	if !bytes.Equal(raw1, raw2) {
		t.Fatalf("expected deterministic archive bytes across repeated builds")
	}
}

func TestSecurityOptOutFlags(t *testing.T) {
	t.Parallel()

	src := `function big_frame(x: Int64): Int64 {
    var buf: [1024usize]Int64;
    buf[0usize] = x;
    return buf[0usize];
}

function main() {
    const _v = big_frame(x: 7i64);
}
`
	dir := t.TempDir()
	outPath := filepath.Join(dir, "no_sec")

	compiler := driver.NewCompiler()

	opts := driver.DefaultCompileOptions(nil, nil)
	opts.Mode = mir.ModeReleaseSafe
	opts.OutputPath = outPath
	opts.NoCET = true
	opts.NoRELRO = true
	opts.NoStackClash = true

	err := compiler.CompileSource("no_sec.tmznr", src, nil, opts)
	if err != nil {
		t.Fatalf("CompileSource(NoCET/NoRELRO/NoStackClash) failed: %v", err)
	}

	elfBin, openErr := elf.Open(outPath)
	if openErr != nil {
		t.Fatalf("elf.Open failed: %v", openErr)
	}

	defer func() { _ = elfBin.Close() }()

	if elfBin.Section(".note.gnu.property") != nil {
		t.Fatalf("expected .note.gnu.property omitted when NoCET=true")
	}

	const ptGnuRelro = elf.ProgType(0x6474e552)
	for _, prog := range elfBin.Progs {
		if prog.Type == ptGnuRelro {
			t.Fatalf("expected PT_GNU_RELRO omitted when NoRELRO=true")
		}
	}
}

func TestDWARF5RichTypesStackAndFloatParams(t *testing.T) {
	t.Parallel()

	src := `type Color enum {
    Red
    Green
    Blue
}

type Pair struct {
    a: Int64
    b: Float64
}

function many_args(
    a: Int64, b: Int64, c: Int64, d: Int64, e: Int64, f: Int64, g: Int64,
    x: Float64, y: Float32, col: Color, p: *const Pair
): Int64 {
    const local_sum = a + b + c + d + e + f + g;
    var acc = local_sum;
    if (x > 0.0f64 && y > 0.0f32 && col == Color.Red) {
        acc = acc + p.a;
    }
    return acc;
}

function main() {
    const pair = Pair(a: 1i64, b: 2.0f64);
    const _r = many_args(
        a: 1i64, b: 2i64, c: 3i64, d: 4i64, e: 5i64, f: 6i64, g: 7i64,
        x: 1.5f64, y: 2.5f32, col: Color.Red, p: &pair,
    );
}
`
	outPath := filepath.Join(t.TempDir(), "dwarf_rich")

	compiler := driver.NewCompiler()

	opts := driver.DefaultCompileOptions(nil, nil)
	opts.Mode = mir.ModeDebug
	opts.EmitSFrame = true
	opts.OutputPath = outPath

	err := compiler.CompileSource("dwarf_rich.tmznr", src, nil, opts)
	if err != nil {
		t.Fatalf("CompileSource failed: %v", err)
	}

	verifyDWARF5AndSFrame(t, outPath)
}

func verifyDWARF5AndSFrame(t *testing.T, outPath string) {
	t.Helper()

	elfBin, openErr := elf.Open(outPath)
	if openErr != nil {
		t.Fatalf("elf.Open failed: %v", openErr)
	}

	defer func() { _ = elfBin.Close() }()

	_, dwarfErr := elfBin.DWARF()
	if dwarfErr != nil {
		t.Fatalf("Go debug/elf.DWARF() failed to parse emitted DWARF 5: %v", dwarfErr)
	}

	const ptGnuSFrame = elf.ProgType(0x6474e554)

	hasSFramePhdr := false

	for _, prog := range elfBin.Progs {
		if prog.Type == ptGnuSFrame {
			hasSFramePhdr = true
		}
	}

	if !hasSFramePhdr {
		t.Fatalf("expected PT_GNU_SFRAME program header when EmitSFrame=true")
	}
}
