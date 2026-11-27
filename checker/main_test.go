package main

import "testing"

func TestAddressUpdateSQL(t *testing.T) {
	statement, args := addressUpdateSQL([]addressPair{
		{id: 7, address: "cosmos1aaa"},
		{id: 9, address: "cosmos1bbb"},
	})

	want := `UPDATE wallet_balances AS w SET cosmos_address = v.address, updated_at = now() FROM (VALUES ($1::bigint, $2::text), ($3::bigint, $4::text)) AS v(id, address) WHERE w.id = v.id AND w.deleted_at IS NULL`
	if statement != want {
		t.Fatalf("statement = %q, want %q", statement, want)
	}
	if len(args) != 4 || args[0] != uint(7) || args[1] != "cosmos1aaa" || args[2] != uint(9) || args[3] != "cosmos1bbb" {
		t.Fatalf("args = %#v", args)
	}
}
