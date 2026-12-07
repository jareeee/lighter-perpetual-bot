"""Generate the dummy parity fixtures from the example strategies.

Run it with the private repo's Python, through make:

    make fixtures-dummy PRIVATE_REPO=/path/to/private-repo

Expected values come from the Python reference (strategy_export.contract in
the private repo), which is imported read-only: -B stops Python writing .pyc
files there. Candles are synthetic and built from the dummy strategy's
shape, so nothing here depends on the real strategy or on market data.
"""

from __future__ import annotations

import argparse
import copy
import hashlib
import json
import subprocess
import sys
from datetime import datetime, timedelta, timezone
from pathlib import Path

REPO = Path(__file__).resolve().parent.parent
H12 = timedelta(hours=12)
MIN_ABS_PREDICTION = 1e-9  # so an ulp-level ln difference cannot flip a direction

# (example strategy, output file)
TARGETS = (
    ("examples/strategy.example.json", "parity-dummy-v1.json"),
    ("examples/strategy-flat.example.json", "parity-dummy-flat-v1.json"),
)
INVALID_TARGET = ("examples/strategy.example.json", "invalid-dummy-v1.json")
RAW = "@@raw@@"  # placeholder replaced by a literal json.dumps cannot write


class GenerationError(Exception):
    pass


def committed_example(path: str) -> bytes:
    """Return the committed bytes of an example. Fixtures must name these
    exact bytes (not a checkout with converted line endings), or the strategy
    guard in CI rejects them."""
    return subprocess.run(
        ["git", "show", f"HEAD:{path}"], cwd=REPO, capture_output=True, check=True,
    ).stdout


def check_examples_committed() -> None:
    """Refuse to run while any example is untracked or modified."""
    for path in sorted(p.relative_to(REPO).as_posix() for p in (REPO / "examples").glob("*.example.json")):
        tracked = subprocess.run(
            ["git", "ls-files", "--error-unmatch", path],
            cwd=REPO, capture_output=True,
        )
        clean = subprocess.run(
            ["git", "diff", "--quiet", "HEAD", "--", path], cwd=REPO,
        )
        if tracked.returncode != 0 or clean.returncode != 0:
            raise GenerationError(f"{path} is untracked or has uncommitted changes")


def window(boundary: datetime, closes: list[float]) -> list:
    """Candles that end right before boundary, one per close, oldest first."""
    first = boundary - H12 * len(closes)
    return [contract.Candle(first + H12 * i, close) for i, close in enumerate(closes)]


def candles_json(candles: list) -> list[dict]:
    return [
        {"open_time": contract.format_utc(c.open_time), "close": c.close}
        for c in candles
    ]


def normal_inputs(strategy: dict) -> list[tuple[str, datetime, list[float]]]:
    """Rising, falling and constant closes, at both decision hours, with a
    window of exactly min_history_candles and longer ones."""
    n = strategy["min_history_candles"]
    day = datetime(2026, 10, 30, tzinfo=timezone.utc)
    shapes = {
        "rising": lambda size: [2000.0 + 10 * i for i in range(size)],
        "falling": lambda size: [2000.0 - 10 * i for i in range(size)],
        "zigzag": lambda size: [2000.0 + (25 if i % 2 else -15) + i for i in range(size)],
        "constant": lambda size: [2000.0] * size,
    }
    inputs = []
    for hour in strategy["decision_hours_utc"]:
        boundary = day.replace(hour=hour)
        for size in (n, n + 3, n + 8):
            for shape, closes in shapes.items():
                name = f"normal-{boundary:%Y-%m-%dT%H}-{size}c-{shape}"
                inputs.append((name, boundary, closes(size)))
    return inputs


