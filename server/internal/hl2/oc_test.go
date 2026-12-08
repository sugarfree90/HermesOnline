// SPDX-License-Identifier: GPL-2.0-or-later

package hl2

import "testing"

func TestCustomOCHardwareRegisters(t *testing.T) {
	k := DefaultControls()
	k.RxFreqHz[0] = 7_100_000
	k.TxFreqHz = 7_100_000
	k.PAEnabled = true
	k.OCEnabled = true
	k.OCBands = map[string]BandOC{
		"40m": {Rx: 0x15, Tx: 0x2A, Tune: 0x40, DisablePA: true},
	}
	k.LowPwrTRDisable = true
	k.BandVoltsPWM = true
	k.UserGPIO = 0x0B

	cc0 := k.EncodeCC(RegConfig)
	if cc0[2] != (0x15 << 1) {
		t.Fatalf("RX OC C2 = 0x%02X, want 0x%02X", cc0[2], 0x15<<1)
	}
	if cc0[3] != 0x08 {
		t.Fatalf("BandVoltsPWM C3 = 0x%02X, want 0x08", cc0[3])
	}
	ccDrive := k.EncodeCC(RegDrive)
	if ccDrive[2]&0x08 != 0 {
		t.Fatalf("expected band DisablePA to suppress PA bit, got C2=0x%02X", ccDrive[2])
	}
	if ccDrive[2]&0x04 == 0 {
		t.Fatalf("expected LowPwrTRDisable bit C2[2], got C2=0x%02X", ccDrive[2])
	}
	ccLNA := k.EncodeCC(RegLNA)
	if ccLNA[3] != 0x0B {
		t.Fatalf("UserGPIO C3 = 0x%02X, want 0x0B", ccLNA[3])
	}

	k.MOX = true
	cc0Tx := k.EncodeCC(RegConfig)
	if cc0Tx[2] != (0x2A << 1) {
		t.Fatalf("TX OC C2 = 0x%02X, want 0x%02X", cc0Tx[2], 0x2A<<1)
	}
	k.Tune = true
	cc0Tune := k.EncodeCC(RegConfig)
	if cc0Tune[2] != ((0x2A | 0x40) << 1) {
		t.Fatalf("TUNE OC C2 = 0x%02X, want 0x%02X", cc0Tune[2], (0x2A|0x40)<<1)
	}
}
