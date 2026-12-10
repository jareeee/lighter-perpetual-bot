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
- **The 12h grid is 00:00/12:00 UTC.** The contract needs candles that open at 16:00 and 04:00, so Lighter's own 12h candles fail `misaligned_end`.
  - The **4h** grid includes 04:00 and 16:00.
  - On the sample checked, 4h, 1h and 12h closes agree where their ends coincide. For example, the 4h candle opening 20:00 closed at the same price as the 12h candle opening 12:00.
- **Funding:** `GET /fundings?market_id&resolution=1h|1d&...`. Fields are `timestamp` (in **seconds**, unlike candles), `rate` and `value` (strings) and `direction`.
- **Mark and index price:** `mark_price` and `index_price` (strings) in `orderBookDetails`.
- **Rate limit:** about 60 weighted requests per rolling minute for standard accounts. The official table did not render, so this figure is unconfirmed, and the client stays well below it. One boundary needs a handful of requests.

## Decisions (proposed; see the questions at the end)

- **12H candles are built from 4h candles.**
  - Each 12H candle is three consecutive 4h candles starting at the strategy's `candle_start_hour_utc` or 12 hours later: open of the first, max high, min low, close of the last, summed volumes.
  - A window with a missing 4h candle produces no 12H candle. The evaluator then reports `gap`, and nothing is filled in.
- **The close is the trade close** (`c`), as in the Bitget data the model was trained on. The mark price is recorded but not used for features.
- **Settle rule, provisional:**
  - Fetch at `boundary + D`.
  - Re-fetch every `P` until two reads in a row agree on the close and last trade id of the 4h candle that ends at the boundary.
  - If they do not agree within `T`, there is no decision for this boundary (fail closed).
  - `D`, `P` and `T` are bot config. Their defaults are set from the measurement in 2f.
- **Snapshots:** every raw response is appended as one JSON line `{fetched_at, path, query, status, body}` under `SNAPSHOT_DIR` (default `data/snapshots/`). Replay serves recorded responses to the same client, so later phases can re-run past boundaries. Postgres arrives in Phase 3.
- **Decoding:** plain `encoding/json`. Unknown fields are allowed, because the API adds fields over time. Required fields are checked: a positive timestamp, and finite prices that are greater than 0. Market data is public, so error messages may quote values.

## PR sequence

| PR | Branch | Concern | Depends on |
|---|---|---|---|
| 2a | `feat/lighter-client` | `internal/lighter` HTTP client: base URL, timeout, rate limiter, `code` check; `Markets` and market lookup by symbol | - |
| 2b | `feat/lighter-candles` | `Candles`: ms timestamps, paging past 500, dropping the candle in progress, validation | 2a |
| 2c | `feat/candles-12h` | Build 12H candles from 4h for a strategy start hour, complete windows only | 2b |
| 2d | `feat/lighter-funding-mark` | `Fundings` (second timestamps) and mark and index price | 2a |
| 2e | `feat/snapshots` | Record raw responses as JSONL; a replay transport for the client | 2a |
| 2f | `feat/settle-probe` | `bot probe-settle`: poll around a boundary and record every read; a report of when the boundary candle stopped changing | 2b, 2e |
| - | (measurement) | Run the probe over at least 6 boundaries (3 days) and write the results into this plan | 2f |
| 2g | `feat/settled-fetch` | The settle rule, with defaults taken from the measurement | 2c, measurement |
| 2h | `feat/fetch-cli` | `bot fetch`: market lookup, settled candles, 12H build, snapshot, input checks of the evaluator; prints counts and times only, no prediction or direction | 2g |

## Verify

- Every PR: `go test -race ./...`, tests on dummy responses served by `httptest`, CI green on amd64 and arm64.
- 2c: hand cases cover a full window, a missing 4h candle, start hours 16 and 4, and a window that crosses midnight.
- 2h, local only: `bot fetch --strategy "$STRATEGY_PATH"` on live data passes all input checks (exit 0). Only its summary line is shared.

## Done when

- Every PR above is merged and CI is green.
- The settle measurement is recorded here, and the rule's defaults come from it.
- `bot fetch` on live data gives a 12H history that passes every input check for the real strategy.

## Questions for the user

1. Build 12H candles from **4h** (proposed: 3 sub-candles per window, fewest requests) or from **1h** (12 per window, finer, more requests)?
2. Use the **trade close** for features (proposed: matches the Bitget training data) or the **mark price**?
3. If the close is not settled within `T`: **skip the boundary** (proposed, fail closed) or decide on the last read?
4. Who runs the settle probe at the boundaries, 04:00 and 16:00 UTC (11:00 and 23:00 WIB)? The machine has to be awake for it.
