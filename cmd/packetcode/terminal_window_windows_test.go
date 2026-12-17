package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTerminalMonitorSplit(t *testing.T) {
	for _, work := range []windowRect{{0, 0, 1920, 1032}, {-1921, -100, 0, 940}, {1920, 30, 4480, 1440}} {
		left, right := work.half(false), work.half(true)
		require.Equal(t, work.left, left.left)
		require.Equal(t, work.right, right.right)
		require.Equal(t, left.right, right.left)
		require.InDelta(t, left.right-left.left, right.right-right.left, 1)
		for _, half := range []windowRect{left, right} {
			require.Equal(t, work.top, half.top)
			require.Equal(t, work.bottom, half.bottom)
		}
	}
}
