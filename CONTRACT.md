# Strategy file contract v1

This document is the canonical contract between the strategy exporter in
`quant-trading` and the Go bot in `lighter-perp-bot`. Copy it verbatim; the
two copies must stay byte-identical (`diff` them).

The Python reference implementation is `strategy_export/contract.py`.

A real strategy file is secret, and so is every fixture generated from it.
Neither may be committed to a public repository. Examples in this document
use dummy numbers.

## Strategy file

A UTF-8 JSON object. Every field is required; no other field is allowed.

```json
{
  "schema_version": 1,
  "name": "eth-12h-linear",
  "symbol": "ETHUSDT",
  "interval": "12h",
  "candle_start_hour_utc": 16,
  "decision_hours_utc": [4, 16],
  "min_history_candles": 11,
  "features": [
    {"type": "close_log_return", "lag": 1}
  ],
  "model": {
    "type": "linear",
    "weights": [0.0],
    "bias": 0.0
  },
  "signal": {"type": "sign"},
  "metadata": {
    "trained_at": "2026-07-25T00:00:00Z",
    "source_model_file": "model_weights_perpetual.pth",
    "source_model_sha256": "<64 lowercase hex>"
  }
}
```

### Validation rules

A strategy file that breaks any rule is rejected with `invalid_strategy`.

- Objects (root, each feature, `model`, `signal`, `metadata`) have exactly the
  fields shown above: unknown fields and missing fields are errors.
- Integer fields (`schema_version`, `candle_start_hour_utc`,
  `min_history_candles`, each `lag`, each entry of `decision_hours_utc`) must be
  JSON integers. `true`, `16.0` and `"16"` are errors.
- `schema_version` is `1`.
- `name` and `symbol` are non-empty strings.
- `interval` is `"12h"`.
- `candle_start_hour_utc` is in `0..23`.
- `decision_hours_utc` is exactly the ascending pair
  `sorted([start, (start + 12) % 24])`, where `start` is `candle_start_hour_utc`.
- `features` is a non-empty list. Each `type` is `"close_log_return"`, each
  `lag` is `>= 1`, and no lag appears twice.
- `min_history_candles >= max(lag) + 1`.
- `model.type` is `"linear"`. `model.weights` is a list of finite JSON numbers
  with exactly one weight per feature, in feature order. `model.bias` is a
  finite JSON number. `NaN` and `Infinity` literals are not JSON and are errors.
- `signal.type` is `"sign"`.
- `metadata.trained_at` is a valid UTC time formatted `YYYY-MM-DDTHH:MM:SSZ`.
- `metadata.source_model_file` is a non-empty string.
- `metadata.source_model_sha256` is 64 lowercase hex characters.

Duplicate JSON keys are undefined behaviour: producers must not emit them.
The Python implementation rejects them; consumers are not required to.

Leverage, position size, fees and capital are not part of the strategy file.
They belong to the bot's own config.

## Evaluating a boundary

Input: a `boundary` (UTC instant) and a list of 12H candles, each with an
`open_time` (UTC) and a `close`. All arithmetic is IEEE 754 float64.

Checks run in this order. The first violation is reported and evaluation
stops.

| # | Code                    | Violation |
|---|-------------------------|-----------|
| 1 | `misaligned_boundary`   | `boundary` is not `HH:00:00Z` with `HH` in `decision_hours_utc`. |
| 2 | `insufficient_history`  | fewer than `min_history_candles` candles. |
| 3 | `unsorted`              | some `open_time[i+1] < open_time[i]`. |
| 4 | `gap`                   | some `open_time[i+1] - open_time[i] != 12h` (a duplicate is a difference of 0). |
| 5 | `misaligned_end`        | last `open_time != boundary - 12h`. |
| 6 | `invalid_close`         | some `close` is not finite or is `<= 0`. |
| 7 | `non_finite_prediction` | the prediction is not finite. |

Every candle in the list is checked, including those older than the lags
need. Candles are never re-sorted or de-duplicated.

Then:

1. `returns[i] = ln(close[i+1] / close[i])` for `i` in `0..n-2`, computing the
   division first. `ln` follows IEEE 754: `ln(+Inf) = +Inf`, `ln(0) = -Inf`.
2. Feature `j` with lag `k` is `x[j] = returns[len(returns) - k]`; lag 1 is the
   newest return.
3. `prediction = (w[0]*x[0] + w[1]*x[1] + ... + w[m-1]*x[m-1]) + bias`, summed
   left to right starting from `0.0`.
4. If the prediction is not finite: `non_finite_prediction`.
5. `direction` is `+1` if `prediction > 0`, `-1` if `prediction < 0`, `0` if
   `prediction == 0`.

## Parity fixture (`fixtures/parity-v1.json`)

```json
{
  "schema_version": 1,
  "strategy_sha256": "<sha256 of the strategy file bytes>",
  "cases": [
    {
      "name": "normal-2026-10-30T04-11c",
      "boundary": "2026-10-30T04:00:00Z",
      "candles": [{"open_time": "2026-10-24T16:00:00Z", "close": 2000.0}],
      "expected_features": [0.0],
      "expected_prediction": 0.0,
      "expected_direction": 1
    }
  ],
  "error_cases": [
    {
      "name": "gap-missing-candle",
      "boundary": "2026-10-30T04:00:00Z",
      "candles": [],
      "expected_error": "gap"
    }
  ]
}
```

- `strategy_sha256` is the SHA-256 of the exact bytes of the strategy file the
  fixture was generated from. A consumer must refuse to run the fixture against
  a strategy file with a different hash.
- Timestamps use `YYYY-MM-DDTHH:MM:SSZ`.
- Candles are listed in the order they must be passed to the evaluator; that
  order is part of the case (see `unsorted`).
- Expected values are float64 results of this contract, not of the original
  PyTorch float32 model.

### Comparing results

- `expected_direction` and `expected_error` must match exactly.
- `expected_features` and `expected_prediction` must match within an absolute
  tolerance of `1e-12`. Implementations are not bit-identical: `ln` differs
  between math libraries by an ulp, and compilers may fuse `w*x + acc` into a
  single FMA instruction.

## Invalid strategy fixture (`fixtures/strategy-invalid-v1.json`)

```json
{
  "schema_version": 1,
  "strategy_sha256": "<sha256 of the valid strategy file the cases mutate>",
  "cases": [
    {
      "name": "unknown-top-level-field",
      "document": "{\"schema_version\": 1, ...}",
      "expected_error": "invalid_strategy"
    }
  ]
}
```

- `document` is the raw strategy file text, so cases can hold text that is not
  valid JSON (for example a `NaN` literal).
- Every case breaks exactly one rule and must be rejected with
  `invalid_strategy`.
