package main

import (
	"context"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/live"
	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
	"github.com/jareeee/lighter-perpetual-bot/internal/store"
	"github.com/jareeee/lighter-perpetual-bot/internal/trader"
)

// shadowLedger is the part of store.Live that bot shadow uses.
type shadowLedger interface {
	connection
	Account(ctx context.Context, a store.LiveAccount) (store.LiveAccount, error)
	Progress(ctx context.Context, account string) (live.Progress, error)
	Decide(ctx context.Context, account, strategySHA256 string, d paper.Decision) error
	SetTarget(ctx context.Context, account string, boundary time.Time, target int64, reason live.Reason, equity float64) error
	Intend(ctx context.Context, account, mode string, i live.Intent) error
	Settle(ctx context.Context, account string, clientOrderID int64, outcome live.Outcome, at time.Time, fills []live.Fill) error
	Equity(ctx context.Context, account string, at time.Time, equity float64, position int64) error
}

// shadowBook is the trader.Ledger of bot shadow.
type shadowBook struct {
	link[shadowLedger]
	strategy string
	failed   error // what would only fail again
}

func (b *shadowBook) store(ctx context.Context, do func(context.Context, shadowLedger) error) error {
	err := b.write(ctx, do)
	if err != nil && ctx.Err() == nil {
		b.failed = err
	}
	return err
}

func (b *shadowBook) progress(ctx context.Context) (p live.Progress, err error) {
	err = b.store(ctx, func(ctx context.Context, l shadowLedger) error {
		p, err = l.Progress(ctx, b.id)
		return err
	})
	return p, err
}

func (b *shadowBook) Decide(ctx context.Context, d paper.Decision) error {
	return b.store(ctx, func(ctx context.Context, l shadowLedger) error { return l.Decide(ctx, b.id, b.strategy, d) })
}

func (b *shadowBook) SetTarget(ctx context.Context, boundary time.Time, target int64, reason live.Reason, equity float64) error {
	return b.store(ctx, func(ctx context.Context, l shadowLedger) error {
		return l.SetTarget(ctx, b.id, boundary, target, reason, equity)
	})
}

func (b *shadowBook) Intend(ctx context.Context, i live.Intent) error {
	return b.store(ctx, func(ctx context.Context, l shadowLedger) error { return l.Intend(ctx, b.id, "shadow", i) })
}

func (b *shadowBook) Settle(ctx context.Context, clientOrderID int64, r trader.Result) error {
	return b.store(ctx, func(ctx context.Context, l shadowLedger) error {
		return l.Settle(ctx, b.id, clientOrderID, r.Outcome, r.At, r.Fills)
	})
}

func (b *shadowBook) Equity(ctx context.Context, a trader.Account) error {
	return b.store(ctx, func(ctx context.Context, l shadowLedger) error {
		return l.Equity(ctx, b.id, a.At, a.Equity, a.Position)
	})
}
