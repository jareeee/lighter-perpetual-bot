// Package config reads the bot config: the bot's own settings, kept apart
// from the strategy file.
package config

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
)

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

var (
	accountID = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)
	// decimal is stricter than strconv.ParseFloat, which also takes NaN,
	// infinities and hex. It has no sign because no setting can be negative.
	decimal = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)
)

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
	var errs []error
	// number reads one variable. An empty def makes it required.
	number := func(name, def, want string, ok func(float64) bool) float64 {
		s := getenv(name)
		if s == "" {
			s = def
		}
		if s == "" {
			errs = append(errs, fmt.Errorf("config: %s is not set; it must be %s", name, want))
			return 0
		}
		// The parse error is dropped because its text has the value.
		v, err := strconv.ParseFloat(s, 64)
		if err != nil || !decimal.MatchString(s) || !ok(v) {
			errs = append(errs, fmt.Errorf("config: %s must be %s, with only digits and a decimal point", name, want))
			return 0
		}
		return v
	}
	positive := func(v float64) bool { return v > 0 }

	p := Paper{AccountID: getenv("PAPER_ACCOUNT_ID")}
	if p.AccountID == "" {
		p.AccountID = DefaultAccountID
	}
	if !accountID.MatchString(p.AccountID) {
		errs = append(errs, errors.New("config: PAPER_ACCOUNT_ID must be 1 to 64 characters from a-z, 0-9 and -"))
	}
	p.InitialCapital = number("PAPER_INITIAL_CAPITAL", "", "a number of USD above 0", positive)
	p.Leverage = number("PAPER_LEVERAGE", "", "a number above 0", positive)
	p.MarginFraction = number("PAPER_MARGIN_FRACTION", "1", "a number above 0 and at most 1",
		func(v float64) bool { return v > 0 && v <= 1 })
	p.FeeRate = number("PAPER_FEE_RATE", "0", "a number from 0 to 0.01",
		func(v float64) bool { return v >= 0 && v <= 0.01 })
	if len(errs) > 0 {
		return Paper{}, errors.Join(errs...)
	}
	return p, nil
}
