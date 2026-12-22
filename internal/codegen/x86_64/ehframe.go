package x86_64

import (
	"encoding/binary"
	"math"
)

const (
	dwLenFieldSize          = 4
	dwRecordAlign           = 8
	dwMinPrologueSize       = 4
	dwPushRbpAdvance        = 1
	dwEndbrLen              = 4
	dwEndbrPushAdvance      = 5
	dwMovRbpRspAdvance      = 3
	dwSubRspImm8Len         = 4
	dwSubRspImm32Len        = 7
	dwStackProbeLen         = 42
	dwCFAValFrameOffset     = 16
	dwCFASavedRBPFactor     = 2
	dwCFAInitialOffset      = 8
	dwCFAAdvanceLoc1   byte = 0x02
	dwCFAAdvanceLoc2   byte = 0x03
	dwCFAAdvanceLoc4   byte = 0x04
	dwCFAAdvanceLoc    byte = 0x40
	dwCFAAdvanceMax6   uint = 63
	dwCFADefCFAOffset  byte = 0x0e
	dwCFADefCFAReg     byte = 0x0d
	dwCFADefCFA        byte = 0x0c
	dwCFAOffset        byte = 0x80
	dwRegRBX           byte = 3
	dwRegRBP           byte = 6
	dwRegRSP           byte = 7
	dwRegR12           byte = 12
	dwRegR13           byte = 13
	dwRegR14           byte = 14
	dwRegR15           byte = 15
	dwRegRIP           byte = 16
	dwDataAlignNeg8    byte = 0x78
	dwEHPEPcrelSdata4  byte = 0x1b
	ulebLow7Mask            = 0x7f
	ulebContBit        byte = 0x80
	ulebShiftBits           = 7
)

// FuncEhFrame pairs a single function's self-contained CIE+FDE `.eh_frame` fragment with its PC32 relocation.
type FuncEhFrame struct {
	Symbol string
	Bytes  []byte
	Reloc  DataReloc
}

type prologueCFAStep struct {
	pcOffset   uint64
	cfaOffset  uint64
	savedReg   PhysReg
	hasSaveReg bool
}

// computeRSPPrologueCFASteps computes exact PC offsets and RSP-based CFA offsets for
// a frame-pointer-omitted function prologue (`[endbr64] push callee... [sub rsp, N | stack_probe]`).
func computeRSPPrologueCFASteps(machFn *MachFunc, emitCET bool) []prologueCFAStep {
	steps := make([]prologueCFAStep, 0, len(machFn.CalleeSaved)+1)
	pcOff := uint64(0)
	cfa := uint64(dwCFAInitialOffset)

	if emitCET {
		pcOff += dwEndbrLen
	}

	for _, reg := range machFn.CalleeSaved {
		pushLen := uint64(1)
		if byte(reg) >= extRegSplit {
			pushLen = 2
		}

		pcOff += pushLen
		cfa += slotSizeBytes
		steps = append(steps, prologueCFAStep{
			pcOffset:   pcOff,
			cfaOffset:  cfa,
			savedReg:   reg,
			hasSaveReg: true,
		})
	}

	if machFn.FrameSize > 0 {
		subLen := uint64(dwSubRspImm32Len)

		switch {
		case machFn.FrameSize >= stackProbePage && !machFn.DisableStackClash:
			subLen = dwStackProbeLen
		case machFn.FrameSize <= math.MaxInt8:
			subLen = dwSubRspImm8Len
		}

		pcOff += subLen
		cfa += uint64(machFn.FrameSize)
		steps = append(steps, prologueCFAStep{
			pcOffset:   pcOff,
			cfaOffset:  cfa,
			savedReg:   NoPhysReg,
			hasSaveReg: false,
		})
	}

	return steps
}

// BuildPerFuncEhFrame emits one self-contained CIE+FDE `.eh_frame` fragment per function symbol
// (without trailing zero terminator) so linker `--gc-sections` can discard dead functions and their FDEs.
func BuildPerFuncEhFrame(machMod *MachModule, textSyms []TextSymbol) []FuncEhFrame {
	if len(textSyms) == 0 {
		return nil
	}

	funcByName := make(map[string]*MachFunc, len(machMod.Funcs))
	for _, machFn := range machMod.Funcs {
		funcByName[machFn.Name] = machFn
	}

	cieRecord := appendDwarfRecord(nil, buildX64CIEBody())
	out := make([]FuncEhFrame, 0, len(textSyms))

	for _, sym := range textSyms {
		buf := make([]byte, len(cieRecord))
		copy(buf, cieRecord)

		fdeStart := len(buf)
		fde, pcBeginOff := buildFuncFDEBody(machMod, funcByName[sym.Name], sym, fdeStart, 0)
		buf = appendDwarfRecord(buf, fde)

		out = append(out, FuncEhFrame{
			Symbol: sym.Name,
			Bytes:  buf,
			Reloc: DataReloc{
				Offset: pcBeginOff,
				Symbol: sym.Name,
				Addend: 0,
			},
		})
	}

	return out
}