def error_inputs(strategy: dict) -> list[tuple[str, datetime, list, str]]:
    """At least one input per error code, plus precedence cases where two
    violations meet and the earlier check must win."""
    n = strategy["min_history_candles"]
    boundary = datetime(2026, 10, 30, strategy["decision_hours_utc"][0], tzinfo=timezone.utc)
    good = window(boundary, [2000.0 + i for i in range(n + 2)])

    def with_close(i: int, close: float) -> list:
        out = list(good)
        out[i] = contract.Candle(out[i].open_time, close)
        return out

    swapped = list(good)
    swapped[2], swapped[3] = swapped[3], swapped[2]
    duplicated = good[:3] + [good[2]] + good[3:]  # only fault: a 0h step
    overflow = [2000.0] * (n + 2)
    overflow[-2:] = [1e-300, 1e300]  # the newest ratio overflows to +inf
    underflow = [2000.0] * (n + 2)
    underflow[-2:] = [1e300, 5e-324]  # the newest ratio underflows to 0

    return [
        ("boundary-not-decision-hour", boundary + timedelta(hours=1), good, "misaligned_boundary"),
        ("boundary-not-on-the-hour", boundary + timedelta(minutes=30), good, "misaligned_boundary"),
        ("boundary-before-short-history", boundary + timedelta(hours=1), good[-(n - 1):], "misaligned_boundary"),
        ("history-one-short", boundary, good[-(n - 1):], "insufficient_history"),
        ("history-empty", boundary, [], "insufficient_history"),
        ("history-short-with-gap", boundary, good[-n:-2] + good[-1:], "insufficient_history"),
        ("unsorted-swap", boundary, swapped, "unsorted"),
        ("gap-missing-candle", boundary, good[:3] + good[4:], "gap"),
        ("gap-duplicate-candle", boundary, duplicated, "gap"),
        ("unsorted-before-gap", boundary, swapped[:5] + swapped[6:], "unsorted"),
        ("gap-before-misaligned-end", boundary + H12 * 2, good[:3] + good[4:], "gap"),
        ("end-one-candle-early", boundary + H12 * 2, good, "misaligned_end"),
        ("end-before-invalid-close", boundary + H12 * 2, with_close(1, 0.0), "misaligned_end"),
        ("invalid-close-zero", boundary, with_close(1, 0.0), "invalid_close"),
        ("invalid-close-negative", boundary, with_close(0, -2000.0), "invalid_close"),
        # The newest close feeds lag 1, so ln(0) would also make the
        # prediction non-finite: the close check must come first.
        ("invalid-close-before-prediction", boundary, with_close(-1, 0.0), "invalid_close"),
        ("prediction-overflow", boundary, window(boundary, overflow), "non_finite_prediction"),
        ("prediction-underflow", boundary, window(boundary, underflow), "non_finite_prediction"),
    ]


def build(strategy: dict, sha: str) -> dict:
    cases = []
    for name, boundary, closes in normal_inputs(strategy):
        candles = window(boundary, closes)
        result = contract.evaluate(strategy, boundary, candles)
        cases.append({
            "name": name,
            "boundary": contract.format_utc(boundary),
            "candles": candles_json(candles),
            "expected_features": list(result.features),
            "expected_prediction": result.prediction,
            "expected_direction": result.direction,
        })
    error_cases = []
    for name, boundary, candles, want in error_inputs(strategy):
        try:
            contract.evaluate(strategy, boundary, candles)
        except contract.StrategyInputError as err:
            got = err.code
        else:
            got = None
        if got != want:
            raise GenerationError(f"{name}: reference gave {got}, want {want}")
        error_cases.append({
            "name": name,
            "boundary": contract.format_utc(boundary),
            "candles": candles_json(candles),
            "expected_error": got,
        })
    return {
        "schema_version": contract.SCHEMA_VERSION,
        "strategy_sha256": sha,
        "cases": cases,
        "error_cases": error_cases,
    }


