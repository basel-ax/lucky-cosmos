package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

const (
	// cosmosAPI is the base URL for the Cosmos public REST API to fetch account details.
	cosmosAPI = "https://rest.cosmos.directory/cosmoshub/cosmos/bank/v1beta1/balances/%s"
	// atomDenom is the denomination for the native Cosmos Hub coin (micro-atom).
	atomDenom = "uatom"
	// apiAttempts is how often a balance is retried before the wallet is left for next run.
	apiAttempts = 3
)

// httpClient is shared so connections are reused across concurrent checks.
var httpClient = &http.Client{Timeout: 15 * time.Second}

// Balance represents a single coin balance in the API response.
type Balance struct {
	Denom  string `json:"denom"`
	Amount string `json:"amount"`
}

// BalanceResponse represents the structure of the account data from the Cosmos API.
type BalanceResponse struct {
	Balances []Balance `json:"balances"`
}

// CheckBalance checks a Cosmos address's balance using a public Cosmos REST API.
// It returns the balance of 'uatom' as a string. If no 'uatom' balance is found, it returns "0".
// Errors are retried: a rate-limited or failed request must not be reported as a zero balance.
func CheckBalance(address string) (string, error) {
	if address == "" {
		return "0", fmt.Errorf("address cannot be empty")
	}

	url := fmt.Sprintf(cosmosAPI, address)
	var lastErr error
	for attempt := 0; attempt < apiAttempts; attempt++ {
		if attempt > 0 {
			// 429s are common on the public endpoint; back off instead of hammering it.
			time.Sleep(time.Duration(attempt) * time.Second)
		}
		amount, err := fetchBalance(url)
		if err == nil {
			return amount, nil
		}
		lastErr = err
	}
	return "0", lastErr
}

func fetchBalance(url string) (string, error) {
	resp, err := httpClient.Get(url)
	if err != nil {
		return "0", fmt.Errorf("cosmos api request: %w", err)
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		// A new account with no transactions has no balances; that is not an error.
		return "0", nil
	default:
		return "0", fmt.Errorf("cosmos api returned status %d", resp.StatusCode)
	}

	var balanceResp BalanceResponse
	if err := json.NewDecoder(resp.Body).Decode(&balanceResp); err != nil {
		return "0", fmt.Errorf("decode cosmos api response: %w", err)
	}

	for _, balance := range balanceResp.Balances {
		if balance.Denom == atomDenom {
			if balance.Amount == "" {
				return "0", nil
			}
			return balance.Amount, nil
		}
	}
	return "0", nil
}
