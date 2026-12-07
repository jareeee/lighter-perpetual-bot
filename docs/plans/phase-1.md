# Phase 1 plan: foundation and strategy contract

Goal: a public Go repo that loads a strategy file strictly, evaluates a boundary exactly as `CONTRACT.md` specifies, and proves parity with the Python reference. Dummy fixtures prove it in CI. `bot verify` proves it locally for the real strategy.

Ground rules for every step:

- Each step is split into small pull requests with one concern each, about 300 changed lines or fewer (generated fixtures not counted). The user reviews and merges. A PR that depends on another is opened only after that one is merged.
- The repo is public from the first push. Never `git add .`: stage files by name, and run `pre-commit run --all-files` before pushing.
- `CONTRACT.md` is never edited here. It changes in the private repo first and is copied over byte-identical.
- Examples, fixtures and tests contain dummy numbers only.

## PR sequence

| PR | Branch | Concern | Depends on |
|---|---|---|---|
| 1 | `chore/scaffold` | Module, docs, lint, pre-commit, CI, strategy guard (merged) | - |
| 2a | `feat/strategy-parser` | Strict JSON token parser: exact fields, duplicate keys, integer literals, finite floats | 1 |
| 2b | `feat/strategy-rules` | Value rules from `CONTRACT.md` "Validation rules", and `Load` with SHA-256 | 2a |
| 2c | `feat/example-strategies` | The two dummy strategies in `examples/` | 2b |
| 3a′ | `refactor/strictjson` | Move the strict JSON reader to `internal/strictjson`, so fixtures reuse it | 2c |
| 3a | `feat/parity-fixture-format` | Strict loading of the parity fixture format | 3a′ |
| 3a″ | `feat/invalid-fixture-format` | Strict loading of the invalid strategy fixture format | 3a |
| 3b | `feat/dummy-fixture-generator` | `scripts/gen_dummy_fixtures.py` (parity fixtures) and `Makefile` | 3a″ |
| 3b′ | `feat/dummy-invalid-cases` | Invalid strategy cases in the generator | 3b |
| 3c | `test/dummy-fixtures` | Generated dummy fixtures, and the invalid-fixture test | 3b′ |
| 4a | `feat/close-log-return` | `close_log_return` returns and lag selection, and the feature registry | 1 |
| 4b | `feat/linear-model` | `Predict` and `Sign` | 1 |
| 5a | `feat/evaluate-checks` | Input checks 1–6 in contract order (check 7 needs the prediction and comes with 5b) | 2b |
| 5b | `feat/evaluate-parity` | The evaluation path and the parity runner, with tests on the dummy fixtures | 3c, 4a, 4b, 5a |
| 6a | `feat/verify-cli` | `bot verify`: hash check and running the cases | 5b |
| 6b | `feat/verify-output` | Per-case output, `--show-values`, exit codes, golden tests | 6a |
| 6c | `docs/verify-readme` | `.env.example` and README usage | 6b |

The step sections below describe what each group of PRs builds and how it is verified.

## Step 0: tools and the initial commit (directly on `main`)

This step is the only commit made outside a PR, because a PR needs a base commit.