def check_coverage(strategy: dict, fixture: dict, directions: set[int]) -> None:
    cases, errors = fixture["cases"], fixture["error_cases"]
    names = [c["name"] for c in cases + errors]
    missing = [
        ("error codes", set(contract.INPUT_ERROR_CODES) - {c["expected_error"] for c in errors}),
        ("directions", directions - {c["expected_direction"] for c in cases}),
        ("decision hours", set(strategy["decision_hours_utc"])
         - {contract.parse_utc(c["boundary"]).hour for c in cases}),
    ]
    for what, gap in missing:
        if gap:
            raise GenerationError(f"no case covers {what} {sorted(gap)}")
    sizes = {len(c["candles"]) for c in cases}
    n = strategy["min_history_candles"]
    if n not in sizes or max(sizes) <= n:
        raise GenerationError("need a window of exactly min_history_candles and a longer one")
    if len(set(names)) != len(names):
        raise GenerationError("case names repeat")
    for c in cases:
        if c["expected_direction"] != 0 and abs(c["expected_prediction"]) < MIN_ABS_PREDICTION:
            raise GenerationError(f"{c['name']}: |prediction| below {MIN_ABS_PREDICTION}")


def invalid_inputs(strategy: dict) -> list[tuple[str, str, str]]:
    """(name, document, field) triples, with values taken from the dummy
    strategy's shape. Each document is not a JSON object, or breaks exactly
    one rule of CONTRACT.md "Validation rules"; field is a word the
    reference's rejection message must contain, so a case cannot pass
    because a different rule fired."""
    start = strategy["candle_start_hour_utc"]
    lags = [f["lag"] for f in strategy["features"]]
    weights = strategy["model"]["weights"]
    year = strategy["metadata"]["trained_at"][:4]
    sha = strategy["metadata"]["source_model_sha256"]
    text = json.dumps(strategy)

    def changed(*path, value=None, raw=None, delete=False, also=None) -> str:
        doc = copy.deepcopy(strategy)
        if also:
            also(doc)
        target = doc
        for key in path[:-1]:
            target = target[key]
        if delete:
            del target[path[-1]]
        else:
            target[path[-1]] = RAW if raw is not None else value
        out = json.dumps(doc)
        if raw is None:
            return out
        if out.count(f'"{RAW}"') != 1:
            raise GenerationError("raw placeholder is not unique")
        return out.replace(f'"{RAW}"', raw)

    def hours(h: int):  # decision hours matching start h, so only one rule breaks
        return lambda doc: doc.update(decision_hours_utc=sorted([h, (h + 12) % 24]))

    def no_features(doc):
        doc["model"]["weights"] = []

    return [
        ("not-json", text[:-1], "JSON"),
        ("empty-document", "", "JSON"),
        ("trailing-data", text + " {}", "JSON"),
        ("not-an-object", "[]", "object"),
        ("weight-nan-literal", changed("model", "weights", 0, raw="NaN"), "NaN"),
        ("bias-infinity-literal", changed("model", "bias", raw="Infinity"), "Infinity"),
        ("unknown-top-level-field", changed("extra", value=1), "extra"),
        ("unknown-feature-field", changed("features", 0, "extra", value=1), "extra"),
        ("unknown-model-field", changed("model", "extra", value=1), "extra"),
        ("unknown-signal-field", changed("signal", "extra", value=1), "extra"),
        ("unknown-metadata-field", changed("metadata", "extra", value=1), "extra"),
        ("missing-top-level-field", changed("signal", delete=True), "signal"),
        ("missing-feature-type", changed("features", 0, "type", delete=True), "type"),
        ("missing-feature-lag", changed("features", 0, "lag", delete=True), "lag"),
        ("missing-model-type", changed("model", "type", delete=True), "type"),
        ("missing-model-weights", changed("model", "weights", delete=True), "weights"),
        ("missing-model-bias", changed("model", "bias", delete=True), "bias"),
        ("missing-signal-type", changed("signal", "type", delete=True), "type"),
        ("missing-trained-at", changed("metadata", "trained_at", delete=True), "trained_at"),
        ("missing-source-model-sha256", changed("metadata", "source_model_sha256", delete=True), "source_model_sha256"),
        ("schema-version-2", changed("schema_version", value=2), "schema_version"),
        ("schema-version-float", changed("schema_version", value=1.0), "schema_version"),
        ("schema-version-exponent", changed("schema_version", raw="1e0"), "schema_version"),
        ("schema-version-bool", changed("schema_version", value=True), "schema_version"),
        ("name-empty", changed("name", value=""), "name"),
        ("name-not-string", changed("name", value=1), "name"),
        ("symbol-empty", changed("symbol", value=""), "symbol"),
        ("interval-not-12h", changed("interval", value="1h"), "interval"),
        ("interval-not-string", changed("interval", value=12), "interval"),
        ("start-hour-24", changed("candle_start_hour_utc", value=24, also=hours(24)), "candle_start_hour_utc"),
        ("start-hour-negative", changed("candle_start_hour_utc", value=-1, also=hours(-1)), "candle_start_hour_utc"),
        ("start-hour-string", changed("candle_start_hour_utc", value=str(start)), "candle_start_hour_utc"),
        ("start-hour-bool", changed("candle_start_hour_utc", value=True), "candle_start_hour_utc"),
        ("decision-hours-descending", changed("decision_hours_utc", value=sorted(strategy["decision_hours_utc"], reverse=True)), "decision_hours_utc"),
        ("decision-hours-wrong-pair", changed("decision_hours_utc", value=sorted([(start + 1) % 24, (start + 13) % 24])), "decision_hours_utc"),
        ("decision-hours-one-entry", changed("decision_hours_utc", value=[start]), "decision_hours_utc"),
        ("decision-hours-float", changed("decision_hours_utc", 0, value=float(strategy["decision_hours_utc"][0])), "decision_hours_utc[0]"),
        ("min-history-equals-max-lag", changed("min_history_candles", value=max(lags)), "min_history_candles"),
        ("min-history-bool", changed("min_history_candles", value=True), "min_history_candles"),
        ("features-empty", changed("features", value=[], also=no_features), "features"),
        ("features-not-list", changed("features", value=strategy["features"][0]), "features"),
        ("feature-not-object", changed("features", 0, value=lags[0]), "features[0]"),
        ("feature-type-unknown", changed("features", 0, "type", value="close_return"), "features[0].type"),
        ("feature-lag-zero", changed("features", 0, "lag", value=0), "features[0].lag"),
        ("feature-lag-negative", changed("features", 0, "lag", value=-1), "features[0].lag"),
        ("feature-lag-float", changed("features", 0, "lag", value=float(lags[0])), "features[0].lag"),
        ("feature-lag-string", changed("features", 0, "lag", value=str(lags[0])), "features[0].lag"),
        ("feature-lag-huge", changed("features", 0, "lag", value=2**63), "lag"),
        ("feature-lag-repeated", changed("features", 1, "lag", value=lags[0]), "lag"),
        ("model-type-unknown", changed("model", "type", value="logistic"), "model.type"),
        ("weights-not-list", changed("model", "weights", value=weights[0]), "model.weights"),
        ("weights-one-short", changed("model", "weights", value=weights[:-1]), "model.weights"),
        ("weights-one-long", changed("model", "weights", value=weights + [weights[0]]), "model.weights"),
        ("weight-string", changed("model", "weights", 0, value=str(weights[0])), "model.weights[0]"),
        ("weight-bool", changed("model", "weights", 0, value=True), "model.weights[0]"),
        ("weight-null", changed("model", "weights", 0, value=None), "model.weights[0]"),
        ("weight-overflow", changed("model", "weights", 0, raw="1e400"), "model.weights[0]"),
        ("bias-string", changed("model", "bias", value=str(strategy["model"]["bias"])), "model.bias"),
        ("signal-type-unknown", changed("signal", "type", value="threshold"), "signal.type"),
        ("trained-at-not-string", changed("metadata", "trained_at", value=int(year)), "metadata.trained_at"),
        ("trained-at-date-only", changed("metadata", "trained_at", value=f"{year}-01-01"), "metadata.trained_at"),
        ("trained-at-impossible-date", changed("metadata", "trained_at", value=f"{year}-02-30T00:00:00Z"), "metadata.trained_at"),
        ("trained-at-fractional-seconds", changed("metadata", "trained_at", value=f"{year}-01-01T00:00:00.5Z"), "metadata.trained_at"),
        ("trained-at-offset", changed("metadata", "trained_at", value=f"{year}-01-01T00:00:00+00:00"), "metadata.trained_at"),
        ("trained-at-year-zero", changed("metadata", "trained_at", value="0000-01-01T00:00:00Z"), "metadata.trained_at"),
        ("source-model-file-empty", changed("metadata", "source_model_file", value=""), "metadata.source_model_file"),
        ("source-model-file-not-string", changed("metadata", "source_model_file", value=1), "metadata.source_model_file"),
        ("sha256-uppercase", changed("metadata", "source_model_sha256", value=sha[:-1] + "A"), "metadata.source_model_sha256"),
        ("sha256-short", changed("metadata", "source_model_sha256", value=sha[:63]), "metadata.source_model_sha256"),
        ("sha256-not-hex", changed("metadata", "source_model_sha256", value="g" * 64), "metadata.source_model_sha256"),
    ]


