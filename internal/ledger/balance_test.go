package ledger

import "testing"

func TestComputeBalance(t *testing.T) {
	tests := []struct {
		name          string
		normalBalance string
		debitNetMinor int64
		want          int64
		wantErr       bool
	}{
		{
			name:          "asset debit normal positive",
			normalBalance: NormalBalanceDebit,
			debitNetMinor: 100_000,
			want:          100_000,
		},
		{
			name:          "liability credit normal positive",
			normalBalance: NormalBalanceCredit,
			debitNetMinor: -100_000,
			want:          100_000,
		},
		{
			name:          "liability credit normal after partial debit",
			normalBalance: NormalBalanceCredit,
			debitNetMinor: -30_000,
			want:          30_000,
		},
		{
			name:          "unknown normal balance errors",
			normalBalance: "equity",
			debitNetMinor: 0,
			wantErr:       true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ComputeBalance(tc.normalBalance, tc.debitNetMinor)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %d, want %d", got, tc.want)
			}
		})
	}
}

func TestComputeAvailable(t *testing.T) {
	if got := ComputeAvailable(10_000, 7_000); got != 3_000 {
		t.Fatalf("got %d, want 3000", got)
	}
}
