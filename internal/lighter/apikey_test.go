package lighter

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

const apiKeyBody = `{"code": 200, "api_keys": [{"account_index": 42, "api_key_index": 5, "nonce": 9, "key_type": 1, "public_key": "0xABcd",
  "transaction_time": 1, "restrictions": {"market_ids": [7], "series": [], "allowed_ips": [], "valid_until": 1736467200}}]}`

func TestAPIKey(t *testing.T) {
	const query = "account_index=42&api_key_index=5"
	limited := APIKey{Address: "0xabcd", Markets: []int{7}, Until: day, At: day}
	change := func(f func(*APIKey)) APIKey { k := limited; f(&k); return k }
	tests := []struct {
		name, old, new string
		want           APIKey
		err            string
	}{
		{"limited", "", "", limited, ""},
		{"no expiry", `"valid_until": 1736467200`, `"valid_until": 0`, change(func(k *APIKey) { k.Until = time.Time{} }), ""},
		{"any market", `[7]`, `[]`, change(func(k *APIKey) { k.Markets = []int{} }), ""},
		{"a series too", `"series": []`, `"series": [{"tag": "dummy"}]`, change(func(k *APIKey) { k.Series = true }), ""},
		{"a Schnorr key", `"key_type": 1, `, ``, change(func(k *APIKey) { k.Address = "" }), ""},
		{"no limits shown", `"restrictions"`, `"other"`, APIKey{}, "auth token refused"},
		{"no list of markets", `"market_ids"`, `"other"`, APIKey{}, "lacks the key's limits"},
		{"no expiry field", `"valid_until"`, `"other"`, APIKey{}, "lacks the key's limits"},
		{"unknown type", `"key_type": 1`, `"key_type": 2`, APIKey{}, "unknown type 2"},
		{"no public key", `"0xABcd"`, `""`, APIKey{}, "no public key"},
		{"another key", `"api_key_index": 5`, `"api_key_index": 6`, APIKey{}, "not for the requested key"},
		{"another account", `"account_index": 42`, `"account_index": 43`, APIKey{}, "not for the requested key"},
		{"no key", apiKeyBody, `{"code": 200, "api_keys": []}`, APIKey{}, "not for the requested key"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := serve(t, private(t, "/apikeys", query, at(day, strings.Replace(apiKeyBody, tt.old, tt.new, 1))))
			got, err := c.APIKey(t.Context(), "dummy-token", 42, 5, day.Add(-time.Minute))
			if !reflect.DeepEqual(got, tt.want) || (err == nil) != (tt.err == "") || err != nil && !strings.Contains(err.Error(), tt.err) {
				t.Errorf("APIKey = %+v, %v; want %+v and an error with %q", got, err, tt.want, tt.err)
			}
			if _, err := c.APIKey(t.Context(), "dummy-token", 42, 5, day); tt.err == "" && !errors.Is(err, ErrStale) {
				t.Errorf("error = %v, want ErrStale", err)
			}
		})
	}
}
