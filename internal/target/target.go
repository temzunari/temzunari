// Package target defines compilation target specifications shared across
// frontend, layout, middle-end, codegen, and linker layers.
package target

import (
	"errors"
	"fmt"
	"strings"
)

const (
	pointerSize32  = 4
	pointerSize64  = 8
	pointerAlign32 = 4
	pointerAlign64 = 8
	maxAlignWasm   = 16
	maxAlign64     = 16
)

// Arch identifies a target CPU architecture.
type Arch uint8

const (
	// ArchX86_64 is the 64-bit x86-64 / AMD64 architecture.
	ArchX86_64 Arch = iota
	// ArchAArch64 is the 64-bit ARMv8-A / AArch64 architecture.
	ArchAArch64
	// ArchWasm32 is the 32-bit WebAssembly architecture.
	ArchWasm32
)

// String returns the canonical lowercase architecture name.
func (arch Arch) String() string {
	switch arch {
	case ArchX86_64:
		return "x86_64"
	case ArchAArch64:
		return "aarch64"
	case ArchWasm32:
		return "wasm32"
	default:
		return "unknown"
	}
}

// OS identifies a target operating system or execution environment.
type OS uint8

const (
	// OSLinux targets Linux userspace with direct kernel syscalls.
	OSLinux OS = iota
	// OSFreestanding targets bare-metal environments without an OS runtime.
	OSFreestanding
	// OSWasi targets WebAssembly System Interface (WASI).
	OSWasi
	// OSUEFI targets UEFI firmware applications (PE32+).
	OSUEFI
	// OSMacOS targets Apple macOS (Mach-O).
	OSMacOS
	// OSWindows targets Microsoft Windows (PE/COFF).
	OSWindows
)

// String returns the canonical lowercase OS name.
func (osKind OS) String() string {
	switch osKind {
	case OSLinux:
		return "linux"
	case OSFreestanding:
		return "freestanding"
	case OSWasi:
		return "wasi"
	case OSUEFI:
		return "uefi"
	case OSMacOS:
		return "macos"
	case OSWindows:
		return "windows"
	default:
		return "unknown"
	}
}

// ABI identifies the calling convention and binary ABI.
type ABI uint8

const (
	// ABISysV is the System V AMD64 ABI.
	ABISysV ABI = iota
	// ABIAAPCS64 is the ARM64 Procedure Call Standard (AAPCS64).
	ABIAAPCS64
	// ABIWin64 is the Microsoft x64 / UEFI calling convention.
	ABIWin64
	// ABIWasm is the WebAssembly MVP/linear-memory ABI.
	ABIWasm
)

// ObjFormat identifies the executable/object binary container format.
type ObjFormat uint8

const (
	// FormatELF is ELF64 (Linux / freestanding).
	FormatELF ObjFormat = iota
	// FormatWasm is WebAssembly binary module format.
	FormatWasm
	// FormatPE is PE32+ / COFF (UEFI / Windows).
	FormatPE
	// FormatMachO is Mach-O 64-bit (macOS).
	FormatMachO
)

// Endian identifies target byte ordering.
type Endian uint8

const (
	// LittleEndian stores least-significant bytes first.
	LittleEndian Endian = iota
	// BigEndian stores most-significant bytes first.
	BigEndian
)

// Spec describes a complete compilation target.
type Spec struct {
	Name         string
	Arch         Arch
	OS           OS
	ABI          ABI
	Format       ObjFormat
	Endian       Endian
	PointerSize  uint64
	PointerAlign uint64
	MaxAlign     uint64
}

// PointerBits returns the target pointer width in bits (32 or 64).
func (spec Spec) PointerBits() uint64 {
	const bitsPerByte = 8

	return spec.PointerSize * bitsPerByte
}

// ErrUnknownTarget indicates an unsupported --target string.
var ErrUnknownTarget = errors.New("unknown compilation target")

// LinuxAMD64 returns the default x86_64-linux target specification.
func LinuxAMD64() Spec {
	return Spec{
		Name:         "x86_64-linux",
		Arch:         ArchX86_64,
		OS:           OSLinux,
		ABI:          ABISysV,
		Format:       FormatELF,
		Endian:       LittleEndian,
		PointerSize:  pointerSize64,
		PointerAlign: pointerAlign64,
		MaxAlign:     maxAlign64,
	}
}

// LinuxARM64 returns the aarch64-linux target specification.
func LinuxARM64() Spec {
	return Spec{
		Name:         "aarch64-linux",
		Arch:         ArchAArch64,
		OS:           OSLinux,
		ABI:          ABIAAPCS64,
		Format:       FormatELF,
		Endian:       LittleEndian,
		PointerSize:  pointerSize64,
		PointerAlign: pointerAlign64,
		MaxAlign:     maxAlign64,
	}
}

