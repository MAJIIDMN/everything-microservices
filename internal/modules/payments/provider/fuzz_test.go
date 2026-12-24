package provider

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"testing"
	"time"
)

// Only the one signature that belongs to the time and the body counts, and only for five minutes.
func FuzzSignature(f *testing.F) {
	const secret = "only for tests, 32 bytes or more"
	now := time.Unix(1_800_000_000, 0)
	sign := func(timestamp string, body []byte) string {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(timestamp + "."))
		mac.Write(body)
		return hex.EncodeToString(mac.Sum(nil))
	}
	f.Add("1800000000", int64(1_800_000_000), "", []byte("{}"))
	f.Add("1800000000", int64(1_800_000_301), "", []byte("{}"))
	f.Add("1800000000", int64(math.MinInt64), "00", []byte{})
	f.Fuzz(func(t *testing.T, timestamp string, seconds int64, signature string, body []byte) {
		if signature != sign(timestamp, body) && ValidSignature(secret, timestamp, seconds, signature, body, now) {
			t.Errorf("%q is accepted", signature)
		}
		fresh := seconds >= 1_800_000_000-300 && seconds <= 1_800_000_000+300
		if got := ValidSignature(secret, timestamp, seconds, sign(timestamp, body), body, now); got != fresh {
			t.Errorf("the right signature with the time %d: %t", seconds, got)
		}
	})
}

// The answer of the provider crosses a border as well.
func FuzzCharge(f *testing.F) {
	f.Add(200, []byte(`{"id":"ch_1","status":"captured"}`))
	f.Add(200, []byte(`{"id":"","status":"captured"}`))
	f.Add(500, []byte(`<html>`))
	f.Fuzz(func(t *testing.T, status int, answer []byte) {
		charge, err := readCharge(status, answer)
		if err == nil && (charge.ID == "" || len(charge.ID) > LongestID || charge.Status == "") {
			t.Errorf("accepted %+v", charge)
		}
	})
}
