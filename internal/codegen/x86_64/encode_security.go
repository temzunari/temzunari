package x86_64

const (
	prefixFS           byte   = 0x64
	opXorRegMem        byte   = 0x33
	opModRMSIBDisp32   byte   = 0x04
	sibDisp32Only      byte = 0x25
	canaryFSOffset     uint32 = 0x28
	canaryJmpSkipCall  byte = 5
	endbr64B0          byte = 0xF3
	endbr64B1          byte = 0x0F
	endbr64B2         byte   = 0x1E
	endbr64B3         byte   = 0xFA
	sibNoIndexEncoded byte   = 4 << 3
	sibRegLow3Mask    byte   = 7
)

func (enc *encoder) encodeSecurityOrTLSInst(inst *MachInst) (bool, error) {
	if inst.Op == MOpEndbr64 {
		enc.code = append(enc.code, endbr64B0, endbr64B1, endbr64B2, endbr64B3)

		return true, nil
	}

	if inst.Op == MOpTLSAddr {
		return true, enc.encodeTLSAddr(inst)
	}

	if inst.Op == MOpCanarySet {
		return true, enc.encodeCanarySet(inst)
	}

	if inst.Op == MOpCanaryCheck {
		return true, enc.encodeCanaryCheck(inst)
	}

	return false, nil
}

// encodeTLSAddr emits x86-64 Local Exec TLS addressing:
//
//	mov dst, qword ptr fs:[0]
//	lea dst, [dst + sym@TPOFF32]
func (enc *encoder) encodeTLSAddr(inst *MachInst) error {
	dst, err := requirePhys(inst.Dst)
	if err != nil {
		return err
	}

	// 1. mov dst, qword ptr fs:[0]
	enc.code = append(enc.code, prefixFS)
	enc.emitREX(true, dst, 0, false)
	enc.code = append(enc.code, opMovLoad, modRM(modMem, byte(dst), opModRMSIBDisp32), sibDisp32Only)
	enc.emitU32(0)

	// 2. lea dst, [dst + disp32] (forced disp32 with R_X86_64_TPOFF32 relocation)
	enc.emitREX(true, dst, dst, false)
	enc.code = append(enc.code, opLea)

	if byte(dst)&7 == rmRSPOrR12 {
		enc.code = append(enc.code, modRM(modDisp32, byte(dst), rmRSPOrR12), sibBaseOnly(dst))
	} else {
		enc.code = append(enc.code, modRM(modDisp32, byte(dst), byte(dst)))
	}

	relocOffset := uint64(len(enc.code))
	enc.emitU32(0)
	enc.relocs = append(enc.relocs, TextReloc{
		Offset: relocOffset,
		Symbol: inst.Sym,
		Kind:   RelocTPOFF32,
		Addend: 0,
	})

	return nil
}

// encodeCanarySet emits:
//
//	mov r10, qword ptr fs:[0x28]
//	mov qword ptr [base + disp], r10
func (enc *encoder) encodeCanarySet(inst *MachInst) error {
	enc.code = append(enc.code, prefixFS)
	enc.emitREX(true, ScratchRegB, 0, false)
	enc.code = append(enc.code, opMovLoad, modRM(modMem, byte(ScratchRegB), opModRMSIBDisp32), sibDisp32Only)
	enc.emitU32(canaryFSOffset)

	base := PReg(RBP)
	if inst.Dst.IsValid() && inst.Dst.IsPhys {
		base = inst.Dst
	}

	storeInst := makeMovStore(Size64, base, PReg(ScratchRegB), inst.Disp)

	return enc.encodeMovStore(&storeInst)
}

// encodeCanaryCheck emits:
//
//	mov r10, qword ptr [base + disp]
//	xor r10, qword ptr fs:[0x28]
//	je +5
//	call __stack_chk_fail
func (enc *encoder) encodeCanaryCheck(inst *MachInst) error {
	base := PReg(RBP)
	if inst.Src.IsValid() && inst.Src.IsPhys {
		base = inst.Src
	}

	loadInst := makeMovLoad(Size64, PReg(ScratchRegB), base, inst.Disp)

	err := enc.encodeMovLoad(&loadInst)
	if err != nil {
		return err
	}

	enc.code = append(enc.code, prefixFS)
	enc.emitREX(true, ScratchRegB, 0, false)
	enc.code = append(enc.code, opXorRegMem, modRM(modMem, byte(ScratchRegB), opModRMSIBDisp32), sibDisp32Only)
	enc.emitU32(canaryFSOffset)

	// je +5 (skips 5-byte `call rel32` instruction).
	enc.code = append(enc.code, opJccRel8Base|byte(CCE), canaryJmpSkipCall)
	enc.encodeCallSym(inst.Sym)

	return nil
}

func sibBaseOnly(base PhysReg) byte {
	// scale=0, index=4 (none), base=base&7
	return sibNoIndexEncoded | (byte(base) & sibRegLow3Mask)
}
