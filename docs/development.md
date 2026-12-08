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
| `make dev-backend` | Runs the API on `PORT` (default 8080). |
| `make dev-web` | Installs web dependencies and runs the Vite dev server. It proxies `/api/*` to `http://localhost:8080/*`. |
| `make testnet-setup` | Prepares the Stellar testnet accounts below. Needs network access. |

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

## Layout

| Path | Contents |
| --- | --- |
| `backend/` | Go HTTP API. Entry points: `cmd/server` (standard library only), `cmd/testnet-setup` (Stellar Go SDK). |
| `web/` | Vite + React + TypeScript app. |
| `contracts/` | Cargo workspace of Soroban contracts. `balance/` is a placeholder. |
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
