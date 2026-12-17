package ir

// PassInliningForTest exposes passInlining for black-box unit tests.
func PassInliningForTest(mod *Module) bool {
	return passInlining(mod)
}

// PassSROAForTest exposes passSROA for black-box unit tests.
func PassSROAForTest(irFunc *Func) bool {
	return passSROA(irFunc)
}

// PassGVNForTest exposes passGVN for black-box unit tests.
func PassGVNForTest(irFunc *Func) bool {
	return passGVN(irFunc)
}

// PassLICMForTest exposes passLICM for black-box unit tests.
func PassLICMForTest(irFunc *Func) bool {
	return passLICM(irFunc)
}

// PassDSEForTest exposes passDSE for black-box unit tests.
func PassDSEForTest(irFunc *Func) bool {
	return passDSE(irFunc)
}

// PassDCEForTest exposes passDCE for black-box unit tests.
func PassDCEForTest(irFunc *Func) bool {
	return passDCE(irFunc)
}
