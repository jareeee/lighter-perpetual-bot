# Phase 2 plan: Lighter public market data

Goal: get the 12H candles the strategy needs from Lighter's public API, settled and recorded, so the bot can evaluate a boundary on live data. Nothing here trades and nothing needs an API key.

Ground rules are the same as Phase 1:

- Each PR has one concern and about 300 changed lines or fewer.
- The agent builds and reviews each PR, then merges it once CI is green.
- Market data is never committed. Tests use hand-written dummy responses. Recorded snapshots go to the gitignored `data/` directory.

## What the API offers (checked 2026-12-10)

Facts from the official OpenAPI spec (npm `zklighter-perps`) and from read-only calls to the live API:

- **Base URL:** `https://mainnet.zklighter.elliot.ai/api/v1`.
- **Market:** the ETH perp is `market_id 0`, from `orderBookDetails` (`symbol "ETH"`, `market_type "perp"`, `status "active"`). The bot looks the id up by symbol at startup and refuses an inactive market. It does not hardcode the id.
- **Candles:** `GET /candles?market_id&resolution&start_timestamp&end_timestamp&count_back`.
  - Resolutions are `1m 5m 15m 30m 1h 4h 12h 1d 1w`.
  - Timestamps are in **milliseconds**.
  - Fields are `t o h l c v V i`, where `i` is the last trade id.
  - At most **500 candles** come back per call (the newest in the range), so longer ranges are paged.
  - The candle still in progress is included.
  - `end_timestamp` is exclusive, and `start_timestamp` is rounded up to the candle grid (checked 2026-12-14). A `count_back` above 0 reaches back before the start, so the client sends 0.
- **Responses are cached for about 10 seconds** by the CDN (checked 2026-12-14).
  - The cache ignores `start_timestamp` and unknown query parameters. Two requests with the same end can get the same body, even if they ask for different ranges.
  - The `Date` header keeps the time Lighter produced the body, also on a cache hit. The client uses it, not the local clock, to decide whether a candle had closed.
- **The 12h grid is 00:00/12:00 UTC.** The contract needs candles that open at 16:00 and 04:00, so Lighter's own 12h candles fail `misaligned_end`.
  - The **4h** grid includes 04:00 and 16:00.
  - On the sample checked, 4h, 1h and 12h closes agree where their ends coincide. For example, the 4h candle opening 20:00 closed at the same price as the 12h candle opening 12:00.
- **Funding:** `GET /fundings?market_id&resolution=1h|1d&...`. Fields are `timestamp` (in **seconds**, unlike candles), `rate` and `value` (strings) and `direction` (checked 2026-12-14).
  - One payment per hour. `value` is USD per unit of the base asset, and `direction` is the side that pays it. `rate` is the same payment as a percentage of the price, rounded to 4 decimals, so the bot uses `value`.
  - The end of the requested range is exclusive. The start is too, except that the payment at the start does come back when the range reaches the latest payment. At most about 750 payments come back per call.
- **Mark and index price:** `mark_price` and `index_price` (strings) in `orderBookDetails`.
- **Rate limit:** about 60 weighted requests per rolling minute for standard accounts. The official table did not render, so this figure is unconfirmed, and the client stays well below it. One boundary needs a handful of requests.

## Decisions (agreed with the user on 2026-12-10)

- **12H candles are built from 4h candles.**
  - Each 12H candle is three consecutive 4h candles starting at the strategy's `candle_start_hour_utc` or 12 hours later: open of the first, max high, min low, close of the last, summed volumes.
  - A window with a missing 4h candle produces no 12H candle. Nothing is filled in. The evaluator then reports `gap`, `misaligned_end` (if the newest window is missing) or `insufficient_history`.
  - Only start hours that are multiples of 4 can be built from 4h candles, though the contract allows any hour. `bot fetch` checks this at startup.
- **The close is the trade close** (`c`), as in the Bitget data the model was trained on. The mark price is recorded but not used for features.
- **Settle rule:**
  - Fetch at `boundary + D`.
  - Re-fetch every 5 seconds until two reads in a row agree on the close and last trade id of the 4h candle that ends at the boundary.
  - The two reads must come from different responses (different `Date` headers). Otherwise one cached body would agree with itself.
  - Keep waiting as long as it takes. The only exception is a safety ceiling `T` (default 15 minutes), because a decision made that late is no longer the strategy's decision. Past `T` the boundary is skipped and logged.
  - `D`, the 5-second retry and `T` are bot config. `bot fetch` (2h) sets the defaults, and the one for `D` (5 seconds) comes from the measurement below.
