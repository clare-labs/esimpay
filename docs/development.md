# Development

eSIM Pay is testnet only for now. The product brief is in [`readme.md`](../readme.md).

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
| `make unmatched` | Lists incoming payments that confirmed no order, with the reason. |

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
names in `backend/.env.example`). Git ignores the file; never commit it. Running the target again
reuses the keys and only does what is missing, so it also restores the accounts after a testnet
reset. Delete the file to start with new accounts.

## Backend API

JSON over HTTP. Errors are `{"error": "..."}` with status 400 (bad JSON or no `plan_id`), 404
(unknown order), 413 (body over 4 KiB) or 422 (unknown `plan_id`).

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

### Environment

| Variable | Default | |
| --- | --- | --- |
| `PORT` | `8080` | |
| `MERCHANT_SECRET` | from `backend/.env.testnet` | Receives the payments. The server will not start without it. A variable already set in the environment wins over the file, so `MERCHANT_SECRET= make dev-backend` shows the error. |
| `DATABASE_PATH` | `data/esimpay.db` | Relative to `backend/`. SQLite through `modernc.org/sqlite` (pure Go, no C compiler). Git ignores `backend/data/`. Delete the file to start over. |
| `MARKUP_PERCENT` | `15` | Whole percent. |
| `ORDER_TTL_MINUTES` | `15` | |
| `FAKE_SUPPLIER_FAIL_PLANS` | empty | Comma-separated plan ids the fake supplier refuses (a permanent failure), to demonstrate refunds. |

### Payment watcher

The server polls Horizon testnet every 5 seconds for payments to the merchant account. A
payment confirms an order only if the transaction succeeded, it credits the merchant in Circle's
testnet USDC, its text memo is a pending order's memo, the credited amount is at least the
order amount, the ledger closed before `expires_at`, and its transaction hash has paid no other
order. Anything else is logged and stored in the `unmatched_payments` table (`make unmatched`).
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

## Layout

| Path | Contents |
| --- | --- |
| `backend/` | Go HTTP API. Entry points: `cmd/server`, `cmd/testnet-setup`, `cmd/testnet-pay`. Packages in `internal/`: `supplier` (plan catalogue and ordering, a fixed fake until we have supplier credentials), `orders` (pricing, SQLite storage, payment matching rules), `watcher` (follows Horizon), `fulfil` (supplier orders and refunds), `testnet` (shared testnet constants). |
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
  It is a custom element with React inside a shadow root, so host page CSS cannot reach in and its
  styles cannot leak out. It never sees keys: it asks the host wallet to pay. Source: `web/src/checkout/`.
- **The demo wallet** at `/` ("Tern", labelled Testnet demo). It creates a testnet key in the
  browser (kept in `localStorage`), funds it with Friendbot, adds the USDC trustline, buys test USDC
  with test XLM on the testnet DEX, and embeds the checkout. It pays after its own confirmation
  sheet, with the built-in key or with Varial (formerly Freighter) through `@stellar/freighter-api`.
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
| `live` | Creates and funds a wallet, tops up USDC, buys a plan and waits for `paid`. Needs network and the backend on :8080. Prints the order id, payment hash and every host contacted. |
| `mobile-light`, `mobile-dark`, `desktop-light`, `desktop-dark` | The same flow against a mocked API and a mocked Horizon (no network), ending in `fulfilled` (the QR is decoded and compared with the `lpa`), `refunded` and `expired`; plus reload resume, a keyboard-only purchase and the embedding test with hostile host CSS (`web/e2e/fixtures/embed.html`). |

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
