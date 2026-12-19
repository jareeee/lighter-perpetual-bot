-- The paper engine's tables. Amounts are double precision, so a float64
-- comes back exactly as it was written. Postgres sorts NaN above Infinity,
-- so "< 'Infinity'" rejects both.

CREATE TABLE accounts (
    id              text PRIMARY KEY CHECK (id <> ''),
    initial_capital double precision NOT NULL CHECK (initial_capital > 0 AND initial_capital < 'Infinity'),
    wallet          double precision NOT NULL CHECK (wallet >= 0 AND wallet < 'Infinity'),
    checked_to      timestamptz NOT NULL, -- funding and liquidation are processed up to here
    last_boundary   timestamptz,          -- the newest boundary handled
    created_at      timestamptz NOT NULL
);

CREATE TABLE positions (
    account_id   text NOT NULL REFERENCES accounts (id),
    opened_at    timestamptz NOT NULL,
    direction    smallint NOT NULL CHECK (direction IN (-1, 1)),
    quantity     double precision NOT NULL CHECK (quantity > 0 AND quantity < 'Infinity'),
    entry        double precision NOT NULL CHECK (entry > 0 AND entry < 'Infinity'),
    closed_at    timestamptz CHECK (closed_at >= opened_at),
    close_action text CHECK (close_action IN ('close', 'liquidation')),
    PRIMARY KEY (account_id, opened_at),
    CONSTRAINT positions_closed_with_action CHECK ((closed_at IS NULL) = (close_action IS NULL))
);

CREATE UNIQUE INDEX positions_one_open ON positions (account_id) WHERE closed_at IS NULL;

-- The event key of a fill or a payment names what happened, so writing the
-- same event twice cannot book it twice.
CREATE TABLE fills (
    account_id text NOT NULL,
    event_key  text NOT NULL CHECK (event_key <> ''),
    opened_at  timestamptz NOT NULL, -- the position it belongs to
    action     text NOT NULL CHECK (action IN ('open', 'close', 'liquidation')),
    at         timestamptz NOT NULL,
    direction  smallint NOT NULL CHECK (direction IN (-1, 1)), -- of the position, not of the order
    quantity   double precision NOT NULL CHECK (quantity > 0 AND quantity < 'Infinity'),
    price      double precision NOT NULL CHECK (price > 0 AND price < 'Infinity'),
    pnl        double precision NOT NULL CHECK (abs(pnl) < 'Infinity'), -- before fees
    fee        double precision NOT NULL CHECK (fee >= 0 AND fee < 'Infinity'),
    wallet     double precision NOT NULL CHECK (wallet >= 0 AND wallet < 'Infinity'), -- after the fill
    PRIMARY KEY (account_id, event_key),
    FOREIGN KEY (account_id, opened_at) REFERENCES positions (account_id, opened_at)
);

CREATE TABLE funding_events (
    account_id text NOT NULL,
    event_key  text NOT NULL CHECK (event_key <> ''),
    opened_at  timestamptz NOT NULL, -- the position that paid or received
    at         timestamptz NOT NULL,
    long_pays  double precision NOT NULL CHECK (abs(long_pays) < 'Infinity'), -- USD per unit of size
    payment    double precision NOT NULL CHECK (abs(payment) < 'Infinity'),   -- positive: the position paid
    wallet     double precision NOT NULL CHECK (wallet >= 0 AND wallet < 'Infinity'), -- after the payment
    PRIMARY KEY (account_id, event_key),
    FOREIGN KEY (account_id, opened_at) REFERENCES positions (account_id, opened_at)
);

CREATE TABLE decisions (
    account_id      text NOT NULL REFERENCES accounts (id),
    boundary        timestamptz NOT NULL,
    strategy_sha256 text NOT NULL CHECK (strategy_sha256 ~ '^[0-9a-f]{64}$'),
    direction       smallint CHECK (direction IN (-1, 0, 1)),
    reason          text CHECK (reason <> ''), -- why there is no direction
    settled_close   double precision CHECK (settled_close > 0 AND settled_close < 'Infinity'),
    fill_price      double precision CHECK (fill_price > 0 AND fill_price < 'Infinity'),
    decided_at      timestamptz NOT NULL,
    PRIMARY KEY (account_id, boundary),
    CONSTRAINT decisions_direction_or_reason CHECK ((direction IS NULL) <> (reason IS NULL))
);

CREATE TABLE equity_snapshots (
    account_id text NOT NULL REFERENCES accounts (id),
    at         timestamptz NOT NULL,
    reason     text NOT NULL CHECK (reason <> ''), -- what the snapshot was taken for
    wallet     double precision NOT NULL CHECK (wallet >= 0 AND wallet < 'Infinity'),
    unrealized double precision NOT NULL CHECK (abs(unrealized) < 'Infinity'),
    mark       double precision NOT NULL CHECK (mark > 0 AND mark < 'Infinity'),
    PRIMARY KEY (account_id, at, reason)
);
