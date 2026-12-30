-- The tables of shadow and live trading. Their version is counted apart from
-- the paper engine's: a new version here must not lock out a bot paper that
-- runs from an older binary.
--
-- Sizes and positions are whole steps of the market, and the prices of orders
-- and fills whole ticks. A position is negative for a short.

CREATE TABLE live_accounts (
    id             text PRIMARY KEY CHECK (id <> ''), -- the bot's own name, never the index on Lighter
    mode           text NOT NULL CHECK (mode IN ('shadow', 'testnet', 'mainnet')),
    market_id      integer NOT NULL,
    size_decimals  smallint NOT NULL CHECK (size_decimals BETWEEN 0 AND 18), -- what a step and a tick are
    price_decimals smallint NOT NULL CHECK (price_decimals BETWEEN 0 AND 18),
    initial_equity double precision CHECK (initial_equity > 0 AND initial_equity < 'Infinity'), -- of the virtual account
    created_at     timestamptz NOT NULL,
    UNIQUE (id, mode), -- for the foreign key of live_intents
    CONSTRAINT live_accounts_virtual CHECK ((mode = 'shadow') = (initial_equity IS NOT NULL))
);

-- One row for each boundary, also if it led to no order. The target is the
-- newest one worked out: after the close of a flip there is a second. It is
-- kept because an order that fills in part is tried again for the same one.
CREATE TABLE live_decisions (
    account_id      text NOT NULL REFERENCES live_accounts (id),
    boundary        timestamptz NOT NULL,
    strategy_sha256 text NOT NULL CHECK (strategy_sha256 ~ '^[0-9a-f]{64}$'),
    direction       smallint CHECK (direction IN (-1, 0, 1)),
    reason          text CHECK (reason <> ''), -- why there is no direction
    settled_close   double precision CHECK (settled_close > 0 AND settled_close < 'Infinity'),
    price           double precision CHECK (price > 0 AND price < 'Infinity'),
    decided_at      timestamptz NOT NULL,
    equity          double precision CHECK (abs(equity) < 'Infinity'), -- what the target is worked out from
    target          bigint,
    target_reason   text CHECK (target_reason <> ''), -- why it is flat against the direction
    PRIMARY KEY (account_id, boundary),
    CONSTRAINT live_decisions_direction_or_reason CHECK ((direction IS NULL) <> (reason IS NULL)),
    CONSTRAINT live_decisions_price CHECK (direction IS NULL OR (settled_close IS NOT NULL AND price IS NOT NULL)),
    CONSTRAINT live_decisions_target CHECK (target IS NULL OR (direction IS NOT NULL AND equity IS NOT NULL AND sign(target) IN (0, direction))),
    CONSTRAINT live_decisions_target_reason CHECK (target_reason IS NULL OR (target IS NOT NULL AND target = 0))
);

-- An order that the bot means to send, stored before it is sent. The outcome
-- is that of the transaction. It does not say whether the order filled.
CREATE TABLE live_intents (
    account_id      text NOT NULL,
    client_order_id bigint NOT NULL CHECK (client_order_id BETWEEN 1 AND 281474976710655), -- 48 bits on Lighter
    mode            text NOT NULL,
    purpose         text NOT NULL CHECK (purpose IN ('boundary', 'close', 'kill', 'low_equity')),
    boundary        timestamptz,
    attempt         smallint NOT NULL CHECK (attempt > 0), -- counts the orders of one boundary or command
    position        bigint NOT NULL, -- before the order
    buy             boolean NOT NULL,
    size            bigint NOT NULL CHECK (size > 0),
    price           bigint NOT NULL CHECK (price > 0), -- the worst one
    reduce_only     boolean NOT NULL,
    key_index       smallint,
    nonce           bigint CHECK (nonce >= 0),
    tx_hash         text CHECK (tx_hash <> ''),
    expires_at      timestamptz,
    created_at      timestamptz NOT NULL,
    outcome         text CHECK (outcome IN ('executed', 'failed', 'expired')),
    settled_at      timestamptz,
    PRIMARY KEY (account_id, client_order_id),
    FOREIGN KEY (account_id, mode) REFERENCES live_accounts (id, mode),
    FOREIGN KEY (account_id, boundary) REFERENCES live_decisions (account_id, boundary),
    UNIQUE (account_id, boundary, attempt),
    UNIQUE (account_id, tx_hash),
    CONSTRAINT live_intents_boundary CHECK ((purpose = 'boundary') = (boundary IS NOT NULL)),
    CONSTRAINT live_intents_only_closes CHECK (purpose = 'boundary' OR reduce_only),
    -- An order against the position is reduce-only and never larger than it,
    -- so no order can flip it.
    CONSTRAINT live_intents_reduce CHECK (reduce_only = (position <> 0 AND buy = (position < 0)) AND (NOT reduce_only OR size <= abs(position))),
    CONSTRAINT live_intents_signed CHECK (num_nonnulls(key_index, nonce, tx_hash, expires_at) = CASE mode WHEN 'shadow' THEN 0 ELSE 4 END),
    CONSTRAINT live_intents_settled CHECK ((outcome IS NULL) = (settled_at IS NULL))
);

-- Nothing new is signed while the result of an order is unknown.
CREATE UNIQUE INDEX live_intents_one_open ON live_intents (account_id) WHERE outcome IS NULL;

-- An order that expired leaves its nonce to the next one, and so can one that
-- failed.
CREATE UNIQUE INDEX live_intents_nonce ON live_intents (account_id, key_index, nonce) WHERE outcome IS NULL OR outcome = 'executed';

CREATE TABLE live_fills (
    account_id      text NOT NULL,
    trade_id        bigint NOT NULL, -- Lighter's; made up in shadow
    client_order_id bigint NOT NULL,
    at              timestamptz NOT NULL,
    size            bigint NOT NULL CHECK (size > 0),
    price           bigint NOT NULL CHECK (price > 0),
    fee             double precision NOT NULL CHECK (abs(fee) < 'Infinity'),
    PRIMARY KEY (account_id, trade_id),
    FOREIGN KEY (account_id, client_order_id) REFERENCES live_intents (account_id, client_order_id)
);

CREATE TABLE live_equity (
    account_id text NOT NULL REFERENCES live_accounts (id),
    at         timestamptz NOT NULL, -- by Lighter's clock
    equity     double precision NOT NULL CHECK (abs(equity) < 'Infinity'),
    position   bigint NOT NULL,
    PRIMARY KEY (account_id, at)
);

-- While a halt has no end, the bot sends nothing by itself.
CREATE TABLE live_halts (
    account_id text NOT NULL REFERENCES live_accounts (id),
    at         timestamptz NOT NULL,
    reason     text NOT NULL CHECK (reason <> ''),
    ended_at   timestamptz CHECK (ended_at >= at),
    PRIMARY KEY (account_id, at)
);

CREATE UNIQUE INDEX live_halts_one_open ON live_halts (account_id) WHERE ended_at IS NULL;

-- What the user asked for with bot control, in order. The bot sets handled_at,
-- so that a close runs once.
CREATE TABLE live_controls (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    account_id text NOT NULL REFERENCES live_accounts (id),
    command    text NOT NULL CHECK (command IN ('pause', 'close', 'kill', 'resume')),
    at         timestamptz NOT NULL DEFAULT now(),
    handled_at timestamptz
);
