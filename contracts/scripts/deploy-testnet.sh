#!/usr/bin/env bash
# Builds the balance contract and deploys a new instance to Stellar testnet.
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
[[ $# == 0 ]] || die "usage: $0 (testnet only, no arguments)"

issuer=${USDC_ISSUER:-$(sed -nE 's/^[[:space:]]*USDCIssuer[[:space:]]*=[[:space:]]*"(G[A-Z2-7]{55})".*/\1/p' "$ROOT/backend/internal/testnet/testnet.go")}
[[ -n $issuer ]] || die "could not read USDCIssuer; set USDC_ISSUER"

# Always build: cargo does nothing when the wasm is current, and a stale one is never deployed.
(cd "$ROOT/contracts" && cli contract build --locked)
wasm=$ROOT/contracts/target/wasm32v1-none/release/balance.wasm
wasm_hash=$(sha256sum "$wasm" | cut -d' ' -f1)

operator=$(public_key "$MERCHANT_KEY")
token=$(cli contract id asset --asset "USDC:$issuer")

uploaded=$(as "$MERCHANT_KEY" contract upload --wasm "$wasm")
[[ $uploaded == "$wasm_hash" ]] || die "uploaded hash $uploaded differs from local $wasm_hash"
contract=$(as "$MERCHANT_KEY" contract deploy --wasm-hash "$wasm_hash" \
  -- --operator "$operator" --token "$token" 2>"$TMP/deploy.log") || die "deploy failed: $(cat "$TMP/deploy.log")"
tx=$(signed_hash "$TMP/deploy.log")

mkdir -p "$(dirname "$DEPLOYMENT")"
jq -n --arg contract_id "$contract" --arg wasm_hash "$wasm_hash" --arg operator "$operator" \
  --arg token_contract_id "$token" --arg deploy_tx_hash "$tx" \
  '{network: "testnet", $contract_id, $wasm_hash, $operator, $token_contract_id, $deploy_tx_hash}' >"$DEPLOYMENT"

cat "$DEPLOYMENT"
echo "contract: $EXPLORER/contract/$contract"
echo "deploy:   $EXPLORER/tx/$tx"
