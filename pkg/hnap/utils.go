package hnap

import (
	"math"
	"strconv"
)

// Cells reach these helpers already trimmed: plustable.Parse strips
// surrounding whitespace from every cell, so it isn't repeated here.

// parseInt64 parses a base-10 cell into an int64.
func parseInt64(s string) (int64, error) {
	return strconv.ParseInt(s, 10, 64)
}

// parseFloat64 parses a cell into a float64.
func parseFloat64(s string) (float64, error) {
	return strconv.ParseFloat(s, 64)
}

// unwrapUint32 undoes a 32-bit unsigned counter printed as a signed number.
// The modem shows its corrected and uncorrected counts as negative once they
// pass 2^31, eg: -1773898168 for 2521069128.
func unwrapUint32(n int64) int64 {
	if n < 0 && n >= math.MinInt32 {
		return n + 1<<32
	}
	return n
}
