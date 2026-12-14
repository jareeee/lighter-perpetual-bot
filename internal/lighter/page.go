package lighter

import (
	"slices"
	"time"
)

// pageBack collects the items of [start, end), oldest first, from an
// endpoint that returns only the newest items of a range. fetch requests
// the items before pageEnd. It returns the ones to keep, oldest first, and
// the time of the oldest item received, kept or not (zero if there was
// none). That time must be before pageEnd.
//
// A page can stop short of start because of the API's limit, or because the
// CDN served the response to an earlier, shorter request: it ignores the
// start of a candle request. So page backwards until start is reached or
// there is nothing older. One empty page is no proof of that, since it can
// be such a cached response too: step back, which the cache sees as another
// request, and ask again.
func pageBack[T any](start, end time.Time, step time.Duration, fetch func(pageEnd time.Time) ([]T, time.Time, error)) ([]T, error) {
	var out []T
	wasEmpty := false
	for pageEnd := end; start.Before(pageEnd); {
		items, oldest, err := fetch(pageEnd)
		if err != nil {
			return nil, err
		}
		empty := oldest.IsZero()
		if empty && wasEmpty {
			break
		}
		wasEmpty = empty
		if empty {
			pageEnd = pageEnd.Add(-step)
			continue
		}
		slices.Reverse(items)
		out = append(out, items...)
		pageEnd = oldest
	}
	slices.Reverse(out)
	return out, nil
}
