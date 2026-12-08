package hnap

import (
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
