package lighter

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Send posts a signed transaction and returns the hash that Lighter gives it.
// Success means that Lighter took it, not that it was executed. An error does
// not mean that Lighter did not take it: only Tx and NextNonce can tell.
func (c *Client) Send(ctx context.Context, txType uint8, info string) (hash string, err error) {
	form := url.Values{"tx_type": {strconv.Itoa(int(txType))}, "tx_info": {info}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/sendTx", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var resp struct {
		Hash string `json:"tx_hash"`
	}
	if _, err := c.do(req, &resp); err != nil {
		return "", err
	}
	if resp.Hash == "" {
		return "", errors.New("lighter: sending a transaction: the response has no hash")
	}
	return resp.Hash, nil
}

// NextNonce reads the nonce that the next transaction of an API key must
// have. after is as for Account.
func (c *Client) NextNonce(ctx context.Context, account int64, key uint8, after time.Time) (int64, error) {
	var resp struct {
		Nonce *int64 `json:"nonce"`
	}
	raw, err := c.get(ctx, "/nextNonce", url.Values{"account_index": {strconv.FormatInt(account, 10)}, "api_key_index": {strconv.Itoa(int(key))}}, &resp)
	if err != nil {
		return 0, err
	}
	if err := checkFresh(raw.generatedAt, after); err != nil {
		return 0, fmt.Errorf("lighter: nonce: %w", err)
	}
	if resp.Nonce == nil || *resp.Nonce < 0 {
		return 0, errors.New("lighter: nonce: it is missing or below 0")
	}
	return *resp.Nonce, nil
}

// TxStatus is what became of a transaction.
type TxStatus int

const (
	// TxNotFound is not proof that it will never be executed: it may still
	// be on its way.
	TxNotFound TxStatus = iota
	TxPending
	TxFailed   // without effect; only NextNonce tells whether it used up its nonce
	TxExecuted // for an order: even if nothing of it filled
)

func (s TxStatus) String() string {
	return [...]string{"not found", "pending", "failed", "executed"}[s]
}

// Tx is a transaction as Lighter shows it. Without one, only Status and At
// are set.
type Tx struct {
	Status TxStatus
	At     time.Time // when Lighter produced the response
	Nonce  int64
	Reason string // why it failed, if Lighter says so
}

// noTx is Lighter's code for an unknown hash.
const noTx = 21500

// Tx looks up a transaction by its hash. after is as for Account: a cached
// "not found" would be worth nothing.
func (c *Client) Tx(ctx context.Context, hash string, after time.Time) (Tx, error) {
	var resp struct {
		Hash   string `json:"hash"`
		Status *int   `json:"status"`
		Nonce  *int64 `json:"nonce"`
		Event  string `json:"event_info"` // JSON again
	}
	raw, err := c.get(ctx, "/tx", url.Values{"by": {"hash"}, "value": {hash}}, &resp)
	var api *APIError
	missing := errors.As(err, &api) && api.Code == noTx
	if err != nil && !missing {
		return Tx{}, err
	}
	if err := checkFresh(raw.generatedAt, after); err != nil {
		return Tx{}, fmt.Errorf("lighter: transaction: %w", err)
	}
	tx := Tx{At: raw.generatedAt}
	if missing {
		return tx, nil
	}
	if resp.Hash != hash || resp.Status == nil || resp.Nonce == nil {
		return Tx{}, errors.New("lighter: transaction: the response is for another one, or has no status or nonce")
	}
	tx.Nonce = *resp.Nonce
	// One form is for a transaction that failed when it was applied, the
	// other for one that was refused before.
	var event struct {
		Failure string `json:"ae"`
		Refusal string `json:"message"`
	}
	if err := json.Unmarshal([]byte(resp.Event), &event); err != nil && resp.Event != "" {
		return Tx{}, fmt.Errorf("lighter: transaction: event: %w", err)
	}
	tx.Reason = cmp.Or(event.Failure, event.Refusal)
	switch *resp.Status {
	case 0:
		tx.Status = TxFailed
	case 1:
		tx.Status = TxPending
	case 2, 3: // 3 is executed too, but not yet in a final block
		tx.Status = TxExecuted
		// It can be in a block and still have done nothing.
		if tx.Reason != "" {
			tx.Status = TxFailed
		}
	default:
		return Tx{}, fmt.Errorf("lighter: transaction: unknown status %d", *resp.Status)
	}
	return tx, nil
}