func buildFuncFDEBody(
	machMod *MachModule,
	machFn *MachFunc,
	sym TextSymbol,
	fdeStart, cieStart int,
) ([]byte, uint64) {
	// FDE body: [CIE_pointer:4][pc_begin:4 (PC32 reloc)][pc_range:4][aug_len:1][CFI ops...]
	var fde []byte
	// CIE_pointer = offset of this field - cieStart = (fdeStart + 4) - cieStart.
	ciePtr := ehLenToU32((fdeStart + dwLenFieldSize) - cieStart)
	fde = binary.LittleEndian.AppendUint32(fde, ciePtr)

	pcBeginOff := uint64(max(fdeStart+dwLenFieldSize+len(fde), 0))
	fde = binary.LittleEndian.AppendUint32(fde, 0) // patched via R_X86_64_PC32
	fde = binary.LittleEndian.AppendUint32(fde, ehU64ToU32(sym.Size))
	fde = append(fde, 0) // augmentation data length = 0

	if machFn == nil || machFn.Naked {
		return fde, pcBeginOff
	}

	if machFn.OmitFramePointer {
		fde = appendRSPPrologueCFI(fde, machFn, machMod.EmitCET, sym.Size)

		return fde, pcBeginOff
	}

	// Standard frame-pointer prologue CFI for non-naked functions:
	//   [endbr64 (4B if EmitCET)] push rbp (1B); mov rbp, rsp (3B); push callee...
	if sym.Size >= dwMinPrologueSize {
		advPush := byte(dwPushRbpAdvance)
		if machMod.EmitCET {
			advPush = dwEndbrPushAdvance // 4B endbr64 + 1B push rbp
		}

		// DW_CFA_advance_loc (0x40 | delta)
		fde = append(fde, dwCFAAdvanceLoc|advPush)
		// DW_CFA_def_cfa_offset (0x0e), 16
		fde = append(fde, dwCFADefCFAOffset, dwCFAValFrameOffset)
		// DW_CFA_offset (0x80 | reg6=RBP), factor 2 (offset -16 from CFA)
		fde = append(fde, dwCFAOffset|dwRegRBP, dwCFASavedRBPFactor)
		// DW_CFA_advance_loc (3 bytes for `mov rbp, rsp`)
		fde = append(fde, dwCFAAdvanceLoc|dwMovRbpRspAdvance)
		// DW_CFA_def_cfa_register (0x0d), reg6=RBP
		fde = append(fde, dwCFADefCFAReg, dwRegRBP)

		fde = appendFPCalleeSavedCFI(fde, machFn, uint64(advPush)+dwMovRbpRspAdvance, sym.Size)
	}

	return fde, pcBeginOff
}

func appendFPCalleeSavedCFI(fde []byte, machFn *MachFunc, pcOff, symSize uint64) []byte {
	const firstCalleeSavedFactor uint64 = 3 // CFA - 24 (after return addr at -8 and RBP at -16)

	for idx, reg := range machFn.CalleeSaved {
		pushLen := uint64(1)
		if byte(reg) >= extRegSplit {
			pushLen = 2
		}

		if pcOff+pushLen > symSize {
			break
		}

		pcOff += pushLen
		fde = appendCFAAdvanceLoc(fde, pushLen)

		if dwReg, ok := dwarfCalleeSavedReg(reg); ok {
			fde = append(fde, dwCFAOffset|dwReg)
			fde = appendULEB128(fde, firstCalleeSavedFactor+uint64(idx))
		}
	}

	return fde
}

func appendRSPPrologueCFI(fde []byte, machFn *MachFunc, emitCET bool, symSize uint64) []byte {
	steps := computeRSPPrologueCFASteps(machFn, emitCET)
	lastPC := uint64(0)

	for _, step := range steps {
		if step.pcOffset > symSize {
			break
		}

		fde = appendCFAAdvanceLoc(fde, step.pcOffset-lastPC)
		lastPC = step.pcOffset

		fde = append(fde, dwCFADefCFAOffset)
		fde = appendULEB128(fde, step.cfaOffset)

		if step.hasSaveReg {
			if dwReg, ok := dwarfCalleeSavedReg(step.savedReg); ok {
				fde = append(fde, dwCFAOffset|dwReg)
				fde = appendULEB128(fde, step.cfaOffset/slotSizeBytes)
			}
		}
	}

	return fde
}

func dwarfCalleeSavedReg(reg PhysReg) (byte, bool) {
	type dwRegEntry struct {
		num   byte
		valid bool
	}

	table := [...]dwRegEntry{
		RBX: {num: dwRegRBX, valid: true},
		RBP: {num: dwRegRBP, valid: true},
		R12: {num: dwRegR12, valid: true},
		R13: {num: dwRegR13, valid: true},
		R14: {num: dwRegR14, valid: true},
		R15: {num: dwRegR15, valid: true},
	}

	if int(reg) < len(table) && table[reg].valid {
		return table[reg].num, true
	}

	return 0, false
}

