package asm

const (
	dirText    = ".text"
	dirRodata  = ".rodata"
	dirData    = ".data"
	dirBss     = ".bss"
	dirSection = ".section"
	dirType    = ".type"
	dirEqu     = ".equ"
	dirSet     = ".set"
	dirFile     = ".file"
	dirLoc      = ".loc"
	dirIfDef    = ".ifdef"
	dirIfNDef   = ".ifndef"
	secGNUStack = ".note.GNU-stack"

	fixedLen1 uint8 = 1
	fixedLen2 uint8 = 2
	fixedLen3 uint8 = 3
	fixedLen4 uint8 = 4

	mnemRet       = "ret"
	mnemJmp       = "jmp"
	mnemCall      = "call"
	mnemEndbr64   = "endbr64"
	mnemEndbr32   = "endbr32"
	mnemMovQ      = "movq"
	mnemMovAbs    = "movabs"
	mnemMovZX     = "movzx"
	mnemMovSX     = "movsx"
	mnemMovSXD    = "movsxd"
	mnemMovSD     = "movsd"
	mnemCbw       = "cbw"
	mnemCwde      = "cwde"
	mnemCdqe      = "cdqe"
	mnemCwd       = "cwd"
	mnemCdq       = "cdq"
	mnemCqo       = "cqo"
	mnemBt        = "bt"
	mnemBts       = "bts"
	mnemBtr       = "btr"
	mnemBtc       = "btc"
	mnemBsf       = "bsf"
	mnemBsr       = "bsr"
	mnemLzcnt     = "lzcnt"
	mnemTzcnt     = "tzcnt"
	mnemPopcnt    = "popcnt"
	mnemCrc32     = "crc32"
	mnemCvtSI2SS  = "cvtsi2ss"
	mnemCvtSI2SD  = "cvtsi2sd"
	mnemCvtTTSS2I = "cvttss2si"
	mnemCvtTTSD2I = "cvttsd2si"

	opCountOne   = 1
	opCountTwo   = 2
	opCountThree = 3

	byteMask = 0xFF
	wordMask = 0xFFFF

	secIdxUndef = -1
)
