package config

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
)

var (
	accountID = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)
	// decimal is stricter than strconv.ParseFloat, which also takes NaN,
	// infinities and hex. It has no sign because no setting can be negative.
	decimal = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)
)

// reader reads variables and collects what is wrong with them. Its errors
// name the variables but never show a value.
type reader struct {
	getenv func(string) string
	errs   []error
}

// number reads one variable. An empty def makes it required.
func (r *reader) number(name, def, want string, ok func(float64) bool) float64 {
	s := r.getenv(name)
	if s == "" {
		s = def
	}
	if s == "" {
		r.errs = append(r.errs, fmt.Errorf("config: %s is not set; it must be %s", name, want))
		return 0
	}
	// The parse error is dropped because its text has the value.
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || !decimal.MatchString(s) || !ok(v) {
		r.errs = append(r.errs, fmt.Errorf("config: %s must be %s, with only digits and a decimal point", name, want))
		return 0
	}
	return v
}

// account reads the bot's name for an account.
func (r *reader) account(name, def string) string {
	id := r.getenv(name)
	if id == "" {
		id = def
	}
	if !accountID.MatchString(id) {
		r.errs = append(r.errs, errors.New("config: "+name+" must be 1 to 64 characters from a-z, 0-9 and -"))
	}
	return id
}

func positive(v float64) bool { return v > 0 }

func share(v float64) bool { return v > 0 && v <= 1 }