func appendCFAAdvanceLoc(buf []byte, delta uint64) []byte {
	switch {
	case delta == 0:
		return buf
	case delta <= uint64(dwCFAAdvanceMax6):
		return append(buf, dwCFAAdvanceLoc|byte(delta))
	case delta <= math.MaxUint8:
		return append(buf, dwCFAAdvanceLoc1, byte(delta))
	case delta <= math.MaxUint16:
		buf = append(buf, dwCFAAdvanceLoc2)

		return binary.LittleEndian.AppendUint16(buf, uint16(delta))
	default:
		buf = append(buf, dwCFAAdvanceLoc4)

		return binary.LittleEndian.AppendUint32(buf, ehU64ToU32(delta))
	}
}

func appendULEB128(buf []byte, val uint64) []byte {
	for {
		chunk := byte(val & ulebLow7Mask)
		val >>= ulebShiftBits

		if val != 0 {
			chunk |= ulebContBit
		}

		buf = append(buf, chunk)
		if val == 0 {
			return buf
		}
	}
}

// BuildEhFrame emits a System V AMD64 DWARF CFI `.eh_frame` section (1 CIE + 1 FDE per function)
// using DW_EH_PE_pcrel | DW_EH_PE_sdata4 (0x1B) PC-relative function references.
func BuildEhFrame(machMod *MachModule, textSyms []TextSymbol) ([]byte, []DataReloc) {
	if len(textSyms) == 0 {
		return nil, nil
	}

	funcByName := make(map[string]*MachFunc, len(machMod.Funcs))
	for _, machFn := range machMod.Funcs {
		funcByName[machFn.Name] = machFn
	}

	var (
		buf    []byte
		relocs []DataReloc
	)

	// 1. Common Information Entry (CIE) at offset 0.
	cieStart := len(buf)
	cieBody := buildX64CIEBody()
	buf = appendDwarfRecord(buf, cieBody)

	// 2. One Frame Description Entry (FDE) per encoded function symbol.
	for _, sym := range textSyms {
		fdeStart := len(buf)
		fde, pcBeginOff := buildFuncFDEBody(machMod, funcByName[sym.Name], sym, fdeStart, cieStart)
		buf = appendDwarfRecord(buf, fde)

		relocs = append(relocs, DataReloc{
			Offset: pcBeginOff,
			Symbol: sym.Name,
			Addend: 0,
		})
	}

	// 3. Zero-length terminator required by `.eh_frame` ABI.
	buf = binary.LittleEndian.AppendUint32(buf, 0)

	return buf, relocs
}

func buildX64CIEBody() []byte {
	var cie []byte

	cie = binary.LittleEndian.AppendUint32(cie, 0) // CIE_id = 0 in .eh_frame
	cie = append(cie, 1)                           // version = 1
	cie = append(cie, 'z', 'R', 0)                 // augmentation string = "zR\0"
	cie = append(cie, 1)                           // code_alignment_factor = 1 (ULEB128)
	cie = append(cie, dwDataAlignNeg8)             // data_alignment_factor = -8 (SLEB128)
	cie = append(cie, dwRegRIP)                    // return_address_register = 16 (RIP)
	cie = append(cie, 1)                           // augmentation data length = 1
	cie = append(cie, dwEHPEPcrelSdata4)           // DW_EH_PE_pcrel | DW_EH_PE_sdata4
	// Initial CFI instructions:
	//   DW_CFA_def_cfa (0x0c), reg7=RSP, offset 8
	//   DW_CFA_offset (0x80 | reg16=RIP), factor 1 (-8 from CFA)
	cie = append(cie, dwCFADefCFA, dwRegRSP, dwCFAInitialOffset)
	cie = append(cie, dwCFAOffset|dwRegRIP, 1)

	return cie
}

func appendDwarfRecord(buf, body []byte) []byte {
	// Pad body so (4 + len(body)) is a multiple of 8 bytes (using DW_CFA_nop = 0).
	rem := (dwLenFieldSize + len(body)) % dwRecordAlign
	if rem != 0 {
		body = append(body, make([]byte, dwRecordAlign-rem)...)
	}

	buf = binary.LittleEndian.AppendUint32(buf, ehLenToU32(len(body)))
	buf = append(buf, body...)

	return buf
}

func ehLenToU32(val int) uint32 {
	if val <= 0 {
		return 0
	}

	if val > math.MaxUint32 {
		return math.MaxUint32
	}

	return uint32(val)
}

func ehU64ToU32(val uint64) uint32 {
	if val > math.MaxUint32 {
		return math.MaxUint32
	}

	return uint32(val)
}
