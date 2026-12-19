# Phase 3 plan: paper engine

Goal: trade the strategy on paper against Lighter's live market data, with the money rules of the Python paper trader adapted to Lighter: fees, hourly funding and a liquidation check, kept in Postgres. An offline replay runs the same engine over recorded snapshots. Nothing here sends an order or needs an API key.

Ground rules are the same as Phases 1 and 2:

- Each PR has one concern and about 300 changed lines or fewer.
- The agent builds and reviews each PR, then merges it once CI is green.
- Market data, account numbers and the strategy are never committed. Tests use dummy numbers.
- Logs and command output never print a prediction or the features. A direction is printed only by `bot paper` and `bot replay`, whose output is not meant to be shared.

## The Python paper trader (read 2026-12-18)

Facts from the private repository's `quant_trading/paper/` and `quant_trading/postgres_broker.py`, kept here so the Go port can be checked against them:

- **Cadence.** A polling loop runs the engine every few minutes, so a decision can come up to about 5 minutes after a boundary. Missed boundaries are replayed later with historical fills.
- **At a boundary.** Funding and liquidation are processed first. Then **any open position is closed**, and a new one is opened if the direction is not 0. The same direction twice in a row also closes and reopens, paying the fee twice. Direction 0 closes and stays flat.
- **Fill price.** The open of the 1h market candle starting at the boundary. No slippage.
- **Sizing.** `margin = wallet × margin_fraction`, `qty = floor(margin × leverage / price)` to the size step. Size compounds on the realized wallet. A quantity under the minimum fails the run.
- **Fees.** A taker fee rate on `qty × price`, on the open and on the close.
- **PnL.** Realized `direction × qty × (exit − entry)`; unrealized at the mark price. The wallet is floored at 0.
- **Funding.** `payment = direction × qty × mark × rate` per funding event while a position is open. A payment stamped exactly at a boundary is paid by the outgoing position.
- **Liquidation.** An isolated-margin price fixed at entry, `entry × L / (L + 1 − mmr × L)` for a long and `entry × L / (L − 1 + mmr × L)` for a short. It is checked against 4h mark candle lows and highs and against the live mark. On liquidation the position's margin is lost.
- **Controls.** Pause and kill switch block new entries only. The open position is still closed at the next boundary.
- **Store.** Postgres tables `accounts`, `positions`, `fills`, `funding_events`, `equity_snapshots`, `runs` and others. Each fill and funding event has a unique event key, so a rerun cannot book it twice. A run is one transaction.

## What Lighter does (checked 2026-12-18)

From `docs.lighter.xyz` and read-only calls to the live API:

- **Fees.** Standard accounts pay 0 maker and 0 taker. Plus pays 0.4 bp maker and 1 bp taker, Advanced 0.4 bp and 2.8 bp. The bot's fee rate is config, default 0.
- **Funding.** Hourly, on the hour, peer to peer. A positive rate means longs pay shorts. Lighter computes the payment on the **index** price. `/fundings` gives `value`, the USD per ETH paid that hour, and `direction`, the side that pays. The client already turns this into `LongPays` (2d). The paper engine charges `|qty| × LongPays`, paid by longs and received by shorts. The meaning of `direction` is inferred from live data, not documented.
- **Margin for ETH** (`orderBookDetails`, units of 1/10000, inferred from the official Python SDK):
  - initial margin 5% by default (20×), at least 2% (50× at most);
  - maintenance margin 1.2%;
  - close-out margin 0.8%;
  - liquidation fee 1%.
- **Liquidation.** Margin uses the **mark** price. Below maintenance margin, Lighter closes the whole position at a price derived from the mark, and charges up to the 1% fee. Below close-out, the insurance fund takes the position over.
- **Mark price.** A median of an impact price, an index-plus-premium price and the mark on centralized exchanges. No endpoint for mark price history was found in the docs; `/candles` holds trades.
- **Sizes.** Step 0.0001 ETH, tick $0.01. Minimum order 0.002 ETH and 10 USDC.

## Decisions

These follow the Python paper trader unless Lighter differs, as the user confirmed in the answers below.

- **One account, cross margin, one position.** Account value = wallet + unrealized PnL at the mark.
- **Decision.** At a boundary, `bot fetch`'s path (settle rule, 12H build, input checks), then `evaluate.Evaluate`.
- **No decision changes nothing.** An input error, an unsettled close, or a boundary missed because the bot was down all mean no decision for that boundary: an open position stays open until the next boundary with a decision, and the reason is recorded. Funding and liquidation checks go on. This matches the Python engine, which rolls back when the model fails, and its live executor, which skips a missed window (answer 6). Missed boundaries are never replayed late: a late decision is no longer the strategy's decision, as with the settle rule's limit `T`.
- **Fill price** is the `last_trade_price` read right after the close has settled, recorded as a snapshot so replay gets the same price. The 4h close at the boundary is recorded too.
- **Rebalance.** At every boundary the old position is closed and the new one opened at the same fill price, as in Python (answer 1).
- **Sizing** as in Python, with leverage capped at `1 / min_initial_margin_fraction`. A quantity under the minimum means no position for that boundary, logged, instead of a failed run.
- **Fees.** `fee_rate × qty × price` on each open and close. Default 0.
- **Funding.** For each hourly payment at time `t` with `opened_at < t ≤ closed_at`: wallet −= `direction × qty × LongPays`. A payment at a boundary is paid by the outgoing position, as in Python. Funding is applied at every hourly check, and a payment not published yet is retried, never skipped (the Python engine can skip one). If an hour's payment or candle is still missing an hour later, while the newer ones are there, it counts as none, and that is logged. Otherwise one hole in Lighter's data would stop the engine for good.
- **Liquidation.** Cross margin against Lighter's maintenance margin: the position is liquidated when `wallet + direction × qty × (P − entry) ≤ qty × P × mmf`. `P` is the live mark at each hourly check, and between checks the 1h trade candle low (long) or high (short), since no mark history was found. On liquidation the position is closed at the price where the inequality turns, or at the nearest price the market traded at if it was already past that (a large funding payment can do this), minus the liquidation fee on its notional, and the wallet is floored at 0. No new entry before the next boundary.
  - An hour's range is checked before the payment at its end, so a position liquidated in that hour does not pay it.
  - This is an approximation. Lighter's partial liquidation and insurance fund are not modelled.
  - Trade candle wicks reach further than the mark, which is a median, so the paper engine tends to liquidate earlier than Lighter would.
  - Cross margin puts the whole wallet behind the position. With a margin fraction below 1, the Python engine (isolated) loses only the margin and liquidates sooner; this engine does not.
