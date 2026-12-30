# Phase 4 plan: shadow and live trading

Goal: hold on Lighter the position that the strategy asks for, with real orders. First in shadow, where the bot computes and records every order and sends none. Then on Lighter's testnet. Then, behind a gate that only the user can open, with real money.

Ground rules are the same as Phases 1 to 3, and four more:

- Each PR has one concern and about 300 changed lines or fewer. The agent builds and reviews each PR, then merges it once CI is green.
- Market data, account numbers and the strategy are never committed. Tests use dummy numbers.
- **The agent never sends an order and never sees a key.** The user creates the accounts and keys, deposits, and starts every process that can send an order, on testnet too. The agent writes the code and tests it against a fake exchange.
- **When in doubt, no order.** A state that the bot cannot prove ends in no order, never in a guess.
- Live money settings live only in the gitignored `.env`. Results, and how they compare with the private research, stay out of this repository.
- The index of the live account is never committed, logged in CI or put in a PR. This does not hide the trades: Lighter's public trade list carries the account ids of both sides, so someone who watches the market at the boundary times can find the account and see its directions.

## What Lighter does (checked 2026-12-30)

From `docs.lighter.xyz`, the source of `lighter-go` v1.0.17 and read-only calls to the live API:

- **SDK.** `lighter-go` is pure Go. A test program that signs an order offline builds without cgo for macOS and Linux arm64. It brings in `go-ethereum` and `gnark-crypto`. Its HTTP client takes no context and has a global cache. By default a transaction stays valid for 10 minutes.
- **Keys.** An API key is not limited by default: it can trade, make secure withdrawals (only to the owner's own L1 address) and move money between accounts of the same owner. A key with a **market whitelist** can only send orders, cancels, leverage and margin changes in the listed markets. Withdrawals and transfers then fail with `71003`. An IP whitelist and an expiry of at most 180 days are also possible. The owner's L1 wallet signs these limits, so the key cannot loosen them. They do not carry over to a new key.
- **Key type.** Lighter deprecates Schnorr keys on 2027-01-15. New keys are ECDSA.
- **Orders.** A market order is immediate-or-cancel, with a worst price. What cannot fill at that price is cancelled. Standard accounts pay no fee and wait 300 ms as a taker. Orders can be reduce-only.
- **`sendTx` answering 200 means accepted, not executed.** The result comes from `/tx?by=hash` (0 failed, 1 pending, 2 executed, 3 pending final state). With a non-empty `ae` in its `event_info`, a transaction was put in a block without effect, whatever its status. Executed does not mean filled either: an immediate-or-cancel order that fills nothing is an executed transaction.
- **Nonces** go up by one per key, from a start that can be the time of registration in milliseconds. While a key is idle its next nonce stays the same. For a key slot without a key, `nextNonce` returns the time, which proves nothing: preflight must check the key first. Some failures use up the nonce and others do not. Signing again with a new nonce while the first order may still execute can place it twice. A client order id only blocks a duplicate while the first order is still open, so it does not protect a market order.
- **Reads.** `/account` needs no key: collateral, position, sign, entry price, liquidation price, and a `transaction_time`. Orders by client id need an auth token, which the key signs for at most 8 hours.
- **Price check.** `sendTx` refuses a limit order that is more than 5% from the market (`21733`). The docs name only limit orders for perps, so a market order with a worst price further away should pass. `bot drill` must show that, since `LIVE_CLOSE_SLIPPAGE` can be more than 5%.
- **Margin.** A taker order is not checked for margin up front. A fill that would leave too little margin is cancelled.
- **Limits.** A Standard account gets 60 requests per minute, `sendTx` included. Requests without a key count per IP address, requests with an auth token count per owner.
- **Stop-loss orders** trigger on the mark price, have a worst price of their own, and expire after 30 days at most.
- **Testnet** is a separate exchange with test money: chain id 300 instead of 304, and other market ids (ETH is 4095, not 0).
- **Jurisdiction.** Lighter blocks some countries by the IP address of the request (error `20558`).

Not found in the docs, to be settled on the way:

- whether the web app can set a market whitelist, or only a request signed by the wallet;
- whether `transaction_time` in `/account` proves that a fill is already included;
- whether `/account` shows the leverage setting of a market the account never traded.

## Decisions

**Position**

- **One decision path.** Shadow and live take the direction from the same code as `bot paper`: settle rule, 12H build, input checks, `evaluate.Evaluate`. The old Bitget executor closed the position first and computed the signal after. Here the decision comes first, and no decision changes nothing, as in Phase 3.
- **The exchange is the truth.** At each boundary the bot reads the account, computes the target, and trades the difference:
  - target size = `floor(equity × margin fraction × leverage / price)` to the size step, with equity read from Lighter;
  - **same direction:** one order for the difference, reduce-only if the position shrinks. Without fees this ends in the same position as the paper engine's close and reopen, and pays the spread on the difference only;
  - **other direction:** a reduce-only close, confirmed; then the account is read again and the new position opened. If the second order fails, the account is flat, never double;
  - **direction 0:** a reduce-only close.
- A difference under the market's minimum order is not traded, unless it closes the whole position.
- **Orders** are market orders. The worst price is the best price in the book moved by a configured slippage limit. What is left unfilled is tried again at a new price, at most 5 times, and only within the 15 minutes after the boundary.
- **Leverage.** The bot sizes with its own setting. It only checks that the account's margin setting on Lighter is cross and allows clearly more than that. At exactly the same leverage, a little slippage would get the order cancelled.

**Sending an order exactly once**

1. Read the controls and the account. Compute the order.
2. Sign it with an explicit nonce and an expiry 30 seconds away on Lighter's clock, not the Mac's.
3. Store the intent in Postgres: boundary, step, client order id, nonce, transaction hash, expiry. Only then send.
4. Ask for the result by hash until it is final. An error or a timeout from `sendTx` is not a result.
5. An order counts as never executed only when its expiry passed 10 seconds ago, Lighter does not know its transaction, and its nonce is still unused. The next order then gets the same nonce, so the two cannot both execute. A transaction that Lighter shows as failed had no effect. Until one of these is certain, nothing new is signed. If Lighter answers for 2 minutes and it is still not certain, the order is unsettled. No answer at all is not a result: the bot asks again later.
6. Read the fills. The next order waits until the account shows the position that the fills lead to.

The stop-loss order and its cancel take the same path, since they share the key's nonces. The reads of the nonce and of the result are checked for stale responses, like those of the account.

After a crash, the start goes through the open intents from step 4 on, before anything else. If a result cannot be settled, the bot halts.

**Safety**

- **Halted** means that the bot sends nothing by itself until the user runs `resume`. The stop-loss on Lighter stays in place. The bot halts when the position or the open orders differ from what its own fills lead to (a manual trade, a liquidation, a deleveraging), when an order's result cannot be settled, and when the lowest equity was reached.
- **Closing always works.** `close` and `kill` work in every state, a halt included, as soon as the last intent is settled or expired. They are reduce-only and sized from a fresh read of the account, so they can neither grow nor flip a position. Closes for `close`, `kill` and the lowest equity are not bound by the 5 tries and the 15 minutes, and have their own, wider slippage limit: a limit meant for entries must not block the exit in a crash.
- **Controls** are rows in Postgres, written by `bot control` and read before every order and every few seconds in between. Without the database there is no order. The way out is then Lighter's web app.

| Command | Effect |
|---|---|
| `pause` | Nothing opens or grows. The position is closed at the next boundary, as in the Python paper trader. |
| `close` | Close now, stay flat until the next boundary. |
| `kill` | Close now, then halt. |
| `resume` | End a pause or a halt, after showing the account as it is now. |
| `status` | Show the position, the last decision, the last error and the controls. |

- **Limits,** all required and without a default in the repository: leverage, margin fraction, the largest position in USD, the lowest equity, and the two slippage limits. At or under the lowest equity, checked every minute, the bot closes the position and halts. They are `LIVE_*` settings and are never taken from `PAPER_*`.
- **If the bot is dead,** nothing above works, and a position can stay open for days. So each open position gets a reduce-only stop-loss order on Lighter, at the price where equity reaches the lowest equity. It is replaced when the position changes, and renewed at each boundary. If it cannot be placed, the position is closed. Two cases need care (answer 4):
  - a position too small to lose that much needs no stop, such as the first ones after go-live;
  - a stop beyond the liquidation price would never trigger. The bot refuses to open with such settings.
- **Key.** ECDSA only, for a sub-account that holds nothing but the bot's money, so a stolen key can lose that balance at most. It is read from a file outside the repository that only the bot's user can read; the bot refuses other permissions. It is never in `.env`, the logs, the recordings or the database. Auth tokens go in the header, never in a URL.
- **Preflight.** `bot live` checks at every start, and refuses to run otherwise: the key belongs to the account, it has a whitelist with only the ETH market, it does not expire within 14 days, the account is on cross margin with no foreign position or order, and every limit is set. Without `--send` it stops after these checks.
- **SDK.** Pinned, and imported by one package only, which offers three things: sign an order, sign a cancel, and sign an auth token. Withdrawals, transfers and key changes are not reachable from the bot. The SDK's own HTTP client is not used.

**Requests**

- `bot paper` and the live bot share one IP address and are both busy at a boundary. A step of `bot paper` has recorded at most 8 requests so far. The live bot sends its auth token with its private reads, asks for a result every 2 seconds, and keeps to a fixed budget of 30 requests per minute, with part of it reserved for the result of an open intent and for closing.
- A 429 is never an answer about an order. The bot waits and asks again.

**Shadow and testnet**

- **`bot shadow`** runs the whole path on mainnet data with no key. A virtual account takes the place of the exchange: orders fill against the real order book, read at that moment. It therefore goes through opens, resizes and flips, not only the first open. It leaves out funding, liquidation, the margin check, and a move of the market while an order is on its way: an order fills against the same book that set its limit price.
- **`bot drill`** runs on testnet only, and refuses mainnet. It goes through a fixed list of directions in minutes: open, resize, flip, close, kill, and a restart in the middle of an order. It needs no strategy. The user starts it.
- **`bot compare`** lists, per boundary, the decision of paper against that of shadow or live, and the distance between the fill price and the price at the decision. It is for the user's eyes: the output is not shared.
- `bot paper` keeps running next to both as the yardstick.
- **A newer binary can lock out a running one.** `bot shadow`, `bot live`, `bot drill` and `bot control` migrate the live tables, and an older binary refuses a newer version when it connects again. After a PR with a live migration (4k), rebuild and restart shadow between two boundaries before any newer command uses its database. `bot compare` only reads and never migrates.

## PR sequence

| PR | Branch | Concern | Depends on |
|---|---|---|---|
| 4a | `refactor/decision` | Split the decision from `Runner.boundary`; replay output stays byte-identical | - |
| 4b | `feat/lighter-account` | Read the account and the order book, with a check that a response is not stale | - |
| 4c | `feat/live-target` | `internal/live`: target against actual position gives orders or a reason; sizing, limits, worst price; pure functions | - |
| 4d | `feat/live-schema` | Tables for intents, fills, controls, equity and halts | 4c |
| 4e | `feat/shadow-cli` | `bot shadow` with the virtual account | 4a to 4d |
| 4f | `feat/compare-cli` | `bot compare` | 4e |
| 4g | `feat/signer` | The SDK behind one small package; the key file; a test that gitleaks catches a throwaway key | - |
| 4h | `feat/lighter-tx` | `sendTx`, next nonce, result by hash, orders by client id, fills, key limits | - |
| 4i | `feat/live-executor` | Sending exactly once, and recovery after a crash, against the fake exchange | 4c, 4d, 4g, 4h |
| 4j | `feat/live-controls` | `bot control`, halts and the lowest equity | 4i |
| 4k | `feat/live-stop` | The stop-loss order on Lighter | 4j |
| 4l | `feat/live-cli` | `bot live`: preflight, `--send`, the loop | 4a, 4k |
| 4m | `feat/drill-cli` | `bot drill`, and the runbook: setup, start, stop, what to do when it halts | 4l |
| 4n | `feat/alerts` | A message to the user when the bot halts or stops running (answer 5) | 4l |

4a, 4b, 4c, 4g and 4h touch different files and can be built at the same time. Shadow comes early so that its days run while the rest is built.

## Verify

- Every PR: `go test -race ./...`, CI green on amd64 and arm64.
- 4a: `bot replay` over the recorded paper run gives the same output before and after.
- 4c: hand-computed cases: open, grow, shrink, flip, flat, under the minimum, over each limit.
- 4i: the fake exchange injects one fault at a time: a timeout after the order was accepted, a 429 while the result is unknown, a rejection with and without a used nonce, no fill, a partial fill, a stale account, and a crash after every numbered step above. After each one there must be no double order, and either the right position or a halt.
- 4g: an order signed with a throwaway key verifies against its public key. A key file that others can read is refused.
- 4j, 4k: every control before, during and after an order, and during a halt; a `kill` that fills only in part; a stop beyond the liquidation price; a position too small for a stop; the database going away; the lowest equity reached.
- On testnet, started by the user: `bot drill` passes, and settles the open points on `transaction_time` and the leverage setting.

## Done when

- Every PR above is merged and CI is green.
- `bot shadow` has run 14 boundaries in a row (7 days) without a manual fix, and `bot compare` shows no decision that differs from paper.
- `bot drill` has passed on testnet, the restart in the middle of an order included.

## Go-live gate

Approving this plan does not open this gate. The user opens it, in words, once all of these hold:

1. Everything under "Done when".
2. The user judges the paper results on Lighter acceptable. This is the open half of the gate before Phase 4 in the roadmap. The other half, the re-validation, is settled in the private repository.
3. The fill cost measured in shadow is well below the break-even found in the private repository.
4. The bot runs on a machine that stays on, in a country that Lighter serves.
5. The user gets a message when the bot halts or stops running (answer 5).
6. The user has set up the sub-account, the restricted key, the deposit and the limits, and the preflight passes.

Then the user starts `bot live --send` with the largest position set just above the market's minimum, for 4 boundaries. If `bot compare` shows nothing unexplained, the user raises the limit.

## Not in Phase 4

A dashboard (Phase 5), limit orders that wait in the book, more than one market or account, WebSocket feeds, and moving money in or out.

## Answers from the user (2026-12-30)

The user approved the plan with the proposed answers.

1. **Host.** Shadow runs on the Mac, and real money waits for the always-on server. Phase 6 then comes before Phase 5.
2. **Length of shadow.** 14 boundaries (7 days).
3. **Same direction twice.** Trade only the difference, instead of paper's close and reopen.
4. **Stop-loss on Lighter for when the bot is dead.** Yes, at the lowest equity. It is not part of the strategy that was validated, and it can close a position that would have recovered.
5. **Alerts.** Without them a halt or a dead process goes unnoticed, and a position can stay open for days. PR 4n, a message to the user's phone when the bot halts or stops running. The channel is chosen then.

The deposit and the limits are set by the user before go-live.
