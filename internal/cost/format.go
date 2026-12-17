package cost

import (
	"fmt"
	"math"
	"strings"
)

// FormatEstimate keeps a known subtotal visible when some rates were missing.
func FormatEstimate(usd float64, unpriced bool) string {
	if !unpriced {
		return FormatUSD(usd)
	}
	if usd == 0 {
		return "unpriced"
	}
	return FormatUSD(usd) + " + unpriced"
}

// FormatUSD renders a dollar amount for display.
//
// Cents are enough once a cost reaches one. Below that, a fixed four places
// printed "$0.0000" for every free or cached turn, and a two-place format
// would print "$0.00" for a cheap job that did cost something, so sub-cent
// amounts keep up to four places and drop trailing zeros.
func FormatUSD(v float64) string {
	switch {
	case math.IsNaN(v) || v <= 0:
		return "$0.00"
	case v < 0.00005:
		return "<$0.0001"
	case v < 0.00995:
		s := strings.TrimRight(fmt.Sprintf("%.4f", v), "0")
		return "$" + s
	default:
		return fmt.Sprintf("$%.2f", v)
	}
}