- **Money config** is bot config, never the strategy file: initial capital, leverage, margin fraction, fee rate. Margin fractions and the liquidation fee are read from `orderBookDetails` at startup and recorded, with config overrides for replay.
- **Store.** Postgres, through `github.com/jackc/pgx/v5`, the first dependency of the module. Tables follow the Python ones that the engine needs: `accounts`, `positions`, `fills`, `funding_events`, `decisions` (boundary, strategy SHA-256, direction or the reason for none) and `equity_snapshots`. Every write carries an event key, and one engine step is one transaction. Migrations are plain SQL files embedded in the binary.
- **Replay** runs the same engine with an in-memory store over a snapshot directory, with no network, and prints a summary: trades, fees, funding, final equity. Replay of the same snapshots gives the same numbers byte for byte, so the engine takes its clock from the snapshots' `Date`, never from `time.Now`.
- **Process.** `bot paper` is one long-running process: at each boundary it decides, and every hour (5 minutes past) it applies funding and checks liquidation. It holds a Postgres advisory lock so only one runs per account. A kill switch and pause wait for Phase 5's API, so Phase 3 has none.

## PR sequence

| PR | Branch | Concern | Depends on |
|---|---|---|---|
| 3a | `feat/lighter-margin` | Margin fractions, liquidation fee, size step and minimums from `orderBookDetails` | - |
| 3b | `feat/paper-config` | Bot config: capital, leverage, margin fraction, fee rate, account id; env vars and validation | - |
| 3c | `feat/paper-ledger` | `internal/paper`: account, position, sizing, open and close with fees, PnL; pure functions | 3a |
| 3d | `feat/paper-funding` | Funding payments over a position's life, keyed per hour | 3c |
| 3e | `feat/paper-liquidation` | Liquidation price and check on mark and candle extremes, liquidation close | 3c |
| 3f | `feat/paper-step` | The engine step: boundary (close, decide, open) and hourly (funding, liquidation); events out, no I/O, time passed in | 3d, 3e |
| 3g | `feat/store-schema` | Postgres migrations and a pgx store for the tables above. Both CI test jobs get a Postgres service; locally the store tests skip when `TEST_DATABASE_URL` is unset, in CI they fail (not `DATABASE_URL`, so a test can never touch the bot's own database) | 3c |
| 3h | `feat/store-engine` | Write a step's events in one transaction, idempotent by event key; advisory lock | 3f, 3g |
| 3i | `feat/paper-cli` | `bot paper`: the loop that reads Lighter, settles, evaluates, steps and stores | 3h |
| 3j | `feat/replay-cli` | `bot replay`: the engine over a snapshot directory with an in-memory store | 3f |

3a and 3b, and later 3d, 3e and 3g, touch different files and can be built at the same time.

## Verify

- Every PR: `go test -race ./...`, CI green on amd64 and arm64.
- 3c to 3f: hand-computed cases on dummy numbers: a long and a short round trip with and without fees, a flip, the same direction twice, direction 0, funding paid and received, a payment at a boundary, a liquidation on a candle extreme and on the live mark, a quantity under the minimum.
- 3g, 3h: against a real Postgres (the CI service, a local one otherwise): migrations from empty, a step written twice gives one set of rows, a failed step writes nothing.
- 3j: replaying the same snapshots twice gives identical output.
- 3i, local only: `bot paper` with the real strategy runs over at least two boundaries and an hourly check in between. Only counts and times are shared.

## Done when

- Every PR above is merged and CI is green.
- `bot paper` has run on live data over at least two boundaries without a manual fix.
- `bot replay` over those boundaries' snapshots reproduces the stored fills and funding.

The gate before Phase 4 stays as in the roadmap: the model is re-validated on Lighter data in the private research repository, and the paper results on Lighter are judged acceptable.

## Answers from the user (2026-12-18)

1. **Same direction twice:** close and reopen at every boundary, resizing to the wallet, as the Python paper trader does.
2. **Fill price:** the last trade read right after the close settles.
3. **Missed boundaries:** skipped, never replayed late.
4. **Postgres:** runs locally on the Mac.
5. **Starting money:** initial capital and leverage have no default in the repository. The local values go in a gitignored `.env`.
6. **No decision:** an open position stays open until the next boundary with a decision.
