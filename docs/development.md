# Development

eSIM Pay is testnet only for now. See [`readme.md`](../readme.md) for the overview and the [demo guide](demo-guide.md) to run it.

## Prerequisites

| Tool | Version | Notes |
| --- | --- | --- |
| Go | 1.27.4 | Any Go 1.21+ with `GOTOOLCHAIN=auto` (the default) downloads it from `backend/go.mod`. |
| Node.js | 26 | |
| pnpm | 10 (`web/package.json` pins 10.13.1) | |
| Rust | stable, tested with 1.98.1 | `rustup target add wasm32v1-none`, plus the `rustfmt` component. |
| Stellar CLI | 30.0.1 | `soroban-sdk` 30 needs CLI 30+. On Linux x86_64, `make check` fetches a checksum-pinned copy into `contracts/target/tools/` if yours is older or missing. |
| make, curl | | |

Linux builds of the Stellar CLI also need the `libdbus-1` and `libudev` runtime libraries.

## Make targets

| Target | What it does |
| --- | --- |
| `make check` | Everything CI runs: Go format, vet and test; web install, lint, typecheck, test and build; contract format, test and wasm build. |
| `make dev-backend` | Runs the API on `PORT` (default 8080), the payment watcher and the fulfilment worker. Needs `make testnet-setup` first. |
| `make dev-web` | Installs web dependencies and runs the Vite dev server. It proxies `/api/*` to `http://localhost:8080/*`. |
| `make testnet-setup` | Prepares the Stellar testnet accounts below. Needs network access. |
| `make testnet-pay ORDER=<id>` | Pays an order of the running API from `USER` and prints the transaction hash. `ARGS="-asset XLM"`, `ARGS="-amount 5.17"` or `ARGS="-memo wrong"` send a wrong payment instead. |
| `make testnet-kyc` | Plays a wallet against the running API: SEP-10 sign-in as `USER`, then SEP-12 KYC with a fixed test identity. See [Identity (KYC)](#identity-kyc). |
| `make unmatched` | Lists incoming payments that confirmed no order, with the reason, the refund state and the refund transaction hash. |

`check-backend`, `check-web` and `check-contracts` run one part of `check`.

## Testnet accounts

`make testnet-setup` prepares two accounts on Stellar testnet and prints their public keys,
balances and explorer links:

| Account | What it gets |
| --- | --- |
| `MERCHANT` | XLM from Friendbot and a USDC trustline. |
| `USER` | XLM from Friendbot, a USDC trustline and at least 100 USDC. |

The USDC is Circle's testnet asset, issuer
`GBBD47IF6LWK7P7MDEVSCWR7DPUWV3NY3DTQEVFL4NAT4AQH3ZLLFLA5`
([Circle's list](https://developers.circle.com/stablecoins/usdc-contract-addresses)).
`USER` buys it with its own XLM on the testnet DEX. If the DEX has no liquidity, send USDC to
`USER` from [Circle's faucet](https://faucet.circle.com) and run the target again.

The secret keys are in `backend/.env.testnet` as `MERCHANT_SECRET` and `USER_SECRET` (variable
names in `backend/.env.example`). The same file gets the server's `SIGNING_SECRET` (the SEP-10
signing key; its account is never created on the network) and `JWT_SECRET` (32 random bytes, hex,
that sign session tokens). Git ignores the file; never commit it. Running the target again
reuses the keys and only does what is missing, so it also restores the accounts after a testnet
reset. Delete the file to start with new accounts.

## Backend API

JSON over HTTP. Errors are `{"error": "..."}` with status 400 (bad JSON or no `plan_id`), 404
(unknown order), 413 (body over 4 KiB) or 422 (unknown `plan_id`). Plans with
`"kyc_required": true` also answer 401 or 403, see [Identity (KYC)](#identity-kyc).

`GET /plans` lists all plans; `?country=JP` keeps one country. Prices are USDC with 7 decimals:
the supplier's wholesale USD price plus `MARKUP_PERCENT`, rounded up to the cent (1 USD = 1 USDC).

```sh
$ curl -s 'localhost:8080/plans?country=JP'
[{"id":"jp-1gb-7d","country":"JP","country_name":"Japan","data_mb":1024,"validity_days":7,"price_usdc":"5.1800000","kyc_required":false}, ...]
```

`POST /orders` fixes the price and returns where and how much to pay. The payment must be a
Stellar payment or path payment of `amount_usdc` or more of the given asset to `pay_to`, with
text memo `memo`, before `expires_at`.

```sh
$ curl -s -X POST localhost:8080/orders -d '{"plan_id":"jp-1gb-7d"}'
{"id":"4ba148b5...","plan_id":"jp-1gb-7d","amount_usdc":"5.1800000","asset_code":"USDC","asset_issuer":"GBBD47IF...","pay_to":"GC6OHTQF...","memo_type":"text","memo":"3m3tbau2pwny2wwa","status":"pending","created_at":"2026-12-08T06:50:29Z","expires_at":"2026-12-08T07:05:29Z"}
```

`GET /orders/{id}` returns the same with one of these `status` values:

| Status | Meaning | Extra fields |
| --- | --- | --- |
| `pending` | Waiting for payment. | |
| `expired` | Not paid before `expires_at`. | |
| `paid` | Payment confirmed; eSIM ordering or refund in progress. | `payment_tx_hash`, `payer` |
| `fulfilled` | The eSIM is ready. | `payment_tx_hash`, `payer`, `esim` |
| `refunded` | The supplier could not deliver; the payment went back to `payer`. | `payment_tx_hash`, `payer`, `refund_tx_hash` |
| `refund_failed` | The refund could not be sent and needs a manual one. | `payment_tx_hash`, `payer`, `refund_error` |

`esim` is `{"supplier_order_id": "...", "iccid": "...", "lpa": "LPA:1$<SM-DP+ address>$<activation code>"}`;
`lpa` is the content of the eSIM install QR code.

```sh
$ curl -s localhost:8080/orders/4ba148b5...
{"id":"4ba148b5...", ..., "status":"fulfilled", ..., "payment_tx_hash":"2b4d32f6...","payer":"GDFOACQ2...","esim":{"supplier_order_id":"FS-C4B9BAD80661","iccid":"89010000555837428390","lpa":"LPA:1$smdp.fake-supplier.test$6D99F3CE..."}}
```

Pay-as-you-go orders have more fields and statuses, see [Pay as you go](#pay-as-you-go).

### Environment

| Variable | Default | |
| --- | --- | --- |
| `PORT` | `8080` | |
| `PUBLIC_URL` | `http://localhost:8080` | Base URL wallets reach the API at. `stellar.toml` points at `<PUBLIC_URL>/auth` and `<PUBLIC_URL>/kyc`; its host (with port) is the SEP-10 home domain and web auth domain. SEP-1 wants `https://` outside local development. Set it when `PORT` changes. |
| `SIGNING_SECRET` | from `backend/.env.testnet` | SEP-10 server signing key. Required. |
| `JWT_SECRET` | from `backend/.env.testnet` | HS256 key for session tokens, at least 32 characters. Required. Changing it signs everybody out. |
| `MERCHANT_SECRET` | from `backend/.env.testnet` | Receives the payments. The server will not start without it. A variable already set in the environment wins over the file, so `MERCHANT_SECRET= make dev-backend` shows the error. |
| `DATABASE_PATH` | `data/esimpay.db` | Relative to `backend/`. SQLite through `modernc.org/sqlite` (pure Go, no C compiler). Git ignores `backend/data/`. Delete the file to start over. |
| `MARKUP_PERCENT` | `15` | Whole percent. |
| `ORDER_TTL_MINUTES` | `15` | |
| `MIN_REFUND_USDC` | `0.10` | Unmatched USDC payments below this are kept, not refunded, so dust cannot drain the merchant's fees. Up to 7 decimals, above 0. |
| `FAKE_SUPPLIER_FAIL_PLANS` | empty | Comma-separated plan ids the fake supplier refuses (a permanent failure), to demonstrate refunds. |
| `BALANCE_CONTRACT_ID` | `contract_id` of `contracts/deployments/testnet.json` | The [balance contract](#balance-contract) holding pay-as-you-go deposits. Its operator must be the merchant account. |
| `SOROBAN_RPC_URL` | `https://soroban-testnet.stellar.org` | Stellar RPC used to read and simulate contract calls. Must be on testnet. |
| `USAGE_SIM_INTERVAL_SECONDS` | `20` | How often each active pay-as-you-go plan reports simulated usage. At least 1. |
| `USAGE_SIM_MB` | `25` | MB per simulated usage report. At least 1. |
| `PAYG_VALIDITY_SECONDS` | `0` | When above 0, new pay-as-you-go plans end this many seconds after the order instead of after the plan's days, to watch expiry. |

### Payment watcher

The server polls Horizon testnet every 5 seconds for payments to the merchant account. A
payment confirms an order only if the transaction succeeded, it credits the merchant in Circle's
testnet USDC, its text memo is a pending order's memo, the credited amount is at least the
order amount, the ledger closed before `expires_at`, and its transaction hash has paid no other
order. Anything else is logged and stored in the `unmatched_payments` table (`make unmatched`)
and, where the rules below allow, refunded.
The paging cursor is stored with each processed payment, so a restart resumes where it stopped;
on a fresh database the watcher starts after the merchant's latest payment.

### Fulfilment and refunds

Every 3 seconds the server takes each `paid` order and places the supplier order, with the
order id as the supplier's idempotency reference, so a crash or restart never places a second
one. It stores the supplier order id, ICCID and LPA string and the order becomes `fulfilled`.
A temporary supplier error is retried after 1 and 2 seconds; a third failure, or any permanent
one, starts a refund.

The refund pays the USDC amount actually credited by the customer's payment (overpayment
included) from the merchant account back to `payer`, with text memo `refund:<order memo>`. The
signed transaction and its hash are stored before it is submitted; it is valid for 120 seconds.
After a crash the worker looks the hash up on Horizon: applied means `refunded`; not applied
and still valid means the same transaction is submitted again; only once Horizon has closed a
ledger after its time bound is a new one built. A refund transaction that fails on the ledger
(for example `op_no_trust` when the payer removed the USDC trustline), or three that expire
unapplied, end in `refund_failed` with the reason in `refund_error` and the log. The worker does
not retry it; refund by hand.

### Refunds of unmatched payments

A payment that confirms no order (late, short, wrong or missing memo, or a second payment for an
order that is already paid) goes back the same way, through the same code: the full credited
amount to the sender, with text memo `refund:` plus the first 21 characters of the payment's
transaction hash. The order it named is not touched. Order refunds and these take turns in the
one worker loop, and no new refund transaction is built while another may still be applied, so
two never share the merchant's sequence number.

The refund state is stored on the `unmatched_payments` row and printed by `make unmatched`
(`refund=`, `refund_tx=`, `refund_reason=`); there is no API for it. States: `refunding`,
`refunded`, `refund_failed` (with the reason) and `not_refunded`, for payments that are never
sent back:

| `refund_reason` | Payment |
| --- | --- |
| `transaction failed` | Its transaction failed. |
| `asset is not testnet USDC` | Native XLM, or any asset other than Circle's testnet USDC, including another issuer's `USDC`. |
| `sent by the merchant account` | From the merchant itself. Payments from the merchant to others are not recorded at all, so the refunds we send are never seen as incoming. |
| `memo marks it as a refund; refunding it could loop` | Text memo starting with `refund:`, such as one of our refunds sent back, or another shop's refund. |
| `amount below MIN_REFUND_USDC` | Credited less than `MIN_REFUND_USDC`. |
| `recorded before automatic refunds` | Stored by a server version without this feature. Opening such a database marks existing rows this way; they are never refunded automatically. Refund them by hand if needed. |

A refund that cannot reach the sender (for example no USDC trustline) fails on the ledger and
ends in `refund_failed`; nothing comes back, so it cannot loop.

### Paying an order locally

```sh
make testnet-setup                 # once
make dev-backend                   # terminal 1
curl -s -X POST localhost:8080/orders -d '{"plan_id":"jp-1gb-7d"}'   # terminal 2: note the id
make testnet-pay ORDER=<id>        # prints the transaction hash
curl -s localhost:8080/orders/<id> # "paid", then "fulfilled", within about 15 seconds
```

To see a refund, start the server with a plan the fake supplier refuses and pay an order for it:

```sh
FAKE_SUPPLIER_FAIL_PLANS=kr-3gb-10d make dev-backend
curl -s -X POST localhost:8080/orders -d '{"plan_id":"kr-3gb-10d"}'
make testnet-pay ORDER=<id>        # or ARGS="-amount 10.19" to overpay; all of it comes back
curl -s localhost:8080/orders/<id> # "refunded" with refund_tx_hash within about 20 seconds
```

To see unmatched payments refunded, send wrong payments for an order and list them:

```sh
make dev-backend
curl -s -X POST localhost:8080/orders -d '{"plan_id":"jp-1gb-7d"}'
make testnet-pay ORDER=<id> ARGS="-amount 5.17"       # short: refunded, order stays pending
make testnet-pay ORDER=<id> ARGS="-memo wrong"        # wrong memo: refunded
make testnet-pay ORDER=<id> ARGS="-amount 0.05"       # dust: not_refunded
make testnet-pay ORDER=<id> ARGS="-asset XLM -amount 1" # XLM: not_refunded
make unmatched                                         # refund=refunded refund_tx=<hash> within about 15 seconds
```

`ORDER_TTL_MINUTES=1 make dev-backend` and paying after a minute shows a late payment refunded;
paying a `fulfilled` order a second time shows a double payment refunded.

### Pay as you go

Plans with `"payg": true` have no data allowance: the person deposits USDC into the
[balance contract](#balance-contract), eSIM Pay charges each usage report against it, and the
unused rest goes back when the plan ends. The fake supplier's eSIMs carry no traffic, so usage is
simulated (`usage_simulated` is always `true`). Testnet only.

At start the server reads the contract from `BALANCE_CONTRACT_ID` (or the deployment file) and
checks over `SOROBAN_RPC_URL` that the RPC is on testnet and that the contract's operator is the
merchant account. If any of that fails it logs one line starting `pay-as-you-go plans hidden:` and
runs without them: `GET /plans` omits them and `POST /orders` answers 422 for them. Fixed plans are
unaffected either way.

`GET /plans` lists them with `price_usdc` equal to the deposit, plus `payg`, `price_per_mb_usdc`
(wholesale price per MB plus `MARKUP_PERCENT`, rounded up to the stroop) and `deposit_usdc`.
Fixed plans have none of the three.

```sh
$ curl -s 'localhost:8080/plans?country=TH'
[..., {"id":"th-payg-15d","country":"TH","country_name":"Thailand","data_mb":0,"validity_days":15,"price_usdc":"5.0000000","kyc_required":false,"payg":true,"price_per_mb_usdc":"0.0028750","deposit_usdc":"5.0000000"}]
```

`POST /orders` for one needs `account`, the `G...` account that will deposit (400 otherwise). The
order then has a `payg` object: the wallet calls the contract's `open(user=account, plan_id=plan_key,
deposit, price_per_mb, expires_at)` with exactly these values, in stroops and Unix seconds, before
the order's `expires_at`. Do not send a classic payment to `pay_to`/`memo` for these orders: it
matches nothing and is refunded like any [unmatched payment](#refunds-of-unmatched-payments).

| `payg` field | |
| --- | --- |
| `contract_id`, `token_contract_id`, `network_passphrase` | The balance contract, its USDC Stellar Asset Contract and the testnet passphrase. |
| `plan_key` | 64 hex characters, the contract's `plan_id` (`BytesN<32>`). |
| `account`, `deposit`, `price_per_mb`, `expires_at` | The terms the `open` call must carry. `expires_at` is when the plan ends. |
| `usage_simulated` | `true`: usage reports are simulated. |
| `mb_used`, `charged`, `remaining` | Totals of the charges confirmed so far. |
| `charges` | `[{"report_id", "mb", "amount", "tx_hash", "at"}]`, confirmed charges, oldest first. |
| `open_tx_hash` | The `open` transaction, once found (also in `payment_tx_hash`). |
| `close_tx_hash`, `refunded`, `close_reason` | Once closed: the close transaction, what it returned to `account` and why (`expired`, `ended by user`, `deposit used up`, `supplier failed`, or `deposit rejected: <why>`). `charged` is then read from the close transaction. |

| Status | Meaning |
| --- | --- |
| `pending`, `expired` | As for fixed plans: no deposit yet, or none before `expires_at`. |
| `paid` | Deposit confirmed; ordering the eSIM. |
| `active` | The eSIM is ready (`esim`) and usage is charged. |
| `closing` | Ending: the worker is closing the plan on the contract. |
| `closed` | Ended; `refunded` went back to `account` and `charged` to the merchant. |
| `refunded` | The plan never started: the supplier failed or the deposit did not match, and the whole deposit went back. |

`POST /orders/{id}/close` ends an `active` plan early: 202 with the order, now `closing`. On a
`closing` or `closed` order it changes nothing and answers 200; on a pay-as-you-go order not yet
active it answers 409; on a fixed order, 404.

The flow, all in the fulfilment worker:

1. **Deposit.** Every 3 seconds the worker reads `plan(plan_key)` over RPC for each pending order
   (and for an hour after it expired). It never trusts a hash from the browser. A plan opened by
   `account` with exactly the order's deposit, price and expiry, in a transaction before the order
   expired, confirms it: `paid`, with the open transaction's hash. Any other plan under that key is
   closed at once, which returns the whole deposit: `refunded` with `deposit rejected: <why>`.
2. **eSIM.** Ordered like a fixed plan. On success the order is `active`; on a supplier failure the
   plan is closed with nothing charged and the order is `refunded`.
3. **Usage.** Every `USAGE_SIM_INTERVAL_SECONDS` an active plan gets a report of `USAGE_SIM_MB`,
   stored in `usage_reports` before it is charged with `charge(plan_key, report_id, mb, amount)`,
   `amount = mb * price_per_mb`, capped at what is left of the deposit. Report ids count up from 1,
   so the contract rejects a report charged twice (`StaleReport`); the worker treats that as done.
   No report is made in the last 30 seconds before `expires_at`.
4. **Close.** At `expires_at`, when the deposit is used up, or after `POST /orders/{id}/close`, the
   worker calls `close(plan_key, operator)`. The contract pays the charged total to the merchant and
   the rest to `account`; the worker reads both amounts from the transaction's `closed` event.

Every contract call is a merchant transaction like a refund: one at a time through the same worker
loop, signed and stored before it is submitted, and looked up after a crash before anything new is
built, so a restart never charges a report twice or closes twice. Fixed orders and unmatched
refunds take turns with them.

Locally, with `make testnet-setup` done:

```sh
contracts/scripts/deploy-testnet.sh                # your own contract, operated by your MERCHANT; writes contracts/deployments/testnet.json
USAGE_SIM_INTERVAL_SECONDS=10 make dev-backend     # logs "pay-as-you-go plans on balance contract C..."
make dev-web                                       # buy a Pay as you go plan in the demo wallet
```

Do not commit the `testnet.json` the script writes; or set `BALANCE_CONTRACT_ID` to your contract
instead. To open a plan without the browser, as `USER` with the Stellar CLI (the key is `USER_SECRET`
in `backend/.env.testnet`):

```sh
curl -s -X POST localhost:8080/orders -d '{"plan_id":"th-payg-15d","account":"<USER address>"}'
STELLAR_ACCOUNT=<USER secret> stellar contract invoke --network testnet --send=yes --id <contract_id> -- open \
  --user <account> --plan_id <plan_key> --deposit 50000000 --price_per_mb 28750 --expires_at <expires_at in Unix seconds>
curl -s -X POST localhost:8080/orders/<id>/close   # end early; GET /orders/<id> shows closing, then closed
```

`FAKE_SUPPLIER_FAIL_PLANS=th-payg-15d` shows the supplier-failure return; `PAYG_VALIDITY_SECONDS=180`
shows expiry within minutes; a different `--deposit` shows a rejected deposit.

### Identity (KYC)

Some plans (`"kyc_required": true` in `GET /plans`) need an identity check before they can be
ordered. A wallet does it with the Stellar standards, so any SEP-10/SEP-12 client works:

| Endpoint | Standard | |
| --- | --- | --- |
| `GET /.well-known/stellar.toml` | [SEP-1](https://github.com/stellar/stellar-protocol/blob/master/ecosystem/sep-0001.md) | `NETWORK_PASSPHRASE` (testnet), `SIGNING_KEY`, `WEB_AUTH_ENDPOINT`, `KYC_SERVER`. `text/plain`. |
| `GET /auth?account=G...` | [SEP-10](https://github.com/stellar/stellar-protocol/blob/master/ecosystem/sep-0010.md) | Challenge transaction signed by `SIGNING_KEY`, valid 15 minutes. Classic `G...` accounts only: muxed (`M...`) and contract (`C...`) accounts and `memo` get 400. |
| `POST /auth` | SEP-10 | Signed challenge as JSON `{"transaction": "..."}` or form `transaction=...`; returns `{"token": "<JWT>"}`. |
| `GET /kyc/customer` | [SEP-12](https://github.com/stellar/stellar-protocol/blob/master/ecosystem/sep-0012.md) | `status` and the `fields` still needed (`NEEDS_INFO`) or `provided_fields` (`ACCEPTED`). |
| `PUT /kyc/customer` | SEP-12 | SEP-9 fields as JSON, `application/x-www-form-urlencoded` or `multipart/form-data`; returns `{"id": "..."}` with 202. |
| `DELETE /kyc/customer/{account}` | SEP-12 | Deletes all stored identity data of the caller; `{account}` must be the token's account. |

SEP-10 verification uses the Go SDK's `txnbuild.ReadChallengeTx` and
`VerifyChallengeTxThreshold`/`VerifyChallengeTxSigners`: the server signature, time bounds,
home domain and web auth domain are checked; an account on the network must sign with signers
meeting its medium threshold, one that does not exist with its master key only. Each challenge
gets one token. The token is an HS256 JWT with `iss` `<PUBLIC_URL>/auth`, `sub` the `G...`
account, `iat` and `exp` one hour later. Signers come from Horizon testnet.

The KYC endpoints need `Authorization: Bearer <token>` (401 without a valid one). The customer is
always the token's account: an `account` parameter that differs gets 403, an `id` of somebody
else 404. Required SEP-9 fields:

| Field | Rule |
| --- | --- |
| `first_name`, `last_name` | 1 to 100 characters |
| `birth_date` | `YYYY-MM-DD`, not in the future, at least 18 years ago |
| `email_address` | a plain address like `name@example.com`, at most 254 characters |
| `address_country_code` | ISO 3166-1 alpha-3 in capitals, like `VNM` (format only, not checked against the code list) |
| `id_type` | `passport`, `drivers_license` or `id_card` |
| `id_number` | 1 to 64 letters, digits, spaces or hyphens |

A bad value, a field not in this list, a document field such as `photo_id_front` or any file
upload gets 400 `{"error": "..."}` and nothing of that request is stored. Bodies over 16 KiB get
413. Partial submissions are kept and later ones merge into them. Phase 1 has no
identity-verification vendor: the status becomes `ACCEPTED` as soon as all seven fields are
stored and valid; nothing checks that the identity is real. Use test identities only. The data
is in the `kyc_customers` table; field values are never logged.

`POST /orders` for a `kyc_required` plan needs the token too: without a valid one it answers 401;
if the account's status is not `ACCEPTED` it answers 403 and creates no order:

```json
{"code":"kyc_required","error":"this plan needs an accepted identity: complete SEP-12 KYC at KYC_SERVER from /.well-known/stellar.toml"}
```

The order stores the account (column `kyc_account`). Plans without the flag ignore the header.
Browsers may call `/auth`, `/kyc/*` and `stellar.toml` from any origin
(`Access-Control-Allow-Origin: *`, no credentials); other routes have no CORS headers.

Locally, with the server running:

```sh
make testnet-kyc                    # NEEDS_INFO with seven fields, then ACCEPTED
make testnet-kyc ARGS=-partial      # sends three fields: NEEDS_INFO with the four missing
make testnet-kyc ARGS=-delete       # deletes USER's identity
TOKEN=$(cd backend && go run ./cmd/testnet-kyc -print-token | sed -n 's/^token: //p')
curl -s -X POST localhost:8080/orders -H "Authorization: Bearer $TOKEN" -d '{"plan_id":"jp-20gb-30d"}'
make testnet-pay ORDER=<id>
```

Each `make testnet-kyc` run first deletes `USER`'s stored identity, so it always starts from
`NEEDS_INFO`. It reads `PUBLIC_URL` like the server does.

## Layout

| Path | Contents |
| --- | --- |
| `backend/` | Go HTTP API. Entry points: `cmd/server`, `cmd/testnet-setup`, `cmd/testnet-pay`, `cmd/testnet-kyc`. Packages in `internal/`: `supplier` (plan catalogue and ordering, a fixed fake until we have supplier credentials), `orders` (pricing, SQLite storage, payment matching rules), `watcher` (follows Horizon), `fulfil` (supplier orders, refunds and pay-as-you-go contract calls), `balance` (balance contract calls over Stellar RPC), `auth` (SEP-10 and session tokens), `kyc` (SEP-12 customers), `testnet` (shared testnet constants). |
| `web/` | Vite + React + TypeScript app. |
| `contracts/` | Cargo workspace of Soroban contracts: `balance/`, see [Balance contract](#balance-contract). |
| `.github/workflows/` | CI. |
| `docs/` | Developer documentation. |

## TypeScript 7 and linting

`tsc` is TypeScript 7. `typescript-eslint` does not support it yet, so `web/.pnpmfile.cjs` gives only
the lint packages TypeScript 6. Remove that file once `typescript-eslint` accepts TypeScript 7.

## Contract test snapshots

`cargo test` writes `test_snapshots/` next to each contract. They are ignored by git for now.

## Balance contract

`contracts/balance` holds pay-as-you-go deposits. Amounts are in the token's smallest unit (USDC: 7 decimals).

| Function | Auth | What it does |
| --- | --- | --- |
| `__constructor(operator, token)` | | Stores the operator and the USDC Stellar Asset Contract. Neither can change; there is no upgrade. |
| `open(user, plan_id, deposit, price_per_mb, expires_at)` | `user` | Moves `deposit` from the user into the contract. The user's signature fixes the price. |
| `charge(plan_id, report_id, mb, amount)` | operator | Adds `amount` to the plan's charged total. `report_id` must be above the last one (ids start at 1), `amount <= mb * price_per_mb`, total `<= deposit`, before `expires_at`. Moves no tokens. |
| `close(plan_id, caller)` | `caller` | Operator any time, the plan's user from `expires_at` on. Pays the charged total to the operator and the rest to the user, once. |
| `plan(plan_id)` | | Returns the stored `Plan`. |

Each rejection is a distinct `Error` variant. `open`, `charge` and `close` publish `Opened`, `Charged` and `Closed` events.

## Web

`web/` holds two things:

- **The checkout module**, `<esim-pay-checkout>`: country, plan, review, payment and the eSIM
  result (QR code, activation details, install steps), or a refunded, refund failed or expired state.
  Pay-as-you-go plans add a deposit, a live usage view and ending the plan (see
  [Pay as you go in the checkout](#pay-as-you-go-in-the-checkout)).
  It is a custom element with React inside a shadow root, so host page CSS cannot reach in and its
  styles cannot leak out. It never sees keys: it asks the host wallet to pay. Source: `web/src/checkout/`.
- **The demo wallet** at `/` ("Tern", labelled Testnet demo). It creates a testnet key in the
  browser (kept in `localStorage`), funds it with Friendbot, adds the USDC trustline, buys test USDC
  with test XLM on the testnet DEX, and embeds the checkout. It pays after its own confirmation
  sheet, with the built-in key or with Varial (formerly Freighter) through `@stellar/freighter-api`.
  It also holds an optional test identity (see [Identity checks](#identity-checks-in-the-checkout)).
  Source: `web/src/App.tsx`, `web/src/wallet/`.

Both are testnet only: the Horizon URL, network passphrase and Circle's testnet USDC issuer are
constants in `web/src/wallet/stellar.ts`, and the wallet refuses to sign for any other network.

### Running

```sh
make testnet-setup && make dev-backend   # terminal 1, see above
make dev-web                             # terminal 2, then open http://localhost:5173
```

`pnpm build` (part of `make check`) writes the demo app to `web/dist/` and the standalone module
to `web/dist/esim-pay-checkout.js` (one classic script with React bundled in).

### Tests

`make check` runs the Vitest component tests. `make e2e` runs Playwright in headless Chromium; it
is not part of `make check` because one test uses the real testnet:

| Project | What it does |
| --- | --- |
| `live` | Creates and funds a wallet, tops up USDC, buys a plan and waits for `paid` (and checks that it made no `/auth` or `/kyc` request). `kyc-live.spec.ts` buys the ID-check plan `kr-10gb-30d` three ways: (a) identity saved in the wallet, nothing typed; (b) no identity, the form; (c) a partial identity, only the missing fields asked. Each checks the order (plan, `paid` or later, Horizon), signs in itself to read `ACCEPTED`, and that identity values went only to `KYC_SERVER` and the token reached no storage or console line. Needs network and the backend on :8080. Prints the order id, payment hash and every host contacted. |
| `live` (pay as you go) | `payg-live.spec.ts`: a fresh wallet deposits 5 USDC for `th-payg-15d`, waits for two charges, ends the plan and waits for `closed`; checks every transaction on Horizon, that `refunded` is the deposit minus the charges and that the wallet's USDC fell by exactly the charges. Prints the order id and every hash. Skipped, with the reason, when the backend lists no pay-as-you-go plans. |
| `mobile-light`, `mobile-dark`, `desktop-light`, `desktop-dark` | The same flow against a mocked API and a mocked Horizon (no network), ending in `fulfilled` (the QR is decoded and compared with the `lpa`), `refunded` and `expired`; plus reload resume, a keyboard-only purchase and the embedding test with hostile host CSS (`web/e2e/fixtures/embed.html`). `kyc-mocked.spec.ts` covers the identity states against mocked SEP-1/10/12 endpoints (real challenges signed by a throwaway key): empty and filled identity, sign-in and consent sheets, shared confirmation, the form and a field error, declining, a cancelled sign-in, an expired token, a reload, a keyboard-only form run, and the wallet refusing a payment passed as a challenge. `payg-mocked.spec.ts` covers pay as you go against a mocked API, Horizon and Stellar RPC: the plan list, the deposit sheet, the active usage view, the end-plan confirmation and the closed state, a reload, and the wallet refusing a simulated deposit that moves more than it shows. |

Each main state is screenshotted at 390x844 and 1280x800 in light and dark into
`web/e2e-screenshots/<project>/` (git ignores it) and scanned with axe; serious or critical
violations fail the run. `cd web && pnpm e2e --project mobile-light` runs one project.

### Embedding the checkout in a wallet

```html
<script src="https://your-cdn.example/esim-pay-checkout.js"></script>
<esim-pay-checkout api-base="https://api.esimpay.example" theme="auto" accent="#0b6e66"></esim-pay-checkout>
<script>
  document.querySelector('esim-pay-checkout').pay = async (request) => {
    // request: { destination, amount, assetCode, assetIssuer, memo, network: "testnet" }
    // Show it to the person, then build, sign and submit a Stellar payment of `amount`
    // `assetCode`:`assetIssuer` to `destination` with text memo `memo`.
    return transactionHash // 64 hex characters, once Horizon accepted the transaction
  }
</script>
```

| Attribute / property | |
| --- | --- |
| `api-base` / `apiBase` | Base URL of the eSIM Pay API. The backend sends no CORS headers yet, so serve it from the wallet's origin or a proxy (the demo uses Vite's `/api` proxy). |
| `pay` (property only) | The pay function above. Without it the module shows plans but cannot pay. |
| `theme` | `light`, `dark` or `auto` (default, follows the system). |
| `accent` | A hex colour. It is darkened or lightened as needed so text on it keeps AA contrast in both themes. |

The pay function contract:

- Resolve with the transaction hash only after the transaction was submitted. The module then polls
  `GET /orders/{id}` until the order is fulfilled, refunded, refund failed or expired.
- Reject (throw) if the person declines or anything fails; the error `message` is shown as the
  reason and the person can try again while the order is open. Use a short sentence.
- Refuse requests whose `network` is not one you sign for.

The module keeps the open order id (and the transaction hash once paid) in `localStorage` under
`esim-pay-checkout:order:<api-base>`, so a reload resumes the order instead of offering a second
payment. After `expires_at` it stops offering payment. The font, Instrument Sans (SIL OFL, licence
in `web/src/fonts/`), is bundled; the module loads nothing from third parties.

### Identity checks in the checkout

Plans with `kyc_required` need an identity check (see [Identity (KYC)](#identity-kyc)). The
module does it with the host wallet over SEP-10 and SEP-12 and never holds keys or stores identity
data. The host adds two functions and the account next to `pay`:

```js
const checkout = document.querySelector('esim-pay-checkout')
checkout.account = 'G...' // the Stellar account the wallet signs in with
checkout.signChallenge = async ({ transaction, networkPassphrase, serverSigningKey, homeDomain }) => {
  // Check it is a SEP-10 challenge, for example with the SDK:
  //   WebAuth.readChallengeTx(transaction, serverSigningKey, networkPassphrase, homeDomain, homeDomain)
  // and that its client account is yours. Refuse anything else. Ask the person, then sign it.
  return signedTransactionXdr
}
checkout.shareKyc = async ({ requested, recipient }) => {
  // requested: [{ name: 'first_name', description: 'Given or first name' }, ...] (SEP-9 names)
  // recipient: the KYC_SERVER URL the values will be sent to
  // Ask the person; return the stored values you have for the requested names, or null.
  return { first_name: 'Test', last_name: 'Traveller' }
}
```

| Property / attribute | |
| --- | --- |
| `account` | The `G...` account for `GET /auth?account=`. |
| `signChallenge` (property only) | Signs a SEP-10 challenge. `serverSigningKey` is the toml's `SIGNING_KEY`; `homeDomain` is the host (with port) of its `WEB_AUTH_ENDPOINT`, used as both home domain and web auth domain; `networkPassphrase` is testnet. Before signing, the wallet must check that the transaction is a valid challenge: signed by `serverSigningKey`, sequence number 0, only `manageData` operations, `<homeDomain> auth` as the first key, valid time bounds, for its own account, on testnet. A payment dressed up as a challenge must be refused. Reject (throw) when the person declines; the message is shown. |
| `shareKyc` (property only) | Optional. Resolves with a map of SEP-9 name to value for the requested fields the wallet stores and the person agreed to share (some or all), or `null` when they decline or nothing is stored. Other names and empty values are ignored. |

Without `signChallenge` and `account`, ID-check plans stay blocked with the explanation, as before.
With `signChallenge` only, the module always asks with its own form.

The flow after the person picks an ID-check plan (step indicator: Destination, Plan, Identity,
Payment, eSIM): the module reads `stellar.toml` from `api-base`, gets a challenge, has the wallet
sign it and gets a token, then reads `GET /kyc/customer`. `ACCEPTED` goes straight to review. On
`NEEDS_INFO` it calls `shareKyc` with the missing fields and sends what comes back with `PUT
/kyc/customer`; if that makes the status `ACCEPTED` it says which details the wallet shared (names,
not values). Anything still missing (nothing stored, only some, or declined) gets a form built from
the server's field list, with client checks matching the server's rules and server errors shown on
their field. Then `POST /orders` with the token and the payment as before. The token lives in memory
only: a `401` signs in again once without an error, a reload returns to the identity step (only the
plan id is kept, in `sessionStorage`), where the person signs in again. Identity values go only to the toml's
`KYC_SERVER` and are never logged. Plans without the flag never sign in.

The demo wallet implements both: `signChallenge` checks the challenge with
`web/src/wallet/sep10.ts` (`WebAuth.readChallengeTx` plus the account and network) before it shows
a sign-in sheet, then signs with the built-in key or through Varial. Its **Identity** panel stores a
test identity (the seven fields, all optional) in `localStorage` under `esim-demo-wallet:identity`,
next to the test key, masked until revealed, with edit, delete and "Fill with sample test
identity". `shareKyc` shows a consent sheet naming where the details go and each field with its
value; Share returns only the requested fields it has, Decline returns `null`. Three paths to try:

1. **Stored identity:** fill the sample identity, pick South Korea, 10 GB: sign in, share, done; you
   type nothing.
2. **No identity:** use a fresh wallet (deleting the identity is not enough once the account has passed the check, because the server remembers it): after sign-in the checkout shows the form for
   all seven fields.
3. **Partial identity:** save only some fields with Edit: the consent sheet lists those and names the
   rest, and the form asks only for the missing ones.

Use test data only; nothing checks that an identity is real.

### Pay as you go in the checkout

The host adds `account` (as for ID checks) and a `deposit` function. Without both, pay-as-you-go
plans are listed but disabled, with a note that the wallet cannot make contract deposits.

```js
checkout.deposit = async ({ contractId, planKey, deposit, pricePerMb, expiresAt, tokenContractId, account, network }) => {
  // deposit, pricePerMb: USDC strings with up to 7 decimals; expiresAt: ISO 8601; planKey: 64 hex; network: "testnet"
  // Build open(account, planKey, deposit, pricePerMb, expiresAt) on contractId, simulate it, show the
  // terms, sign and submit. Refuse if the simulated call is anything else.
  return transactionHash
}
```

Resolve after submitting; reject with a short sentence when the person declines or anything fails.
The module does not trust the hash: it polls `GET /orders/{id}`, which only turns `paid` once the
backend has read the plan from the contract. Step indicator: Destination, Plan, Deposit, eSIM. After
the deposit it shows the QR code, a usage view labelled "Simulated usage" with the charges and their
Stellar Expert links, "End plan and get the rest back" with a confirmation, and the closed state
with what was charged and returned. A reload resumes any of them.

The demo wallet's `deposit` (`prepareDeposit` and `sendDeposit` in `web/src/wallet/stellar.ts`)
checks the request (testnet, its own account, sane amounts, future expiry), simulates the call over
Stellar RPC and refuses to sign unless the assembled transaction is a single `open` on `contractId`
with exactly the shown arguments, its authorisation covers only that call and one token `transfer`
of `deposit` from the account to the contract, and the fee is at most 1 XLM. Only then does it show
a sheet with the deposit, the price per MB, the most that can be charged (the whole deposit), that
unused USDC returns, the end date, the contract address and the fee. It checks the signed
transaction again before submitting.
