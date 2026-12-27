package main

import (
	"strings"
	"testing"
)

func TestFormatStats(t *testing.T) {
	message := formatStats(projectStats{
		TotalWallets: 10,
		WithAddress:  7,
		Checked:      5,
		WithBalance:  1,
	})
	for _, want := range []string{
		"Total Wallets: 10",
		"With Cosmos Address: 7",
		"Checked: 5",
		"With Cosmos Balance > 0: 1",
	} {
		if !strings.Contains(message, want) {
			t.Fatalf("message missing %q:\n%s", want, message)
		}
	}
}
