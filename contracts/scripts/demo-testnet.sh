#!/usr/bin/env bash
# Runs one whole plan against the deployed balance contract on Stellar testnet.
#   demo-testnet.sh               open, three charges, two rejected charges, operator close
#   demo-testnet.sh --user-close  open, one charge, early user close rejected, user close after expiry
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
case "$#:${1:-}" in
  0:) mode=operator lifetime=300 ;;
  1:--user-close) mode=user lifetime=60 ;;
  *) die "usage: $0 [--user-close] (testnet only)" ;;
esac

[[ -f $DEPLOYMENT ]] || die "$DEPLOYMENT is missing; run deploy-testnet.sh"
contract=$(jq -er .contract_id "$DEPLOYMENT")
token=$(jq -er .token_contract_id "$DEPLOYMENT")
merchant=$(public_key "$MERCHANT_KEY")
user=$(public_key "$USER_KEY")
[[ $(jq -er .operator "$DEPLOYMENT") == "$merchant" ]] ||
  die "the deployed operator is not your MERCHANT account; run deploy-testnet.sh"

# Amounts are in the token's smallest unit (7 decimals).
DEPOSIT=50000000 # 5 USDC
PRICE=10000      # 0.001 USDC per MB

balance() {
  as "$MERCHANT_KEY" contract invoke --id "$token" --send=no -- balance --id "$1" 2>"$TMP/balance.log" |
    jq -er . || die "balance of $1: $(cat "$TMP/balance.log")"
}

# send <label> <secret> <function and args...>: submits and prints the transaction hash.
send() {
  local label=$1 key=$2 hash
  shift 2
  as "$key" contract invoke --id "$contract" --send=yes -- "$@" >/dev/null 2>"$TMP/send.log" ||
    die "$label failed: $(cat "$TMP/send.log")"
  hash=$(signed_hash "$TMP/send.log")
  echo "$label: $hash"
  echo "  $EXPLORER/tx/$hash"
}

# rejected <error code> <error name> <secret> <function and args...>: the call must fail with
# that contract error. It fails in simulation, so nothing is submitted.
rejected() {
  local code=$1 name=$2 key=$3
  shift 3
  if as "$key" contract invoke --id "$contract" -- "$@" >"$TMP/rejected.log" 2>&1; then
    die "$1 succeeded, expected $name"
  fi
  grep -q "Error(Contract, #$code)" "$TMP/rejected.log" ||
    die "expected $name (#$code), got: $(cat "$TMP/rejected.log")"
  echo "  rejected with $name: Error(Contract, #$code); nothing submitted"
}

expect() { [[ $2 == "$3" ]] || die "$1 is $2, expected $3"; }

plan_id=$(head -c32 /dev/urandom | od -An -tx1 | tr -d ' \n')
user_before=$(balance "$user")
merchant_before=$(balance "$merchant")
contract_before=$(balance "$contract")
expires_at=$(($(date +%s) + lifetime))

echo "contract: $contract"
echo "plan id:  $plan_id"
echo "USDC before (smallest unit): user=$user_before merchant=$merchant_before contract=$contract_before"

send "open" "$USER_KEY" open --user "$user" --plan_id "$plan_id" \
  --deposit "$DEPOSIT" --price_per_mb "$PRICE" --expires_at "$expires_at"
expect "contract balance after open" "$(balance "$contract")" $((contract_before + DEPOSIT))

charged=0
report=0
usage=(100 250 400)
[[ $mode == operator ]] || usage=(100)
for mb in "${usage[@]}"; do
  report=$((report + 1))
  send "charge $report ($mb MB)" "$MERCHANT_KEY" charge --plan_id "$plan_id" \
    --report_id "$report" --mb "$mb" --amount $((mb * PRICE))
  charged=$((charged + mb * PRICE))
done

if [[ $mode == operator ]]; then
  funds() { echo "$(balance "$user") $(balance "$merchant") $(balance "$contract")"; }
  held=$(funds)
  echo "charge above mb * price_per_mb:"
  rejected 9 AbovePrice "$MERCHANT_KEY" charge --plan_id "$plan_id" \
    --report_id $((report + 1)) --mb 100 --amount $((100 * PRICE + 1))
  echo "charge past the deposit:"
  rejected 10 ExceedsDeposit "$MERCHANT_KEY" charge --plan_id "$plan_id" \
    --report_id $((report + 1)) --mb 10000 --amount $((DEPOSIT - charged + 1))
  expect "balances after the rejected charges" "$(funds)" "$held"
  send "close (operator)" "$MERCHANT_KEY" close --plan_id "$plan_id" --caller "$merchant"
else
  echo "user close before expiry:"
  rejected 12 NotExpired "$USER_KEY" close --plan_id "$plan_id" --caller "$user"
  wait=$((expires_at + 10 - $(date +%s))) # 10 s for a ledger to close past expiry
  if ((wait > 0)); then
    echo "waiting ${wait}s for the plan to expire"
    sleep "$wait"
  fi
  send "close (user)" "$USER_KEY" close --plan_id "$plan_id" --caller "$user"
fi

user_after=$(balance "$user")
merchant_after=$(balance "$merchant")
contract_after=$(balance "$contract")
echo "USDC after:  user=$user_after merchant=$merchant_after contract=$contract_after"
echo "charged=$charged refunded=$((DEPOSIT - charged))"

expect "user balance" "$user_after" $((user_before - charged))
expect "merchant balance" "$merchant_after" $((merchant_before + charged))
expect "contract balance" "$contract_after" "$contract_before"
echo "OK: user paid exactly $charged, merchant received exactly $charged"
