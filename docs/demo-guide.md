# Demo guide

Run eSIM Pay on Stellar testnet from a fresh clone on Linux and try its three deliverables:

1. [Checkout](#d1-checkout) with refunds.
2. [KYC reuse](#d2-kyc-reuse) for plans that need an ID check.
3. [Pay as you go](#d3-pay-as-you-go) with a balance contract.

Everything uses test funds. You need network access. The API, its variables and the flows behind
each step are described in [development.md](development.md).

## 1. Prerequisites

| Tool | Version | Check it with (from the repository root) |
| --- | --- | --- |
| Go | 1.27.4. Any Go 1.21 or newer downloads it by itself. | `(cd backend && go version)` |
| Node.js | 26 | `node --version` |
| pnpm | 10.13.1 | `(cd web && pnpm --version)` |
| Rust, installed with rustup | stable, tested with 1.98.1 | `rustc --version` |
| Rust target `wasm32v1-none` | | `rustup target list --installed` |
| Stellar CLI | 30.0.1. Nothing to install on Linux x86_64, see below. | `stellar --version` |
| git, make, curl, jq, and a C linker (`cc`) | | `git --version && make --version && curl --version && jq --version && cc --version` |

If pnpm or the Rust target is missing:

```sh
npm install -g pnpm@10.13.1
rustup target add wasm32v1-none
```

On Linux x86_64, if `stellar` is missing or older than 30, the scripts here download Stellar CLI
30.0.1, check its checksum and keep it in `contracts/target/tools/`. Your own installation is not
changed. On other machines install Stellar CLI 30.0.1 or newer yourself. The CLI needs the
`libdbus-1` and `libudev` libraries.

Ports 8080 (backend) and 5173 (web) must be free.

Clone the repository and stay in its root. Every command below runs from there.

```sh
git clone <repository-url> esimpay
cd esimpay
```

## 2. Create the testnet accounts

```sh
make testnet-setup
```

This creates two testnet accounts, `MERCHANT` (receives payments) and `USER` (pays in the
command-line steps), and prints their public keys, balances and explorer links. `USER` ends up with
100 USDC. The secret keys go to `backend/.env.testnet`, which git ignores. Running the command
again keeps the same accounts.

## 3. Deploy your own balance contract

Pay-as-you-go deposits live in a Soroban contract. The contract has one operator, which must be
your `MERCHANT` account. The deployment recorded in the repository belongs to another merchant
account, so deploy your own:

```sh
contracts/scripts/deploy-testnet.sh
```

It builds the contract (a few minutes the first time) and prints the new `contract_id` with
Stellar Expert links to the contract and the deploy transaction.

Without this step the backend still starts, but it logs one line like this and offers no
pay-as-you-go plans:

```text
pay-as-you-go plans hidden: balance contract "C..." (from ../contracts/deployments/testnet.json): its operator is G..., not the merchant account G...; deploy your own with contracts/scripts/deploy-testnet.sh
```

The script overwrites `contracts/deployments/testnet.json`, and the backend reads the contract id
from that file, so `git status` now shows it as modified. Do not commit it unless you mean to
replace the repository's deployment with yours.

If you prefer a clean working tree, keep the id in `BALANCE_CONTRACT_ID` instead (the backend uses
it before the file) and restore the file. The variable must be set in the terminal that starts the
backend:

```sh
export BALANCE_CONTRACT_ID=$(jq -r .contract_id contracts/deployments/testnet.json)
git checkout contracts/deployments/testnet.json
```

## 4. Start the backend and the web app

Terminal 1, the backend:

```sh
FAKE_SUPPLIER_FAIL_PLANS=kr-3gb-10d USAGE_SIM_INTERVAL_SECONDS=10 make dev-backend
```

- `FAKE_SUPPLIER_FAIL_PLANS=kr-3gb-10d` makes the fake supplier refuse the South Korea 3 GB plan,
  to show an automatic refund.
- `USAGE_SIM_INTERVAL_SECONDS=10` reports simulated usage every 10 seconds instead of every 20.

Wait for `listening on :8080`. Near the start of the log you should also see
`pay-as-you-go plans on balance contract C...` and `fake supplier fails orders for plans kr-3gb-10d`.
Leave this terminal open: it logs the id of every paid order.

Terminal 2, the web app:

```sh
make dev-web
```

It installs the web dependencies and prints `Local: http://localhost:5173/`.

Open <http://localhost:5173> in a browser. This is **Tern**, a demo wallet that embeds the eSIM Pay
checkout under **Buy eSIM**. Use a terminal 3 for the commands in the walkthroughs.

## 5. Set up the demo wallet

1. Click **Create test wallet**. The button shows each step; after a short while the panel is
   titled **Test wallet** and shows 0.00 USDC.
2. Click **Add 10 test USDC**. The balance becomes 10.00 USDC.

The key is a testnet key kept in this browser. Click **Add 10 test USDC** again whenever the wallet
is short of the price of a plan.

## D1. Checkout

### Buy a plan

1. Under **Where are you travelling?** click **Japan**, then the **1 GB**, 7 days plan.
2. On **Review your eSIM** click **Pay 5.18 USDC**.
3. The wallet opens **Confirm payment** with the destination and memo. Click **Send 5.18 USDC**.
4. The checkout shows **Confirming your payment**, possibly **Payment confirmed**, and then
   **Your eSIM is ready** with a QR code, activation details and a **View payment** link to Stellar
   Expert. This usually takes under 30 seconds.

Check it yourself. Terminal 1 logged `watcher: order <id> paid by tx ...` and
`fulfil: order <id> fulfilled`. In terminal 3, with that id:

```sh
curl -s localhost:8080/orders/<id> | jq
```

`status` is `fulfilled`, `esim.lpa` is the content of the QR code, and `payment_tx_hash` is the
payment. Open `https://stellar.expert/explorer/testnet/tx/<payment_tx_hash>` to see it on testnet.

Click **Buy another eSIM** to return to the countries.

### Automatic refund when the supplier fails

1. Make sure the wallet has at least 9.19 USDC.
2. Click **South Korea**, then the **3 GB**, 10 days plan, **Pay 9.19 USDC**, **Send 9.19 USDC**.
3. The checkout ends on **Your payment was refunded**, with **View refund** and
   **View original payment** links.
4. Reload the page. **Recent payments** lists the 9.19 USDC as **Sent** and **Received** (the list
   does not update by itself when a refund arrives).
5. Click **Choose another plan**.

The same from the command line, paid by `USER`:

```sh
ORDER=$(curl -s -X POST localhost:8080/orders -d '{"plan_id":"kr-3gb-10d"}' | jq -r .id)
make testnet-pay ORDER=$ORDER
```

Wait about 20 seconds, then:

```sh
curl -s localhost:8080/orders/$ORDER | jq '{status, payment_tx_hash, refund_tx_hash}'
```

`status` is `refunded` and `refund_tx_hash` is the transaction that sent the USDC back. If it still
says `paid`, run the command again.

### Stray payments are sent back

Create an order for 5.18 USDC, then pay it wrongly: first one cent short, then with a wrong memo.

```sh
ORDER=$(curl -s -X POST localhost:8080/orders -d '{"plan_id":"jp-1gb-7d"}' | jq -r .id)
make testnet-pay ORDER=$ORDER ARGS="-amount 5.17"
make testnet-pay ORDER=$ORDER ARGS="-memo wrong"
```

Each `make testnet-pay` prints what it sent and the transaction hash. Wait about 20 seconds, then:

```sh
make unmatched
curl -s localhost:8080/orders/$ORDER | jq .status
```

`make unmatched` prints one line per payment that bought nothing. Find the two hashes in the `tx=`
column. Their lines show `refund=refunded` and a `refund_tx=` hash; the short one has
`amount=5.1700000`, the other `memo="wrong"`. A line with `refund=refunding` is still on its way:
run the command again. The order stays `pending` and expires after 15 minutes.

A late payment is returned the same way. To see one, stop the backend (Ctrl+C in terminal 1) and
start it with orders that expire after one minute:

```sh
ORDER_TTL_MINUTES=1 FAKE_SUPPLIER_FAIL_PLANS=kr-3gb-10d USAGE_SIM_INTERVAL_SECONDS=10 make dev-backend
```

In terminal 3, create an order, pay it after it has expired, and list the unmatched payments:

```sh
ORDER=$(curl -s -X POST localhost:8080/orders -d '{"plan_id":"jp-1gb-7d"}' | jq -r .id)
sleep 70
make testnet-pay ORDER=$ORDER
sleep 20
make unmatched
```

The new line shows `refund=refunded`. Then stop the backend and start it again as in
[step 4](#4-start-the-backend-and-the-web-app).

## D2. KYC reuse

Plans marked **ID check required** need an identity before they can be ordered. The checkout signs
in with the wallet (SEP-10) and sends the identity over SEP-12. Use test data only: any valid
values are accepted and nothing checks that they are real.

### The wallet shares a saved identity

Do this with a wallet that has not passed an ID check before.

1. Click **Add 10 test USDC** until the wallet has at least 21.57 USDC.
2. In the **Identity** panel click **Fill with sample test identity**. Seven fields appear, hidden
   behind dots.
3. In the checkout click **South Korea**, then the **10 GB**, 30 days plan marked
   **ID check required**.
4. The wallet opens **Sign in to eSIM Pay**. Click **Sign in**. No funds move.
5. The wallet opens **Share your details?**, showing where they go (`http://localhost:8080/kyc`)
   and each value. Click **Share 7 details**.
6. The checkout shows **Your wallet shared your details**. You typed nothing. Click
   **Continue to payment**.
7. Click **Pay 21.57 USDC**, then **Send 21.57 USDC**. The checkout ends on
   **Your eSIM is ready**.

Check it yourself: take the order id from terminal 1 and run `curl -s localhost:8080/orders/<id> | jq`
(`plan_id` is `kr-10gb-30d`, `status` is `fulfilled`). The server refuses the same plan to anyone
who has not signed in:

```sh
curl -si -X POST localhost:8080/orders -d '{"plan_id":"kr-10gb-30d"}' | head -1
```

It answers `HTTP/1.1 401 Unauthorized`.

### The form asks only for what is missing

The server now remembers that this account passed, so it will not ask again, even if you delete the
identity from the wallet. Use a new wallet: open <http://localhost:5173> in a private window and
click **Create test wallet**. No USDC is needed to see the form.

1. In the **Identity** panel click **Enter details**, fill only **First name** and **Last name**,
   and click **Save identity**.
2. Click **South Korea**, the **10 GB** plan, **Sign in**, then **Share 2 details**.
3. The checkout shows **Add the missing details** with the other five fields.
4. Fill them (for example `1990-04-23`, `test.traveller@example.com`, `VNM`, **Passport**,
   `TEST-0001`) and click **Confirm identity**. **Review your eSIM** appears.

With an empty **Identity** panel the wallet has nothing to share and the form is titled
**Confirm your identity** with all seven fields.

### The same standards without a browser

```sh
make testnet-kyc
```

It reads `stellar.toml`, signs in as `USER` and sends a test identity: the output goes from
`status NEEDS_INFO` (seven fields needed) to `status ACCEPTED`. `make testnet-kyc ARGS=-partial`
sends three fields and stays at `NEEDS_INFO` with the four missing ones.

## D3. Pay as you go

Use the first (not the private) window.

1. Make sure the wallet has at least 5.00 USDC.
2. If the checkout still shows your last eSIM, click **Buy another eSIM**. Then click **Thailand**
   and the **Pay as you go** plan (5.00 USDC deposit).
3. Click **Deposit 5.00 USDC**. The wallet opens **Confirm deposit** with the price per MB, the end
   date and the contract address (yours, from step 3). Click **Deposit 5.00 USDC** there.
4. After the confirmation screens the checkout shows **Your eSIM is active** with the QR code and a
   **Usage** box labelled **Simulated usage**.
5. Wait about 20 seconds until **Charges** lists at least one charge of 25 MB for 0.071875 USDC.
   Its **View** link opens the contract call on Stellar Expert.
6. Click **End plan and get the rest back**, then **End plan**.
7. After **Ending your plan**, the checkout shows **Your plan ended** with what you paid and what
   went back. **View the return of the rest** opens the closing transaction.

Check it yourself. Terminal 1 logged `fulfil: order <id>: deposit of 5.0000000 USDC confirmed` and
`fulfil: order <id> closed: ... USDC charged, ... USDC returned`. With that id:

```sh
curl -s localhost:8080/orders/<id> | jq '{status, payg: (.payg | {deposit, charged, refunded, close_reason, open_tx_hash, close_tx_hash})}'
```

`status` is `closed`, `close_reason` is `ended by user`, and `refunded` equals `deposit` minus
`charged`. Both transaction hashes open at
`https://stellar.expert/explorer/testnet/tx/<hash>`, and your contract at
`https://stellar.expert/explorer/testnet/contract/<contract_id>`.

## Troubleshooting

**The log says `pay-as-you-go plans hidden:` and no Pay as you go plan is listed.** The backend is
not using a contract operated by your `MERCHANT`. Do [step 3](#3-deploy-your-own-balance-contract),
then restart the backend. If you chose `BALANCE_CONTRACT_ID`, check it is set in terminal 1. Reload
the browser page.

**The ID check does not show the share sheet or the form.** This account already passed. Use a
private window with a new wallet.

**zsh says `no matches found` for a curl command you typed yourself.** Quote URLs that contain `?`,
as in `curl -s 'localhost:8080/plans?country=TH'`.

**An old order is still on screen after a reload.** The checkout resumes it on purpose. Use the
button at the bottom of the result to start a new one.

To start over completely: stop the backend, delete `backend/data/` (orders and identities) and use
a new private window. Delete `backend/.env.testnet` as well for new accounts, then repeat steps 2
and 3.