- **Snapshots:** every raw response is appended as one JSON line `{fetched_at, path, query, status, header, body}` (`header` keeps `Date` and a few others) under `SNAPSHOT_DIR` (default `data/snapshots/`). Replay serves recorded responses to the same client, so later phases can re-run past boundaries. Postgres arrives in Phase 3.
- **Decoding:** plain `encoding/json`. Unknown fields are allowed, because the API adds fields over time. Required fields are checked: a positive timestamp, and finite prices that are greater than 0. Market data is public, so error messages may quote values.

## PR sequence

| PR | Branch | Concern | Depends on |
|---|---|---|---|
| 2a | `feat/lighter-client` | `internal/lighter` HTTP client: base URL, timeout, rate limiter, `code` check; `Markets` and market lookup by symbol | - |
| 2b | `feat/lighter-candles` | `Candles`: ms timestamps, paging past 500, dropping the candle in progress, validation | 2a |
| 2c | `feat/candles-12h` | Build 12H candles from 4h for a strategy start hour, complete windows only | 2b |
| 2d | `feat/lighter-funding` | `Fundings` (second timestamps) | 2b |
| 2d′ | `feat/lighter-prices` | Mark, index and last price | 2a |
| 2e | `feat/snapshots` | Record raw responses as JSONL; a replay transport for the client | 2a |
| 2f | `feat/boundary-candle` | `CandleEndingAt`: one fresh, uncached read of the 4h candle that ends at a boundary, with the time Lighter produced it | 2b |
| 2f′ | `feat/settle-probe` | `bot probe-settle`: read the candle every few seconds after it ends, record every response, and report when it stopped changing | 2f, 2e |
| - | (measurement) | Run the probe over at least 6 boundaries and write the results into this plan. Any 4h boundary will do, since the candle measured is a 4h one, so this takes about a day | 2f′ |
| 2g | `feat/settle-rule` | The settle rule (`settle.Rule`), with no default for its delay | 2f′ |
| 2h | `feat/fetch-cli` | `bot fetch`: market lookup, settled candles, 12H build, snapshot, input checks of the evaluator; prints counts and times only, no prediction or direction. It takes the newest boundary, or the next one with `--wait` | 2g |
| 2h′ | `feat/fetch-delay` | The measured default for `--delay`, and the results in this plan | 2h, measurement |

## Settle measurement (2026-12-14 to 2026-12-15)

`bot probe-settle` read the 4h candle ending at six boundaries in a row, every 5 seconds for 5 minutes after each. Offsets are from the boundary to the `Date` of the first response that held the closed candle.

| Boundary (UTC) | Strategy decides | First read | Changed after it | Reads | Not ready | Errors |
|---|---|---|---|---|---|---|
| 2026-12-14 12:00 | no | +1s | no | 61 | 0 | 0 |
| 2026-12-14 16:00 | yes | +3s | no | 61 | 0 | 0 |
| 2026-12-14 20:00 | no | +0s | no | 61 | 0 | 0 |
| 2026-12-15 00:00 | no | +0s | no | 61 | 0 | 0 |
| 2026-12-15 04:00 | yes | +0s | no | 61 | 0 | 0 |
| 2026-12-15 08:00 | no | +0s | no | 61 | 0 | 0 |

- The close and the last trade id never changed after the first read, at any boundary.
- The two decision boundaries (16:00 and 04:00 UTC) behaved like the other four, so no extra measurement of them is needed.
- A live `bot fetch --wait --delay 5s` for 2026-12-14 16:00 UTC confirmed the close at 16:00:15. That is the first read at +5s, plus about 10 seconds for a second, uncached response that agrees with it.

**Default `--delay` is 5 seconds.** The data has no lower bound: the candle was already final at the first read, so it cannot tell 0s from 5s. 5s is above the latest first read seen (+3s) and equal to the retry. The real guard is the settle rule itself, which needs two agreeing reads from different responses.

## Verify

- Every PR: `go test -race ./...`, tests on dummy responses served by `httptest`, CI green on amd64 and arm64.
- 2c: hand cases cover a full window, a missing 4h candle, start hours 16 and 4, and a window that crosses midnight.
- 2h, local only: `bot fetch --strategy "$STRATEGY_PATH"` on live data passes all input checks (exit 0). Only its summary line is shared.

## Done when

- Every PR above is merged and CI is green.
- The settle measurement is recorded here, and the rule's defaults come from it (2h′).
- `bot fetch` on live data gives a 12H history that passes every input check for the real strategy.

## Answers from the user (2026-12-10)

1. **12H source:** build from 4h candles.
2. **Price:** use the trade close.
3. **Unsettled close:** wait, retrying every 5 seconds. The 15-minute ceiling `T` above is a safety bound.
4. **Settle probe:** the agent runs it in the background on the user's Mac, which must stay awake. The probe uses every 4h boundary, so it needs about a day (changed 2026-12-14; it was 04:00 and 16:00 UTC over 3 days).
