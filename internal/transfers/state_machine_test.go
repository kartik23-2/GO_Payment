package transfers

import "testing"

func TestCanTransition(t *testing.T) {
	tests := []struct {
		from string
		to   string
		want bool
	}{
		{StatusPending, StatusPending, true},
		{StatusPending, StatusPosted, true},
		{StatusPending, StatusFailed, true},
		{StatusPosted, StatusReversed, true},
		{StatusPosted, StatusFailed, false},
		{StatusPosted, StatusPending, false},
		{StatusFailed, StatusPosted, false},
		{StatusReversed, StatusPosted, false},
	}

	for _, tc := range tests {
		got := CanTransition(tc.from, tc.to)
		if got != tc.want {
			t.Errorf("CanTransition(%s, %s) = %v, want %v", tc.from, tc.to, got, tc.want)
		}
	}
}
