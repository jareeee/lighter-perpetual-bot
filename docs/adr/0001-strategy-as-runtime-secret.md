# The strategy is a runtime secret; parity is proven with dummy fixtures

This repository is public, but the trading strategy (features, lags, weights, bias) is secret. The engine therefore contains no strategy: it loads a strategy file at runtime from `STRATEGY_PATH`, and no real strategy file, or fixture generated from one, is ever committed. Instead, CI proves the Go engine matches the private Python reference (`CONTRACT.md`) using **dummy fixtures**: the Python reference generates them from the dummy strategies in `examples/`. The real strategy is checked locally with `bot verify` against the private fixtures before use.

## Considered Options

- **Strategy compiled into the binary or committed to the repo**: rejected, because the repo is public.
- **A separate private `eth-strategy` repo**: rejected as more moving parts than a single secret file.
- **Dummy fixture expectations computed by the Go code itself**: rejected as circular. A misread of the contract would be baked into both the code and its expected values.
- **Dummy fixture expectations computed by hand**: kept only for a few readable unit tests. Hand-computed values share the author's reading of the contract, and they cover too few cases.

## Consequences

- Regenerating the dummy fixtures needs the private repo (`make fixtures-dummy PRIVATE_REPO=...`), so CI cannot regenerate them. CI can only check them.
- `.gitignore`, gitleaks and `tools/strategyguard` all guard against committing a real strategy file or fixture. gitleaks alone cannot do it, because strategy numbers do not look like secrets.
- Logs and `bot verify` output identify a strategy by its SHA-256, never by its contents.