def build_invalid(strategy: dict, sha: str) -> dict:
    cases = []
    for name, document, field in invalid_inputs(strategy):
        try:
            contract.parse_strategy(document)
        except contract.InvalidStrategyError as err:
            if field not in str(err):
                raise GenerationError(f"{name}: rejected, but not for {field}") from None
        except Exception as err:
            raise GenerationError(f"{name}: reference raised {type(err).__name__}") from None
        else:
            raise GenerationError(f"{name}: reference accepted the document")
        cases.append({"name": name, "document": document, "expected_error": contract.INVALID_STRATEGY})
    if len({c["name"] for c in cases}) != len(cases):
        raise GenerationError("invalid case names repeat")
    return {"schema_version": contract.SCHEMA_VERSION, "strategy_sha256": sha, "cases": cases}


def render(document: dict) -> str:
    return json.dumps(document, indent=2, allow_nan=False) + "\n"


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--private-repo", type=Path, required=True)
    parser.add_argument("--out", type=Path, required=True)
    args = parser.parse_args(argv)

    out = args.out.resolve()
    if not out.is_relative_to(REPO / "internal"):
        raise GenerationError("--out must be inside this repo's internal/ directory")
    check_examples_committed()

    global contract
    sys.path.insert(0, str(args.private_repo.resolve()))
    from strategy_export import contract  # noqa: E402 (needs the path above)

    # Build and check every fixture before writing any, so a failure never
    # leaves a mix of new and old files.
    rendered = {}
    for example, filename in TARGETS:
        data = committed_example(example)
        strategy = contract.parse_strategy(data)
        fixture = build(strategy, hashlib.sha256(data).hexdigest())
        flat = strategy["model"]["bias"] == 0
        check_coverage(strategy, fixture, {0} if flat else {1, -1})
        rendered[filename] = render(fixture)
    example, filename = INVALID_TARGET
    data = committed_example(example)
    invalid = build_invalid(contract.parse_strategy(data), hashlib.sha256(data).hexdigest())
    rendered[filename] = render(invalid)
    out.mkdir(parents=True, exist_ok=True)
    for filename, text in rendered.items():
        (out / filename).write_text(text, encoding="utf-8")
        print(f"wrote {out.relative_to(REPO) / filename}")
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except GenerationError as err:
        print(f"gen_dummy_fixtures: {err}", file=sys.stderr)
        sys.exit(1)
