# Shared by the testnet scripts. Source it; do not run it.
set -euo pipefail
set +x # tracing would print the secrets

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
DEPLOYMENT=$ROOT/contracts/deployments/testnet.json
ENV_FILE=$ROOT/backend/.env.testnet
RPC_URL=https://soroban-testnet.stellar.org
PASSPHRASE='Test SDF Network ; September 2015'
EXPLORER=https://stellar.expert/explorer/testnet

die() { echo "error: $*" >&2; exit 1; }

# Testnet only.
[[ ${STELLAR_NETWORK:-testnet} == testnet &&
  ${STELLAR_NETWORK_PASSPHRASE:-$PASSPHRASE} == "$PASSPHRASE" &&
  ${STELLAR_RPC_URL:-$RPC_URL} == "$RPC_URL" ]] || die "these scripts only run on Stellar testnet; unset STELLAR_NETWORK, STELLAR_NETWORK_PASSPHRASE and STELLAR_RPC_URL"

# The Makefile decides which CLI to use and how to fetch the pinned one.
CLI_BIN=$(make -s -C "$ROOT" --eval 'print-stellar: ; @echo $(STELLAR)' print-stellar)
[[ $CLI_BIN != /* || -x $CLI_BIN ]] || make -C "$ROOT" "$CLI_BIN" >&2

# Inherited CLI settings could redirect or re-sign a call.
unset "${!STELLAR_@}"
export STELLAR_RPC_URL=$RPC_URL STELLAR_NETWORK_PASSPHRASE=$PASSPHRASE STELLAR_NO_CACHE=true

# A throwaway config and data directory keeps the user's CLI setup untouched.
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT
export XDG_CONFIG_HOME=$TMP/config XDG_DATA_HOME=$TMP/data

cli() { "$CLI_BIN" "$@"; }

secret() {
  local value
  value=$(sed -nE "s/^[[:space:]]*(export )?$1_SECRET[[:space:]]*=[[:space:]]*[\"']?(S[A-Z2-7]{55})[\"']?[[:space:]]*$/\2/p" "$ENV_FILE" | tail -n1)
  [[ -n $value ]] || die "no $1_SECRET in $ENV_FILE; run 'make testnet-setup'"
  printf %s "$value"
}

[[ -f $ENV_FILE ]] || die "$ENV_FILE is missing; run 'make testnet-setup'"
MERCHANT_KEY=$(secret MERCHANT)
USER_KEY=$(secret USER)

# as <secret> <cli args...>: the secret goes through the environment of that one call.
as() {
  local key=$1
  shift
  STELLAR_ACCOUNT=$key "$CLI_BIN" "$@"
}

# The CLI only turns a secret into a public key through argv, so read it off an unsent transaction.
public_key() {
  as "$1" tx new bump-sequence --bump-to 0 --build-only | cli tx decode | jq -er .tx.tx.source_account
}

# Hash of the last transaction the CLI signed, from its log.
signed_hash() {
  local hash
  hash=$(grep -oE 'Signing transaction: [0-9a-f]{64}' "$1" | tail -n1 | awk '{print $3}')
  [[ -n $hash ]] || die "no transaction hash in the CLI output: $(cat "$1")"
  printf %s "$hash"
}