1. Install tools: `brew install gitleaks golangci-lint pre-commit`.
2. Add `PLANNING_PROMPT.md` to `.git/info/exclude`.
3. Write `.gitignore`:
   - `.env`, `.env.*` except `!.env.example`
   - `strategy*.json`, `!examples/*.example.json`
   - `parity-v1.json`, `strategy-invalid-v1.json`
   - `/strategies/`, `/fixtures/` (the private repo's layout; `strategy*.json` alone misses `strategies/eth-12h-linear.json`)
   - `*.pth`, `*.parquet`, `data/`
   - `/bin/`, `.DS_Store`
4. `git add CONTRACT.md .gitignore && git commit`.
5. Run `gitleaks git --redact`. It must report no leaks.
6. `gh repo create jareeee/lighter-perpetual-bot --public --source . --push`.

Verify:

- `git ls-files` lists exactly `.gitignore` and `CONTRACT.md`.
- `git check-ignore -v PLANNING_PROMPT.md` matches `.git/info/exclude`.
- `git check-ignore strategies/x.json fixtures/parity-v1.json .env` ignores all three.
- `git check-ignore examples/strategy.example.json` ignores nothing (exit 1).

## Step 1 (PR 1): module, docs, lint, pre-commit, CI, strategy guard

Files:

| File | Content |
|---|---|
| `go.mod` | `module github.com/jareeee/lighter-perpetual-bot`, `go 1.27` |
| `LICENSE` | MIT, `Copyright (c) 2026 jareeee` |
| `README.md` | What the bot is, the "no strategy in this repo" rule, dev setup (`pre-commit install`), status: Phase 1 |
| `CLAUDE.md`, `docs/agents/*`, `GLOSSARY.md` | Already drafted |
| `docs/adr/0001-strategy-as-runtime-secret.md`, `docs/roadmap.md`, `docs/plans/phase-1.md` | Already drafted |
| `cmd/bot/main.go` | Subcommand dispatch on stdlib `flag`. Only `help` for now. Unknown subcommand exits 2. |
| `.golangci.yml` | golangci-lint v2 config: default linters plus `errorlint`, `gocritic`, `misspell` |
| `.pre-commit-config.yaml` | Official gitleaks hook (pinned rev). `repo: local` hooks for `gofmt -l`, `go vet ./...` and `go run ./tools/strategyguard`. |
| `.github/workflows/ci.yml` | Job `go`: setup-go from `go.mod`, gofmt check, `go vet`, golangci-lint, `go test -race ./...`. Job `secrets`: gitleaks CLI over full history (`fetch-depth: 0`) and `go run ./tools/strategyguard --all`. |
| `tools/strategyguard/main.go` (+ `_test.go`) | Guard against a committed real strategy or fixture (rules below) |

Strategy guard rules (`tools/strategyguard`):

1. **Allowlist.** It is the set of SHA-256s of git-tracked `examples/*.example.json` files. Each must be a valid strategy file whose `name` starts with `dummy-` and whose `metadata.source_model_file` is `dummy.pth`. Otherwise the guard fails.
2. **Fixtures.** Any checked `.json` file whose top-level object has `strategy_sha256` must carry a hash from the allowlist.
3. **Strategy-shaped files.** Any checked `.json` file whose top-level object has both `features` and `model` must hash to an allowlist entry.
4. **Scope.** Pre-commit passes the staged files. `--all` checks every git-tracked file (used in CI).
5. **Output.** It prints the file path and the rule broken, never file contents.

Known limit: strategy numbers pasted into a non-JSON file (for example a Go test) are not caught. Review catches those.

Verify:

- `go build ./... && go test ./...`
- `golangci-lint run` passes. Confirm the installed version supports Go 1.27.
- `pre-commit run --all-files` passes.
- Strategy guard tests:
  - A temp repo containing a JSON file with an unknown `strategy_sha256` fails.
  - A strategy-shaped file that is not in the allowlist fails.
  - An example whose `name` lacks `dummy-` fails.
  - A clean repo passes.
- Push the branch and open the PR. CI is green on GitHub.

After merge, enable branch protection on `main`:

- Require a pull request.
- Required approvals: 0, because PRs are authored by the owner's account.
- Require status checks `go` and `secrets`, with the names CI actually reports.
- No force pushes and no deletion.

## Step 2 (PRs 2a–2c): strict strategy file loading

Files:

- `internal/strategy/strategy.go`: types `Strategy`, `Feature`, `Model`, `Signal`, `Metadata`.
- `internal/strategy/load.go`:
  - `Load(path string) (Strategy, [32]byte, error)` returns the strategy and the SHA-256 of the file bytes.
  - `Parse(data []byte) (Strategy, error)`.
- `internal/strategy/errors.go`: `*InvalidError` with `Code() == "invalid_strategy"` and a reason. Reasons name the rule and field path, never field values.
- `internal/strategy/*_test.go`: table tests (one per rule), a fuzz test, and tests on both example files.
- `examples/strategy.example.json`: the main dummy strategy (details below).
- `examples/strategy-flat.example.json`: same as the main example but with `bias: 0.0`, so a constant-close window gives a prediction of exactly `0` and direction `0`.

Parsing approach:

- Walk a `json.Decoder` token stream with `UseNumber`. This lets the parser:
  - Reject duplicate keys, at any depth.
  - Reject unknown and missing fields.
  - Reject trailing data after the root object.
- Integers must be plain JSON integer literals. `16.0`, `1e1`, `true` and `"16"` are rejected.
- Floats are parsed with `strconv.ParseFloat`. A range error (for example `1e400`) or a non-finite result is rejected. `NaN`/`Infinity` already fail as invalid JSON.
- `trained_at` must match `^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$` and parse as a real UTC time. That rejects, for example, `2026-02-30`.
- All the other rules from `CONTRACT.md` "Validation rules" are applied after parsing.

Main dummy strategy:

- `name: "dummy-eth-12h-linear"`, `candle_start_hour_utc: 16`, `decision_hours_utc: [4, 16]`.
- Dummy lags, `min_history_candles`, weights (mixed sign) and a non-zero bias.
- `source_model_file: "dummy.pth"`, and `source_model_sha256` is 64 zeros.

Verify:

- `go test ./internal/strategy/... -race`, plus `go test -fuzz FuzzParse -fuzztime 30s ./internal/strategy`.
- Every rule in `CONTRACT.md` "Validation rules" maps to at least one named test case. The PR description includes a checklist mapping rule to test.
- `pre-commit run --all-files`, which includes the strategy guard accepting both examples. CI green.

## Step 3 (PRs 3a–3c): dummy fixtures from the Python reference

Files:

- `scripts/gen_dummy_fixtures.py`: the generator, described below.
- `Makefile`, target `fixtures-dummy`:
  ```make
  "$(PRIVATE_REPO)/.venv/bin/python" -I -B scripts/gen_dummy_fixtures.py --private-repo "$(PRIVATE_REPO)" --out internal/parity/testdata
  ```
- `internal/parity/testdata/`:
  - `parity-dummy-v1.json` and `invalid-dummy-v1.json`, from the main example.
  - `parity-dummy-flat-v1.json`, from the flat example.
- `internal/parity/fixture.go`: strict loading of both fixture formats with `internal/strictjson`, with timestamps in exact `YYYY-MM-DDTHH:MM:SSZ`.
- `internal/parity/invalid_test.go`: every case in `invalid-dummy-v1.json` is rejected by `strategy.Parse` with `invalid_strategy`.

Generator behaviour (`scripts/gen_dummy_fixtures.py`):

1. **Refuse to run if:**
   - any `examples/*.example.json` is untracked or modified (`git diff --quiet`, `git ls-files --error-unmatch`), or
   - `--out` is outside this repo.
2. **Validate the examples.** Import `strategy_export.contract` from `--private-repo` (added to `sys.path`). `-B` stops Python writing `.pyc` files, so nothing in the private repo is written. Validate each example with the reference's `contract.parse_strategy`.
3. **Normal cases.** Build them from deterministic synthetic candle series, not cached market data. Cover several window sizes, both decision hours, and both directions. Each case is evaluated by `contract.evaluate`. The flat example adds a constant-close case with direction `0`.
4. **Error cases.** The generator builds its own error inputs from the dummy strategy's shape, at least one per error code, plus precedence cases. The expected code of each comes from `contract.evaluate`.
5. **Invalid strategy cases.** The generator builds them from the dummy strategy's shape, like the error inputs. Each must be rejected by `contract.parse_strategy`. All output is rendered with `json.dumps(..., indent=2, allow_nan=False)`.
6. **Assert coverage before writing:**
   - all seven error codes present,
   - directions `+1` and `-1` present (`0` in the flat fixture),
   - both decision hours present,
   - a window of exactly `min_history_candles` and a longer one present,
   - every `+1`/`-1` case has `|prediction| >= 1e-9`, so an ulp-level `ln` difference between platforms cannot flip a direction.

Verify:

- `make fixtures-dummy PRIVATE_REPO=...` succeeds. Running it a second time leaves `git diff --exit-code` clean, so output is deterministic.
- `git -C "$PRIVATE_REPO" status --short` is unchanged by the run.
- The strategy guard accepts the new fixtures, because their hashes are in the allowlist.
- Rename-leak drill:
  1. Copy a fixture and edit its `strategy_sha256`.
  2. Run `pre-commit run --files <copy>`. It must fail.
  3. Delete the copy.
- `go test ./internal/parity/...` passes. CI green.

## Step 4 (PRs 4a–4b): features and linear model

Files:

- `internal/features/close_log_return.go`:
  - `Returns(closes []float64) []float64`, with `returns[i] = math.Log(closes[i+1] / closes[i])`: the division first, then the log.
  - The `close_log_return` feature, `x = returns[len-lag]`.
- `internal/features/registry.go`: `Lookup(type)` maps feature `type` to its implementation (`func(returns, lag) (float64, error)`), and the strategy validator accepts exactly the registered types, so later feature types add an entry instead of a switch.
- `internal/model/linear.go`:
  - `Predict(weights, x, bias)`: `acc := 0.0; for j { acc += float64(w[j]*x[j]) }; return acc + bias`.
  - The explicit `float64(...)` conversion stops the compiler fusing the multiply-add (FMA), so arm64 and amd64 give identical results.
- `internal/model/direction.go`: `Sign(prediction) int`.
- Tests are hand-computed and readable. Examples:
  - Closes `1000, 2000, 3000` give returns `ln 2, ln 1.5`, and lag 1 is `ln 1.5`.
  - Weights `[1, 0]` with bias `-0.5` give direction `-1`.
  - `ln(+Inf) = +Inf` and `ln(0) = -Inf` propagate.
  - `Sign(-0.0) == 0`.

Verify:

- `go test ./internal/features/... ./internal/model/... -race`.
- `Predict` and `Sign` on literal `x` inputs give bit-identical results on linux/amd64 (CI) and darwin/arm64 (local). Results that involve `math.Log` are compared within `1e-12` only: Go's `Log` has an assembly path on amd64 and a pure Go path on arm64, so they can differ by an ulp.
- CI green.

## Step 5 (PRs 5a–5b): boundary evaluation and parity tests

Files:

- `internal/evaluate/evaluate.go`:
  - `Evaluate(s strategy.Strategy, boundary time.Time, candles []Candle) (Evaluation, error)`.
  - The checks run in contract order, and the first violation returns `*InputError{Code}`:
    1. `misaligned_boundary`
    2. `insufficient_history`
    3. `unsorted`
    4. `gap`
    5. `misaligned_end`
    6. `invalid_close`
    7. `non_finite_prediction`
  - Every candle is checked. Candles are never re-sorted or de-duplicated.
  - `Evaluation` holds the features, prediction and direction.
- `internal/evaluate/errors.go`: error code constants.
- `internal/parity/run.go`: `Run(s, fixture) Report`, with per-case `Result`s (`Pass`, mismatching fields with their absolute difference) and `Passed`/`Total` for the summary.
  - Direction and error code must match exactly.
  - Features and prediction must match within absolute `1e-12`, and the feature count must match.
  - A case expected to succeed that errors, or the other way round, is a failure.
- `internal/parity/parity_test.go`: runs `parity-dummy-v1.json` and `parity-dummy-flat-v1.json`.
- `internal/evaluate/evaluate_test.go`:
  - One hand case per error code.
  - Precedence cases, for example 10 candles with a gap give `insufficient_history`.
  - A non-UTC boundary `time.Time` is handled by instant, not by wall clock.

Verify:

- `go test ./... -race` with every dummy parity case passing.
- Mutation check by hand, not committed. Each change must make the parity test fail, and is then reverted:
  - swap the lag indexing,
  - swap checks 3 and 4,
  - drop the bias.
- CI green.

## Step 6 (PRs 6a–6c): `bot verify`, `.env.example`, README

Files:

- `cmd/bot/verify.go`: `bot verify --strategy <path> [--fixture <path>] [--invalid-fixture <path>] [--show-values]`.
  - `--strategy` defaults to `$STRATEGY_PATH`.
  - At least one fixture flag is required.
- `.env.example`: `STRATEGY_PATH=/etc/bot/strategy.json`, with a comment that the file is secret.
- `README.md`:
  - Usage of `bot verify`.
  - How to regenerate the dummy fixtures.
  - The secrecy rules.
  - Development setup.

`bot verify` behaviour:

1. Read the strategy bytes and compute their SHA-256. Every given fixture's `strategy_sha256` must equal it. Otherwise exit 2 with `fixture strategy_sha256 does not match strategy file`, printing only the first 12 hex characters of both hashes.
2. Load the strategy. An invalid strategy exits 1 with its reason (no values).
3. Run every case. Print `PASS`/`FAIL` per case name. For a failure, print the field and the order of magnitude of the absolute difference (`~1e-11`), so a known expected value cannot reveal the actual one. Error codes are always printed; strategy values only with `--show-values`.
4. Print a summary line: strategy hash prefix, then passed/total per fixture.
5. Exit 0 if all pass, 1 if any fail, 2 on usage or I/O errors.

Verify:

- `go test ./cmd/bot/...` with golden-output tests on the dummy fixtures:
  - all pass gives exit 0,
  - a tampered expected value gives exit 1 and no value printed,
  - a hash mismatch gives exit 2,
  - a missing flag gives exit 2.
- **Real parity, local only.** Run against the private files and keep only the exit code and summary line:
  ```sh
  go run ./cmd/bot verify --strategy "$PRIVATE_REPO/strategies/eth-12h-linear.json" --fixture "$PRIVATE_REPO/fixtures/parity-v1.json" --invalid-fixture "$PRIVATE_REPO/fixtures/strategy-invalid-v1.json"
  ```
  It must exit 0. The output is not pasted into the PR beyond the summary line.
- CI green.

## Done when

- Every PR in the sequence is merged and CI is green on `main`.
- `bot verify` exits 0 against the real private strategy and fixtures.
- `gitleaks git` over the full history and `go run ./tools/strategyguard --all` are clean.
- `diff CONTRACT.md "$PRIVATE_REPO/strategy_export/CONTRACT.md"` is empty.
