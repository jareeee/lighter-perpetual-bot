# lighter-perpetual-bot

A Go bot for trading a perpetual future on [Lighter](https://lighter.xyz), making one decision at each of two fixed times a day.

**Status:** Phase 3 (paper engine) is done. The bot trades on paper only and places no real orders. See [`docs/roadmap.md`](docs/roadmap.md).

## The strategy is not in this repository

This repository is public, but the strategy it runs is secret. The bot loads the strategy at runtime from a strategy file (`STRATEGY_PATH`). The file's format and the exact evaluation rules are defined in [`CONTRACT.md`](CONTRACT.md). For why it works this way, see [`docs/adr/0001-strategy-as-runtime-secret.md`](docs/adr/0001-strategy-as-runtime-secret.md).

Never commit:

- a real strategy file, or any fixture generated from one,
- model weights, market data or backtest results,
- `.env` files, API keys or private keys.

Examples, fixtures and tests use dummy numbers only. Three layers guard this:

- `.gitignore`;
- [gitleaks](https://github.com/gitleaks/gitleaks), for credentials;
- [`tools/strategyguard`](tools/strategyguard), for strategy files and fixtures, which gitleaks cannot recognise.

## Checking a strategy file: `bot verify`

`bot verify` checks that this bot evaluates a strategy file exactly like the Python reference, using parity fixtures generated alongside the strategy file (see [`CONTRACT.md`](CONTRACT.md)).

```sh
go run ./cmd/bot verify --strategy /path/to/strategy.json \
  --fixture /path/to/parity-v1.json \
  --invalid-fixture /path/to/strategy-invalid-v1.json
```

- `--strategy` defaults to `$STRATEGY_PATH` (see [`.env.example`](.env.example)). Give `--fixture`, `--invalid-fixture` or both.
- Each fixture must name the strategy file's SHA-256; otherwise verify stops before running anything.
- It prints `PASS` or `FAIL` per case, then a summary line: `strategy <hash prefix>…  <fixture> passed/total`.
- A failure names the field and the order of magnitude of the difference. `--show-values` also prints the expected and actual values. **They come from the secret strategy: never paste them anywhere public.** Share only the summary line.
- Exit codes: `0` every case passes, `1` a case fails or the strategy file is invalid, `2` usage, I/O, fixture format or hash mismatch.

Try it on the dummy example strategy:

```sh
go run ./cmd/bot verify --strategy examples/strategy.example.json \
  --fixture internal/parity/testdata/parity-dummy-v1.json \
  --invalid-fixture internal/parity/testdata/invalid-dummy-v1.json
```

## Checking live data: `bot fetch`

`bot fetch` gets the 12H candles for one boundary from Lighter's public API and runs the strategy's input checks on them. It needs no API key and prints no prediction or direction.

```sh
go run ./cmd/bot fetch --strategy examples/strategy.example.json
```

- It takes the newest boundary. With `--wait` it waits for the next one and must finish within `--limit` (15 minutes) after it.
- The close counts as final once two reads in a row agree. `--delay` (default 5s, measured) is the time from the boundary to the first read, `--retry` the time between reads.
- Every raw response is recorded in `--snapshots` (default `$SNAPSHOT_DIR`, or `data/snapshots`).
- `12H candles 160/160` in the summary line is how many candles it got and how many it asked for, not how many the strategy needs. **Share the line only if the two numbers are equal.** Otherwise the result tells where the missing candle is compared to the strategy's history, and so does the error above it.
- Exit codes: `0` every check passes, `1` a check fails, the close did not settle, Lighter gave no usable data or the strategy file is invalid, `2` usage, or a file or directory that cannot be used.

## Trading on paper: `bot paper`

`bot paper` runs the strategy on Lighter's live prices with paper money: fees, hourly funding and a liquidation check. It places no orders and needs no API key. The account is kept in Postgres.

```sh
createdb lighter_bot        # once
cp .env.example .env        # once, then fill it in
set -a; . ./.env; set +a
go run ./cmd/bot paper
```

- It decides at each boundary (04:00 and 16:00 UTC) and applies funding and the liquidation check 5 minutes after each hour, until interrupted. A restart goes on where it stopped.
- The computer must be awake at a boundary, or within 15 minutes after it. Otherwise the boundary is missed and an open position stays open.
- `PAPER_INITIAL_CAPITAL` counts only when the account is new. For a new account, use a new `PAPER_ACCOUNT_ID`.
- Only one process can run an account. The recordings of its steps must fit the database: to start over with an empty database, use a new `PAPER_ACCOUNT_ID` or move `<snapshots>/paper/<account id>/` away.
- The output shows directions and money. **Do not share it.**
- Exit codes: `0` interrupted, `1` the strategy file is invalid, the account or the market cannot be used, or a step could not be stored, `2` usage, settings, or no database.

## Trading in shadow: `bot shadow`

`bot shadow` runs the path of the live bot, without an exchange: real decisions, sizes and limit prices on a virtual account. Each order fills against Lighter's real order book, read at that moment. It sends no order and needs no API key. It uses the same database as `bot paper`, in tables of its own, and both can run at the same time.

```sh
set -a; . ./.env; set +a
go run ./cmd/bot shadow
```

- The money settings are `LIVE_*` and `SHADOW_*` in `.env`. All but `SHADOW_ACCOUNT_ID` are required, and none is taken from `PAPER_*`. The fill cost it measures holds only for the size it trades: set the size you mean to trade live.
- It acts at each boundary only. As with paper, the computer must be awake then, or within 15 minutes after it. A restart goes on where it stopped.
- `SHADOW_INITIAL_EQUITY` counts only when the account is new. For a new account, use a new `SHADOW_ACCOUNT_ID`.
- What it leaves out: funding, liquidation, Lighter's margin check, and a move of the market while an order is on its way. `bot paper` has funding and liquidation.
- The output shows directions and money. **Do not share it, nor the recordings** in `<snapshots>/shadow/<account id>/`.
- Exit codes: those of `bot paper`.

## Comparing the two: `bot compare`

`bot compare` lists each boundary since both accounts have decisions: what paper decided, what shadow decided, and what shadow's fills cost against the last trade price that it read for its decision.

```sh
set -a; . ./.env; set +a
go run ./cmd/bot compare
```

- `same` means the same direction from the same settled close and the same strategy file. `neither` means that neither had a decision, such as after a gap. `missing` means that one of the two has nothing stored for the boundary, which is normal for some seconds after it.
- The cost is for one way, in basis points of the traded value. Above 0, the fills were worse than that price. Paper reads its own price by the same rule, a moment earlier or later, so the two can differ.
- It only reads and does not migrate the database, so paper and shadow can keep running, also from an older binary.
- The output shows directions. **Do not share it.**
- Exit codes: `0` every boundary is the same or has no decision, `1` one differs or is missing, `2` usage, or no database.

## Running the paper engine again: `bot replay`

`bot replay` takes the steps of `bot paper` again, from what it recorded in `<snapshots>/paper/<account id>/`, one directory per step: the responses, the money settings, and the account before and after. It uses no network and no database, prints every event and ends with a summary. Two replays print the same bytes.

```sh
go run ./cmd/bot replay --strategy examples/strategy.example.json --account paper-eth
```

- It checks every step against the recorded account and stops at the first difference, such as a missing recording.
- It needs the strategy file that the steps were recorded with. After a change of strategy, start a new account.
- The output shows directions and money. **Do not share it, nor the recordings.**
- Exit codes: `0` the same as recorded, `1` a difference, or the strategy file is invalid, `2` usage, another strategy, or recordings that cannot be read.

## Development

Requirements: Go 1.27, [pre-commit](https://pre-commit.com), gitleaks, golangci-lint.

```sh
pre-commit install          # once per clone
go test -race ./...
golangci-lint run
```

The store tests need a Postgres database of their own and skip without one:

```sh
createdb lighter_bot_test   # once
TEST_DATABASE_URL=postgres://localhost/lighter_bot_test go test -race ./internal/store
```

The dummy fixtures in `internal/parity/testdata/` are generated from the example strategies in `examples/` by the Python reference in the private exporter repository. After changing an example, commit it, then regenerate and commit the fixtures:

```sh
make fixtures-dummy PRIVATE_REPO=/path/to/private-repo
```

The script reads the private repository but never writes to it. `go test ./cmd/bot -update` rewrites the `bot verify` golden output.

`CONTRACT.md` is a byte-identical copy of the contract kept with the private strategy exporter. Change it there first, then copy it here. Never edit it here alone.

## License

[MIT](LICENSE)
