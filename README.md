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

## Development

Requirements: Go 1.27, [pre-commit](https://pre-commit.com), gitleaks, golangci-lint.

```sh
pre-commit install          # once per clone
go test -race ./...
golangci-lint run
```

`CONTRACT.md` is a byte-identical copy of the contract kept with the private strategy exporter. Change it there first, then copy it here. Never edit it here alone.

## License

[MIT](LICENSE)
