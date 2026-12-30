package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/config"
	"github.com/jareeee/lighter-perpetual-bot/internal/live"
	"github.com/jareeee/lighter-perpetual-bot/internal/paper"
	"github.com/jareeee/lighter-perpetual-bot/internal/store"
)

// loadPairs is a variable for the tests.
var loadPairs = func(ctx context.Context, url, paperAccount, account string) (pairs []live.Pair, sizeDecimals, priceDecimals int, err error) {
	r, err := store.OpenReader(ctx, url)
	if err != nil {
		return nil, 0, 0, err
	}
	defer func() { _ = r.Close(context.WithoutCancel(ctx)) }()
	return r.Pairs(ctx, paperAccount, account)
}

// compare lists the decisions of a paper account next to those of a shadow or
// live account. Exit codes: 0 every boundary is the same, 1 one differs or is
// missing, 2 usage or no database.
func compare(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("compare", flag.ContinueOnError)
	fs.SetOutput(stderr)
	paperAccount := fs.String("paper", cmp.Or(os.Getenv("PAPER_ACCOUNT_ID"), config.DefaultAccountID), "paper account `ID`")
	account := fs.String("account", cmp.Or(os.Getenv("SHADOW_ACCOUNT_ID"), config.DefaultShadowID), "shadow or live account `ID`")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, "bot compare: %v\n", err)
		return 2
	}
	if fs.NArg() > 0 {
		return fail(fmt.Errorf("unexpected argument %q", fs.Arg(0)))
	}
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		return fail(errors.New("set DATABASE_URL"))
	}
	ctx, cancel := context.WithTimeout(context.Background(), storeTimeout)
	defer cancel()
	pairs, sizeDecimals, priceDecimals, err := loadPairs(ctx, url, *paperAccount, *account)
	if err != nil {
		return fail(err)
	}
	if len(pairs) == 0 {
		fmt.Fprintf(stdout, "%s and %s have no boundary in common yet\n", *paperAccount, *account)
		return 0
	}
	if !printPairs(stdout, pairs, sizeDecimals, priceDecimals) {
		return 1
	}
	return 0
}

// printPairs prints a line for each boundary and a summary. It returns false
// if a boundary differs or is missing.
func printPairs(w io.Writer, pairs []live.Pair, sizeDecimals, priceDecimals int) bool {
	count := map[live.Verdict]int{}
	var total live.Cost
	row := 0 // boundaries in a row, up to the newest, where both decided the same
	for _, p := range pairs {
		v := p.Verdict()
		count[v]++
		row++
		if v != live.Same {
			row = 0
		}
		fmt.Fprintf(w, "%s  %-7s  paper %s  live %s", p.Boundary.Format(time.RFC3339), v, decided(p.Paper), decided(p.Live))
		if v == live.Differs && p.OtherStrategy {
			fmt.Fprint(w, "  another strategy file")
		} else if v == live.Differs && p.Paper.Close != p.Live.Close && p.Paper.Reason == p.Live.Reason {
			fmt.Fprint(w, "  another settled close")
		}
		if c := p.Cost(sizeDecimals, priceDecimals); c.Fills > 0 {
			total = total.Add(c)
			fmt.Fprintf(w, "  fills %d  cost %.2f bp  done after %s", c.Fills, c.BasisPoints(), p.Trades[len(p.Trades)-1].At.Sub(p.Live.At))
		}
		fmt.Fprintln(w)
	}
	fmt.Fprintf(w, "boundaries %d  same %d  differ %d  missing %d  neither decided %d\n",
		len(pairs), count[live.Same], count[live.Differs], count[live.Unpaired], count[live.Neither])
	fmt.Fprintf(w, "the same in a row, up to the newest: %d\n", row)
	fmt.Fprintf(w, "cost against the price at the decision: %.2f bp one way, over %d fills\n", total.BasisPoints(), total.Fills)
	return count[live.Differs]+count[live.Unpaired] == 0
}

func decided(d *paper.Decision) string {
	switch {
	case d == nil:
		return "-"
	case d.Reason != "":
		return d.Reason
	}
	return fmt.Sprintf("%+d", d.Direction)
}