// FreestandingAMD64 returns the x86_64-freestanding target specification.
func FreestandingAMD64() Spec {
	return Spec{
		Name:         "x86_64-freestanding",
		Arch:         ArchX86_64,
		OS:           OSFreestanding,
		ABI:          ABISysV,
		Format:       FormatELF,
		Endian:       LittleEndian,
		PointerSize:  pointerSize64,
		PointerAlign: pointerAlign64,
		MaxAlign:     maxAlign64,
	}
}

// FreestandingARM64 returns the aarch64-freestanding target specification.
func FreestandingARM64() Spec {
	return Spec{
		Name:         "aarch64-freestanding",
		Arch:         ArchAArch64,
		OS:           OSFreestanding,
		ABI:          ABIAAPCS64,
		Format:       FormatELF,
		Endian:       LittleEndian,
		PointerSize:  pointerSize64,
		PointerAlign: pointerAlign64,
		MaxAlign:     maxAlign64,
	}
}

// Wasm32Freestanding returns the wasm32-freestanding target specification.
func Wasm32Freestanding() Spec {
	return Spec{
		Name:         "wasm32-freestanding",
		Arch:         ArchWasm32,
		OS:           OSFreestanding,
		ABI:          ABIWasm,
		Format:       FormatWasm,
		Endian:       LittleEndian,
		PointerSize:  pointerSize32,
		PointerAlign: pointerAlign32,
		MaxAlign:     maxAlignWasm,
	}
}

// Wasm32WASI returns the wasm32-wasi target specification.
func Wasm32WASI() Spec {
	return Spec{
		Name:         "wasm32-wasi",
		Arch:         ArchWasm32,
		OS:           OSWasi,
		ABI:          ABIWasm,
		Format:       FormatWasm,
		Endian:       LittleEndian,
		PointerSize:  pointerSize32,
		PointerAlign: pointerAlign32,
		MaxAlign:     maxAlignWasm,
	}
}

// UEFIAMD64 returns the x86_64-uefi target specification (PE32+ Win64 ABI).
func UEFIAMD64() Spec {
	return Spec{
		Name:         "x86_64-uefi",
		Arch:         ArchX86_64,
		OS:           OSUEFI,
		ABI:          ABIWin64,
		Format:       FormatPE,
		Endian:       LittleEndian,
		PointerSize:  pointerSize64,
		PointerAlign: pointerAlign64,
		MaxAlign:     maxAlign64,
	}
}

// MacOSARM64 returns the aarch64-macos target specification (Mach-O).
func MacOSARM64() Spec {
	return Spec{
		Name:         "aarch64-macos",
		Arch:         ArchAArch64,
		OS:           OSMacOS,
		ABI:          ABIAAPCS64,
		Format:       FormatMachO,
		Endian:       LittleEndian,
		PointerSize:  pointerSize64,
		PointerAlign: pointerAlign64,
		MaxAlign:     maxAlign64,
	}
}

// WindowsAMD64 returns the x86_64-windows target specification (PE/COFF).
func WindowsAMD64() Spec {
	return Spec{
		Name:         "x86_64-windows",
		Arch:         ArchX86_64,
		OS:           OSWindows,
		ABI:          ABIWin64,
		Format:       FormatPE,
		Endian:       LittleEndian,
		PointerSize:  pointerSize64,
		PointerAlign: pointerAlign64,
		MaxAlign:     maxAlign64,
	}
}

// Parse resolves a target triple/pair string into a Spec.
// An empty string resolves to the default LinuxAMD64 target.
func Parse(raw string) (Spec, error) {
	normalized := strings.ToLower(strings.TrimSpace(raw))

	if spec, ok := parseHostedTarget(normalized); ok {
		return spec, nil
	}

	if spec, ok := parseStandaloneTarget(normalized); ok {
		return spec, nil
	}

	return Spec{}, fmt.Errorf("%w %q", ErrUnknownTarget, raw)
}

func parseHostedTarget(normalized string) (Spec, bool) {
	switch normalized {
	case "", "x86_64-linux", "x86_64-linux-none":
		return LinuxAMD64(), true
	case "aarch64-linux", "arm64-linux":
		return LinuxARM64(), true
	case "aarch64-macos", "arm64-macos", "aarch64-darwin":
		return MacOSARM64(), true
	case "x86_64-windows", "x86_64-windows-msvc":
		return WindowsAMD64(), true
	default:
		var zero Spec

		return zero, false
	}
}

func parseStandaloneTarget(normalized string) (Spec, bool) {
	switch normalized {
	case "x86_64-freestanding":
		return FreestandingAMD64(), true
	case "aarch64-freestanding", "arm64-freestanding":
		return FreestandingARM64(), true
	case "wasm32", "wasm32-freestanding":
		return Wasm32Freestanding(), true
	case "wasm32-wasi":
		return Wasm32WASI(), true
	case "x86_64-uefi":
		return UEFIAMD64(), true
	default:
		var zero Spec

		return zero, false
	}
}
