package signer

import (
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/elliottech/lighter-go/types"
	"github.com/elliottech/lighter-go/types/txtypes"

	"github.com/jareeee/lighter-perpetual-bot/internal/live"
)

// Tx is a signed transaction. Info has the index of the account, so it must
// not be logged.
type Tx struct {
	Type uint8
	Info string // JSON, as sendTx takes it
	Hash string // names the transaction, also before it is sent
}

// Order signs a market order. Lighter rejects it after expires, by its own
// clock.
func (k *Key) Order(marketID int, clientOrderID int64, o live.Order, nonce int64, expires time.Time) (Tx, error) {
	// To the SDK, a client order id of 0 is none, and a reduce-only size of 0
	// is the whole position.
	if clientOrderID <= 0 || o.Size <= 0 || o.Price <= 0 || o.Price > math.MaxUint32 {
		return Tx{}, errors.New("signer: an order needs a client order id, a size and a price in Lighter's range")
	}
	tx, err := types.ConstructCreateOrderTx(k.manager, uint32(k.chain), &types.CreateOrderTxReq{
		MarketIndex:      int64(marketID),
		ClientOrderIndex: clientOrderID,
		BaseAmount:       o.Size,
		Price:            uint32(o.Price),
		IsAsk:            flag(!o.Buy),
		Type:             txtypes.MarketOrder,
		TimeInForce:      txtypes.ImmediateOrCancel,
		ReduceOnly:       flag(o.ReduceOnly),
	}, k.options(nonce, expires))
	if err != nil {
		return Tx{}, fmt.Errorf("signer: order: %w", err)
	}
	return signed(tx)
}

// Cancel signs the cancel of the order with that client order id.
func (k *Key) Cancel(marketID int, clientOrderID, nonce int64, expires time.Time) (Tx, error) {
	if clientOrderID <= 0 {
		return Tx{}, errors.New("signer: a cancel needs a client order id")
	}
	tx, err := types.ConstructL2CancelOrderTx(k.manager, uint32(k.chain), &types.CancelOrderTxReq{
		MarketIndex: int64(marketID),
		Index:       clientOrderID,
	}, k.options(nonce, expires))
	if err != nil {
		return Tx{}, fmt.Errorf("signer: cancel: %w", err)
	}
	return signed(tx)
}

// AuthToken signs a token to read the account's private data with. Lighter
// takes at most 8 hours. Whoever has it can read, but not trade.
func (k *Key) AuthToken(until time.Time) (string, error) {
	token, err := types.ConstructAuthToken(k.manager, until, k.options(0, until))
	if err != nil {
		return "", fmt.Errorf("signer: auth token: %w", err)
	}
	return token, nil
}

func (k *Key) options(nonce int64, expires time.Time) *types.TransactOpts {
	return &types.TransactOpts{FromAccountIndex: &k.account, ApiKeyIndex: &k.index, Nonce: &nonce, ExpiredAt: expires.UnixMilli()}
}

func signed(tx txtypes.TxInfo) (Tx, error) {
	info, err := tx.GetTxInfo()
	if err != nil {
		return Tx{}, fmt.Errorf("signer: %w", err)
	}
	return Tx{Type: tx.GetTxType(), Info: info, Hash: tx.GetTxHash()}, nil
}

func flag(b bool) uint8 {
	if b {
		return 1
	}
	return 0
}
