// Package config reads the bot config: the bot's own settings, kept apart
// from the strategy file.
package config

import "errors"

// DefaultAccountID is the paper account if PAPER_ACCOUNT_ID is not set.
const DefaultAccountID = "paper-eth"

// Paper is the paper engine's money settings.
type Paper struct {
	AccountID      string  // PAPER_ACCOUNT_ID, default "paper-eth"
	InitialCapital float64 // PAPER_INITIAL_CAPITAL, required, USD, > 0
	Leverage       float64 // PAPER_LEVERAGE, required, > 0
	MarginFraction float64 // PAPER_MARGIN_FRACTION, default 1, in (0, 1]
	FeeRate        float64 // PAPER_FEE_RATE, default 0, in [0, 0.01]; a fraction of notional, 0.0001 is 1 bp
}

// PaperFromEnv reads and validates the settings; getenv is os.Getenv in the
// program. An empty variable counts as unset. Capital and leverage have no
// default because they are the user's own and this repository is public.
//
// The error lists every problem, one per line. It names the variables but
// never shows a value: the account size is private and logs get shared.
//
// The exchange's maximum leverage is not checked here, because it comes from
// Lighter at runtime.
func PaperFromEnv(getenv func(string) string) (Paper, error) {
	r := reader{getenv: getenv}
	p := Paper{
		AccountID:      r.account("PAPER_ACCOUNT_ID", DefaultAccountID),
		InitialCapital: r.number("PAPER_INITIAL_CAPITAL", "", "a number of USD above 0", positive),
		Leverage:       r.number("PAPER_LEVERAGE", "", "a number above 0", positive),
		MarginFraction: r.number("PAPER_MARGIN_FRACTION", "1", "a number above 0 and at most 1", share),
		FeeRate: r.number("PAPER_FEE_RATE", "0", "a number from 0 to 0.01",
			func(v float64) bool { return v >= 0 && v <= 0.01 }),
	}
	if len(r.errs) > 0 {
		return Paper{}, errors.Join(r.errs...)
	}
	return p, nil
}
