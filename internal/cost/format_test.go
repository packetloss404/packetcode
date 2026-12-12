package cost

import (
	"math"
	"testing"
)

func TestFormatUSD(t *testing.T) {
	for _, tc := range []struct {
		in   float64
		want string
	}{
		{0, "$0.00"},
		{-1, "$0.00"},
		{math.NaN(), "$0.00"},
		{0.00004, "<$0.0001"},
		{0.0001, "$0.0001"},
		{0.0042, "$0.0042"},
		{0.004, "$0.004"},
		{0.0099, "$0.0099"},
		{0.00996, "$0.01"},
		{0.01, "$0.01"},
		{0.0123, "$0.01"},
		{1.234, "$1.23"},
		{10, "$10.00"},
		{1234.5, "$1234.50"},
	} {
		if got := FormatUSD(tc.in); got != tc.want {
			t.Errorf("FormatUSD(%v) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
