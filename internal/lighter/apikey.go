package lighter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// APIKey is an API key as it is registered on Lighter, with its limits. The
// owner's wallet sets the limits, so the key itself cannot loosen them.
type APIKey struct {
	// Address stands for the public key, in lower case. It is empty for a
	// Schnorr key.
	Address string
	// Markets are the only ones that the key may trade in. With such a list
	// it can neither withdraw nor transfer. Empty means no such limit.
	Markets []int
	// Series means that it may also trade in series of markets.
	Series bool
	Until  time.Time // when it expires, zero for never
	At     time.Time
}

// APIKey reads a key of an account. token is an auth token of the account:
// without a valid one Lighter leaves out the limits, which is an error here.
func (c *Client) APIKey(ctx context.Context, token string, account int64, key uint8, after time.Time) (APIKey, error) {
	var resp struct {
		Keys []struct {
			Account *int64 `json:"account_index"`
			Index   *uint8 `json:"api_key_index"`
			Type    int    `json:"key_type"` // not a required field; 0 is Schnorr
			Public  string `json:"public_key"`
			Limits  *struct {
				Markets []int             `json:"market_ids"`
				Series  []json.RawMessage `json:"series"`
				Until   *int64            `json:"valid_until"` // seconds
			} `json:"restrictions"`
		} `json:"api_keys"`
	}
	raw, err := c.getPrivate(ctx, token, "/apikeys", url.Values{"account_index": {strconv.FormatInt(account, 10)}, "api_key_index": {strconv.Itoa(int(key))}}, &resp)
	if err != nil {
		return APIKey{}, err
	}
	if err := checkFresh(raw.generatedAt, after); err != nil {
		return APIKey{}, fmt.Errorf("lighter: API key: %w", err)
	}
	if len(resp.Keys) != 1 || resp.Keys[0].Account == nil || *resp.Keys[0].Account != account || resp.Keys[0].Index == nil || *resp.Keys[0].Index != key {
		return APIKey{}, errors.New("lighter: API key: the response is not for the requested key alone")
	}
	k := resp.Keys[0]
	if k.Limits == nil || k.Limits.Markets == nil || k.Limits.Series == nil || k.Limits.Until == nil || *k.Limits.Until < 0 {
		return APIKey{}, errors.New("lighter: API key: the response lacks the key's limits: was the auth token refused?")
	}
	info := APIKey{Markets: k.Limits.Markets, Series: len(k.Limits.Series) > 0, At: raw.generatedAt}
	if *k.Limits.Until > 0 {
		info.Until = time.Unix(*k.Limits.Until, 0).UTC()
	}
	const schnorr, ecdsa = 0, 1
	switch k.Type {
	case schnorr:
	case ecdsa:
		if k.Public == "" {
			return APIKey{}, errors.New("lighter: API key: the response has no public key")
		}
		info.Address = strings.ToLower(k.Public)
	default:
		return APIKey{}, fmt.Errorf("lighter: API key: unknown type %d", k.Type)
	}
	return info, nil
}
