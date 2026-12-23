// Package stats reduces samples to the few numbers a page shows.
package stats

import (
	"math"
	"slices"
)

// Round rounds v to places decimals.
func Round(v float64, places int) float64 {
	p := math.Pow(10, float64(places))
	return math.Round(v*p) / p
}

// Ratio returns n as a share of of, from 0 to 1, and 0 of nothing.
func Ratio(n, of int) float64 {
	if of <= 0 {
		return 0
	}
	return Round(float64(n)/float64(of), 4)
}

// Median returns the middle of xs to two decimals, and 0 of none.
func Median(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := slices.Sorted(slices.Values(xs))
	mid := len(s) / 2
	if len(s)%2 == 1 {
		return Round(s[mid], 2)
	}
	return Round((s[mid-1]+s[mid])/2, 2)
}
