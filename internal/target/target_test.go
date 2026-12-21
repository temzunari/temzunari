package target_test

import (
	"errors"
	"testing"

	"github.com/temzunari/temzunari/internal/target"
)

func TestParseValidTargets(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw  string
		want target.Spec
	}{
		{"", target.LinuxAMD64()},
		{"  X86_64-LINUX-NONE ", target.LinuxAMD64()},
		{"aarch64-linux", target.LinuxARM64()},
		{"arm64-linux", target.LinuxARM64()},
		{"x86_64-freestanding", target.FreestandingAMD64()},
		{"aarch64-freestanding", target.FreestandingARM64()},
		{"arm64-freestanding", target.FreestandingARM64()},
		{"wasm32", target.Wasm32Freestanding()},
		{"wasm32-freestanding", target.Wasm32Freestanding()},
		{"wasm32-wasi", target.Wasm32WASI()},
		{"x86_64-uefi", target.UEFIAMD64()},
		{"aarch64-macos", target.MacOSARM64()},
		{"arm64-macos", target.MacOSARM64()},
		{"aarch64-darwin", target.MacOSARM64()},
		{"x86_64-windows", target.WindowsAMD64()},
		{"x86_64-windows-msvc", target.WindowsAMD64()},
	}

	for _, testCase := range cases {
		t.Run(testCase.raw, func(t *testing.T) {
			t.Parallel()

			spec, err := target.Parse(testCase.raw)
			if err != nil {
				t.Fatalf("Parse(%q) failed: %v", testCase.raw, err)
			}

			if spec != testCase.want || spec.PointerBits() != testCase.want.PointerSize*8 {
				t.Fatalf("Parse(%q) = %+v, want %+v", testCase.raw, spec, testCase.want)
			}
		})
	}
}

func TestParseUnknownTargetAndStringers(t *testing.T) {
	t.Parallel()

	for _, bad := range []string{"riscv64-linux", "x86_64-freebsd", "invalid"} {
		_, err := target.Parse(bad)
		if !errors.Is(err, target.ErrUnknownTarget) {
			t.Fatalf("Parse(%q) err = %v, want ErrUnknownTarget", bad, err)
		}
	}

	archCases := []struct {
		arch target.Arch
		want string
	}{
		{target.ArchX86_64, "x86_64"},
		{target.ArchAArch64, "aarch64"},
		{target.ArchWasm32, "wasm32"},
		{target.Arch(99), "unknown"},
	}

	for _, archCase := range archCases {
		if got := archCase.arch.String(); got != archCase.want {
			t.Fatalf("Arch(%d).String() = %q, want %q", archCase.arch, got, archCase.want)
		}
	}

	osCases := []struct {
		osKind target.OS
		want   string
	}{
		{target.OSLinux, "linux"},
		{target.OSFreestanding, "freestanding"},
		{target.OSWasi, "wasi"},
		{target.OSUEFI, "uefi"},
		{target.OSMacOS, "macos"},
		{target.OSWindows, "windows"},
		{target.OS(99), "unknown"},
	}

	for _, osCase := range osCases {
		if got := osCase.osKind.String(); got != osCase.want {
			t.Fatalf("OS(%d).String() = %q, want %q", osCase.osKind, got, osCase.want)
		}
	}
}
