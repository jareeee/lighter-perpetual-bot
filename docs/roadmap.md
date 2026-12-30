# Roadmap

A Go bot that trades one perpetual (ETH) on Lighter twice a day, at the strategy's decision hours (04:00 and 16:00 UTC). The strategy is secret and is loaded at runtime from a strategy file (see `docs/adr/0001-strategy-as-runtime-secret.md`).

Each phase ships as a series of small pull requests. No real money trades before Phase 4's go-live gate is passed.

## Phase 1: Foundation and strategy contract

Set up the Go module, lint, pre-commit and CI. Build strict strategy file loading and validation (`invalid_strategy`). Build the boundary evaluation: the seven input error codes in contract order, then `close_log_return` features, linear model and sign signal rule. Prove parity with the Python reference using dummy fixtures in CI, and with the real strategy through a local `bot verify`.

Detailed plan: [`docs/plans/phase-1.md`](plans/phase-1.md).

## Phase 2: Lighter public market data

- Map the ETH perp to its Lighter market id.
- Fetch candles, funding and mark price from Lighter's public API.
- The contract needs 12H candles that open at 16:00 and 04:00 UTC. If Lighter only offers a 00:00/12:00 grid (which the contract rejects with `misaligned_boundary` / `misaligned_end`), build 12H candles from 1H or 4H candles.
- Measure when Lighter's latest close becomes final. On Bitget, a close fetched exactly at the boundary sometimes changed on the next fetch. Pick a settle rule: wait N seconds, or re-fetch until two reads agree.
- Record raw candle snapshots so later phases can replay them.

Detailed plan: [`docs/plans/phase-2.md`](plans/phase-2.md).

## Phase 3: Paper engine

Port the paper trader's behaviour to Go:

- Accounting, with fees configurable (default 0, matching Lighter Standard accounts).
- Funding payments and a liquidation check.
- A Postgres store and an offline replay mode over recorded candles.

Position size, leverage, fees and capital come from the bot config, never from the strategy file. Direction `0` means flat: close any open position and open none.

Detailed plan: [`docs/plans/phase-3.md`](plans/phase-3.md).

**Gate before Phase 4:** the model was trained on Bitget data. Re-validate it on Lighter data (in the private research repo) and confirm that paper results on Lighter are acceptable.

## Phase 4: Shadow and live trading

- Use the official SDK `github.com/elliottech/lighter-go`, which signs in pure Go.
- Use an API key that cannot withdraw. On Lighter that is a key with a market whitelist, which the owner's wallet must set.
- Run a shadow mode first: compute and log the orders the bot would place, without sending them.
- At each boundary, compute the new direction first, then reconcile the actual position towards it. The old Bitget executor closed the old position before computing the signal.
- Add a kill switch, pause and manual close, and read them before every action.
- Reconcile the position against the exchange at startup and at every boundary. Fail closed on any doubt: no order when state is unknown.

Detailed plan: [`docs/plans/phase-4.md`](plans/phase-4.md).

## Phase 5: API and dashboard

Expose state (position, PnL, last evaluation, kill switch) over an HTTP API. Consider reusing the existing Next.js dashboard. The dashboard's controls (kill switch, pause, close) must actually reach the bot.

## Phase 6: Deployment

- Docker image on a VPS.
- The strategy file is mounted at `/etc/bot/strategy.json` with `chmod 600`.
- Logs record only the strategy's SHA-256, never its contents.
- Secrets come from the environment or mounted files, never from the image.
