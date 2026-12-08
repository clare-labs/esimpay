# Contracts

`balance/` is the pay-as-you-go balance contract; its functions are described in
[`docs/development.md`](../docs/development.md#balance-contract). The scripts below run it on
Stellar **testnet** and refuse any other network.

## Run

From the repository root:

```sh
make testnet-setup                          # MERCHANT and USER accounts, backend/.env.testnet
contracts/scripts/deploy-testnet.sh         # build and deploy a new instance
contracts/scripts/demo-testnet.sh           # open, 3 charges, 2 rejected charges, operator close
contracts/scripts/demo-testnet.sh --user-close  # early user close rejected, then close after expiry
```

They need `make`, `curl`, `jq`, the Rust toolchain and the Stellar CLI the root `Makefile`
selects (it is fetched if needed).

- MERCHANT is the contract's operator. The deploy script rewrites `deployments/testnet.json`; commit it only when you mean to replace the shared deployment, otherwise restore it and set `BALANCE_CONTRACT_ID`.
- The demo moves real testnet USDC: USER pays MERCHANT 0.75 USDC per default run and 0.1 USDC per
  `--user-close` run, and needs 5 USDC to open a plan.
- The demo checks balances exactly, so do not run two at once with the same accounts.
- `USDC_ISSUER` overrides the issuer, which is otherwise read from
  `backend/internal/testnet/testnet.go`.
- Secrets are read from `backend/.env.testnet` and passed to the CLI through the environment. The
  CLI gets a temporary config directory, so your identities are neither used nor changed.

## Deployment file

`deployments/testnet.json` holds public data only:

| Field | Meaning |
| --- | --- |
| `network` | Always `testnet`. |
| `contract_id` | The deployed balance contract. |
| `wasm_hash` | SHA-256 of the deployed `balance.wasm`. |
| `operator` | MERCHANT public key. |
| `token_contract_id` | Stellar Asset Contract of Circle's testnet USDC. |
| `deploy_tx_hash` | Transaction that created the contract. |

A testnet reset removes the contract; run `make testnet-setup` and deploy again. On a machine with
different keys, deploy your own instance before running the demo.

## Latest demo run

2026-12-08, run against an earlier deployment (the current one is in `deployments/testnet.json`), contract [`CCSLXGVWKVCF5M5L75JCYFBUCNB3J255PSKJCPTIXP4ASDWL2EDIHIEB`](https://stellar.expert/explorer/testnet/contract/CCSLXGVWKVCF5M5L75JCYFBUCNB3J255PSKJCPTIXP4ASDWL2EDIHIEB).

Operator close

| Step | Transaction |
| --- | --- |
| open | [`cf881451f7f0f51e6e8e61c70abded7d517877e0a5d54d0fa4383869f6f99b0e`](https://stellar.expert/explorer/testnet/tx/cf881451f7f0f51e6e8e61c70abded7d517877e0a5d54d0fa4383869f6f99b0e) |
| charge 1 (100 MB) | [`8f312279b5c16455d0fcc409afa8e3f9591d8606ad234deffc607844afc97396`](https://stellar.expert/explorer/testnet/tx/8f312279b5c16455d0fcc409afa8e3f9591d8606ad234deffc607844afc97396) |
| charge 2 (250 MB) | [`876a01fdb7d3d9e1b0ef9fa6daa134453ecc9edc6b2f12f0596913a6528a9e5b`](https://stellar.expert/explorer/testnet/tx/876a01fdb7d3d9e1b0ef9fa6daa134453ecc9edc6b2f12f0596913a6528a9e5b) |
| charge 3 (400 MB) | [`43b3efc8f8c2cd7f05e66005dc2fa6a7776b3f7ff083e1272aa22c0fbbfeb25c`](https://stellar.expert/explorer/testnet/tx/43b3efc8f8c2cd7f05e66005dc2fa6a7776b3f7ff083e1272aa22c0fbbfeb25c) |
| close (operator) | [`0343680bb1be6b51fd07ba6d2717ddc184682f11cafe59965631417b86622b29`](https://stellar.expert/explorer/testnet/tx/0343680bb1be6b51fd07ba6d2717ddc184682f11cafe59965631417b86622b29) |

User close

| Step | Transaction |
| --- | --- |
| open | [`3930eb58c474f030abffdb3ce19be288f90018f5f8a7336ed01188d754cf954f`](https://stellar.expert/explorer/testnet/tx/3930eb58c474f030abffdb3ce19be288f90018f5f8a7336ed01188d754cf954f) |
| charge 1 (100 MB) | [`08d34c954f49f10a51d7ba92dd88f634857305dfd2e47016b81b3f032f0251f9`](https://stellar.expert/explorer/testnet/tx/08d34c954f49f10a51d7ba92dd88f634857305dfd2e47016b81b3f032f0251f9) |
| close (user) | [`be7c26bcae9ffe9c1523b7e4cece0783aaf56e510406112062c742d3806c3b86`](https://stellar.expert/explorer/testnet/tx/be7c26bcae9ffe9c1523b7e4cece0783aaf56e510406112062c742d3806c3b86) |
