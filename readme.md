# eSIM Pay

eSIM Pay is a module that Stellar wallets embed so their users can buy travel eSIMs with USDC. The
user picks a country and a plan, approves the payment in the wallet and gets the eSIM install QR
code. It currently runs on Stellar testnet only.

## Deliverables

| Deliverable | What it does | How to see it proven |
| --- | --- | --- |
| D1 Checkout | Pick a country and plan, pay USDC, get the eSIM QR code. A supplier failure is refunded automatically; late, short and wrong-memo payments are sent back. | Buy in the demo wallet and check the order and transactions yourself: [walkthrough](docs/demo-guide.md#d1-checkout). |
| D2 KYC reuse | Plans marked "ID check required" use SEP-10 sign-in and SEP-12. The wallet shares identity details it stores after a consent screen; a form asks only for what is missing. | Buy such a plan without typing anything, and run `make testnet-kyc`: [walkthrough](docs/demo-guide.md#d2-kyc-reuse). |
| D3 Pay as you go | USDC is deposited into a Soroban balance contract, simulated usage is charged on-chain, and unused USDC returns when the plan ends. | Deposit, watch a charge, end the plan and compare the amounts with the transactions on Stellar Expert: [walkthrough](docs/demo-guide.md#d3-pay-as-you-go). |

## Architecture

| Part | Contents |
| --- | --- |
| `backend/` | Go HTTP API with SQLite storage. It watches Horizon for payments, orders the eSIM from the supplier, sends refunds, serves SEP-1, SEP-10 and SEP-12, and charges and closes pay-as-you-go plans. |
| `web/` | The checkout, a custom element `<esim-pay-checkout>` that any wallet page can embed, and a demo wallet called Tern that embeds it. Vite, React and TypeScript. The checkout never holds keys: it asks the wallet to sign. |
| `contracts/` | The balance contract in Rust for Soroban. It holds a deposit, records charges up to that deposit and pays out both sides on close. |

## Quick start

You need Go, Node.js 26, pnpm 10.13.1, Rust with the `wasm32v1-none` target, make, curl and jq.
Versions and checks are in the [demo guide](docs/demo-guide.md#1-prerequisites). From the root of a
clone, on Linux:

```sh
make testnet-setup                    # testnet accounts, keys in backend/.env.testnet
contracts/scripts/deploy-testnet.sh   # your own balance contract; rewrites contracts/deployments/testnet.json
make dev-backend                      # terminal 1, API on :8080
make dev-web                          # terminal 2, then open http://localhost:5173
```

Do not commit the rewritten `testnet.json` unless you mean to.

## Documentation

- [Demo guide](docs/demo-guide.md): step by step through all three deliverables.
- [Development](docs/development.md): API, environment variables, flows, tests and how to embed the checkout.
- [Wallet KYC research](docs/wallet-kyc-research.md): why the demo wallet stores identity details itself.

## Status and limits

- Testnet only.
- The eSIM supplier is a built-in fake behind an interface. QR codes are test data and no real eSIM
  is issued. A real supplier adapter is pending sandbox access.
- KYC is accepted as soon as the seven fields are valid. There is no verification vendor.
- Data usage is simulated.
- The Varial (formerly Freighter) extension path has only been tested with the extension mocked.
- The automatic Stellar CLI download covers Linux x86_64 only.
- Anyone who knows an order id can end that pay-as-you-go plan early. This only returns money to
  the user.
