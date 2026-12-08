// SPDX-License-Identifier: GPL-2.0-or-later

package station

import "fmt"

// BandplanConfig configures the displayed IARU bandplan region and whether
// transmissions outside the region's amateur allocations are blocked.
type BandplanConfig struct {
	Region         int  `json:"region"`           // 1, 2, or 3 (default 1)
	BlockTxOutside bool `json:"block_tx_outside"` // refuse MOX/TUNE/CWX outside allocation
}

// DefaultBandplanConfig returns IARU Region 1 with TX locking enabled.
func DefaultBandplanConfig() BandplanConfig {
	return BandplanConfig{Region: 1, BlockTxOutside: true}
}

// Normalize ensures Region is 1, 2, or 3.
func (c BandplanConfig) Normalize() BandplanConfig {
	if c.Region < 1 || c.Region > 3 {
		c.Region = 1
	}
	return c
}

type allocRange struct {
	band string
	lo   float64
	hi   float64
}

var iaruAllocations = map[int][]allocRange{
	1: {
		{"160m", 1_810_000, 2_000_000},
		{"80m", 3_500_000, 3_800_000},
		{"60m", 5_351_500, 5_366_500},
		{"40m", 7_000_000, 7_200_000},
		{"30m", 10_100_000, 10_150_000},
		{"20m", 14_000_000, 14_350_000},
		{"17m", 18_068_000, 18_168_000},
		{"15m", 21_000_000, 21_450_000},
		{"12m", 24_890_000, 24_990_000},
		{"10m", 28_000_000, 29_700_000},
		{"6m", 50_000_000, 52_000_000},
	},
	2: {
		{"160m", 1_800_000, 2_000_000},
		{"80m", 3_500_000, 4_000_000},
		{"60m", 5_330_500, 5_405_000},
		{"40m", 7_000_000, 7_300_000},
		{"30m", 10_100_000, 10_150_000},
		{"20m", 14_000_000, 14_350_000},
		{"17m", 18_068_000, 18_168_000},
		{"15m", 21_000_000, 21_450_000},
		{"12m", 24_890_000, 24_990_000},
		{"10m", 28_000_000, 29_700_000},
		{"6m", 50_000_000, 54_000_000},
	},
	3: {
		{"160m", 1_800_000, 2_000_000},
		{"80m", 3_500_000, 3_900_000},
		{"60m", 5_351_500, 5_366_500},
		{"40m", 7_000_000, 7_200_000},
		{"30m", 10_100_000, 10_150_000},
		{"20m", 14_000_000, 14_350_000},
		{"17m", 18_068_000, 18_168_000},
		{"15m", 21_000_000, 21_450_000},
		{"12m", 24_890_000, 24_990_000},
		{"10m", 28_000_000, 29_700_000},
		{"6m", 50_000_000, 54_000_000},
	},
}

// InBandplan reports whether freqHz lies inside an amateur allocation for IARU region (1..3).
func InBandplan(region int, freqHz float64) bool {
	if region < 1 || region > 3 {
		region = 1
	}
	for _, r := range iaruAllocations[region] {
		if freqHz >= r.lo && freqHz <= r.hi {
			return true
		}
	}
	return false
}

// BandplanError returns nil when freqHz is allowed for TX, or a descriptive error.
func BandplanError(cfg BandplanConfig, freqHz float64) error {
	cfg = cfg.Normalize()
	if !cfg.BlockTxOutside || InBandplan(cfg.Region, freqHz) {
		return nil
	}
	return fmt.Errorf("TX blocked: %.3f MHz is outside IARU Region %d bandplan", freqHz/1e6, cfg.Region)
}
