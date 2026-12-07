# lighter-perpetual-bot

A Go bot for trading a perpetual future on [Lighter](https://lighter.xyz), making one decision at each of two fixed times a day.

**Status:** Phase 1 (foundation and strategy contract). It does not trade yet. See [`docs/roadmap.md`](docs/roadmap.md).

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

## Development

Requirements: Go 1.27, [pre-commit](https://pre-commit.com), gitleaks, golangci-lint.

```sh
pre-commit install          # once per clone
go test -race ./...
golangci-lint run
```

The dummy fixtures in `internal/parity/testdata/` are generated from the example strategies in `examples/` by the Python reference in the private exporter repository. After changing an example, commit it, then regenerate and commit the fixtures:

```sh
make fixtures-dummy PRIVATE_REPO=/path/to/private-repo
```

The script reads the private repository but never writes to it. `go test ./cmd/bot -update` rewrites the `bot verify` golden output.

`CONTRACT.md` is a byte-identical copy of the contract kept with the private strategy exporter. Change it there first, then copy it here. Never edit it here alone.

## License

[MIT](LICENSE)
