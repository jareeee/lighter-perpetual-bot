package config

import "errors"

// DefaultShadowID is the shadow account if SHADOW_ACCOUNT_ID is not set.
const DefaultShadowID = "shadow-eth"

// Live is the money settings of shadow and live trading. All are required.
// They have no default, not even the ones of paper: money that is at risk
// must not depend on a setting that the user did not make for it.
type Live struct {
	Leverage       float64 // LIVE_LEVERAGE, > 0
	MarginFraction float64 // LIVE_MARGIN_FRACTION, in (0, 1]; the share of the equity used as margin
	MaxPosition    float64 // LIVE_MAX_POSITION, USD, > 0; the largest position
	MinEquity      float64 // LIVE_MIN_EQUITY, USD, > 0; at or under it, the account must be flat
	Slippage       float64 // LIVE_SLIPPAGE, in (0, 0.1]; how far from the best price an order may fill, 0.001 is 10 bp
	CloseSlippage  float64 // LIVE_CLOSE_SLIPPAGE, the same for an emergency close; at least LIVE_SLIPPAGE
}

// Shadow is what the virtual account of bot shadow needs besides.
type Shadow struct {
	Live
	AccountID     string  // SHADOW_ACCOUNT_ID, default "shadow-eth"
	InitialEquity float64 // SHADOW_INITIAL_EQUITY, required, USD, above LIVE_MIN_EQUITY
}

// ShadowFromEnv reads and validates the settings. Like PaperFromEnv, its
// error lists every problem and never shows a value.
func ShadowFromEnv(getenv func(string) string) (Shadow, error) {
	r := reader{getenv: getenv}
	s := Shadow{
		Live:          r.live(),
		AccountID:     r.account("SHADOW_ACCOUNT_ID", DefaultShadowID),
		InitialEquity: r.number("SHADOW_INITIAL_EQUITY", "", "a number of USD above 0", positive),
	}
	if len(r.errs) == 0 && s.InitialEquity <= s.MinEquity {
		r.errs = append(r.errs, errors.New("config: SHADOW_INITIAL_EQUITY must be above LIVE_MIN_EQUITY, or no position would ever open"))
	}
	if len(r.errs) > 0 {
		return Shadow{}, errors.Join(r.errs...)
	}
	return s, nil
}

func (r *reader) live() Live {
	const slippage = "a number above 0 and at most 0.1"
	small := func(v float64) bool { return v > 0 && v <= 0.1 }
	before := len(r.errs)
	l := Live{
		Leverage:       r.number("LIVE_LEVERAGE", "", "a number above 0", positive),
		MarginFraction: r.number("LIVE_MARGIN_FRACTION", "", "a number above 0 and at most 1", share),
		MaxPosition:    r.number("LIVE_MAX_POSITION", "", "a number of USD above 0", positive),
		MinEquity:      r.number("LIVE_MIN_EQUITY", "", "a number of USD above 0", positive),
		Slippage:       r.number("LIVE_SLIPPAGE", "", slippage, small),
		CloseSlippage:  r.number("LIVE_CLOSE_SLIPPAGE", "", slippage, small),
	}
	if len(r.errs) == before && l.CloseSlippage < l.Slippage {
		r.errs = append(r.errs, errors.New("config: LIVE_CLOSE_SLIPPAGE must be at least LIVE_SLIPPAGE: a close must not be harder than an open"))
	}
	return l
}
