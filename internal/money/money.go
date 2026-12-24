// Package money holds the type for amounts, as the contract shows them.
package money

// Currency is the only one on sale. Amounts carry it, so that a second one needs no migration.
const Currency = "USD"

// Money is an amount in the smallest unit of a currency. It is never a float.
type Money struct {
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
}
