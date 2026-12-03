package cli

import "testing"

func TestExplanationWidthFor(t *testing.T) {
	tests := []struct {
		termWidth int
		want      int
	}{
		{0, 88},    // unknown width
		{-1, 88},   // unknown width
		{60, 58},   // narrow terminal: leave room for the 2-column indent
		{80, 78},   // classic terminal
		{102, 100}, // exactly the cap
		{200, 100}, // wide terminal: capped
	}
	for _, tt := range tests {
		if got := explanationWidthFor(tt.termWidth); got != tt.want {
			t.Errorf("explanationWidthFor(%d) = %d, want %d", tt.termWidth, got, tt.want)
		}
	}
}

func TestWrapUsesTheGivenWidth(t *testing.T) {
	got := wrap("one two three four five six", 2, 13)
	want := "one two three\n  four five six"
	if got != want {
		t.Errorf("wrap = %q, want %q", got, want)
	}
}
