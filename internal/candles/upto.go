package candles

import (
	"context"
	"time"

	"github.com/jareeee/lighter-perpetual-bot/internal/evaluate"
	"github.com/jareeee/lighter-perpetual-bot/internal/lighter"
)

// UpTo returns the newest windows 12H candles up to the boundary at which
// settled ends, oldest first, or fewer if source candles are missing.
// settled is the source candle that the settle rule returned. The older
// source candles are fetched. They ended at least 4 hours before the
// boundary, so they are final.
//
// The range fetched stops before settled on purpose: a cached response from
// just after the boundary can still have an earlier close for that candle.
func UpTo(ctx context.Context, client *lighter.Client, marketID int, settled lighter.Candle, startHour, windows int) ([]lighter.Candle, error) {
	boundary := settled.OpenTime.Add(sourceInterval)
	start := boundary.Add(-time.Duration(windows) * evaluate.Interval)
	source, err := client.Candles(ctx, marketID, lighter.Resolution4h, start, settled.OpenTime)
	if err != nil {
		return nil, err
	}
	return Build12H(append(source, settled), startHour)
}
