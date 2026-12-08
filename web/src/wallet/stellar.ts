import {
  Address,
  Asset,
  BASE_FEE,
  Contract,
  Horizon,
  Keypair,
  Memo,
  Networks,
  NotFoundError,
  nativeToScVal,
  Operation,
  rpc,
  StrKey,
  TransactionBuilder,
  xdr,
  type Transaction,
} from '@stellar/stellar-sdk'
import type { DepositRequest, PaymentRequest } from '../checkout/api'

// Testnet only. Nothing in the demo wallet is configurable, so it cannot be pointed at real money.
export const NETWORK_PASSPHRASE = Networks.TESTNET
export const HORIZON_URL = 'https://horizon-testnet.stellar.org'
export const RPC_URL = 'https://soroban-testnet.stellar.org'
export const FRIENDBOT_URL = 'https://friendbot.stellar.org'
// Circle's testnet USDC: https://developers.circle.com/stablecoins/usdc-contract-addresses
export const USDC_ISSUER = 'GBBD47IF6LWK7P7MDEVSCWR7DPUWV3NY3DTQEVFL4NAT4AQH3ZLLFLA5'
export const USDC = new Asset('USDC', USDC_ISSUER)

const SECRET_KEY = 'esim-demo-wallet:secret'
const FEE = String(Number(BASE_FEE) * 10) // headroom for a busy testnet

const server = new Horizon.Server(HORIZON_URL)

/** Signs a transaction built for testnet and returns it signed. */
export type Signer = (tx: Transaction) => Promise<Transaction>

export function loadKeypair(): Keypair | null {
  const secret = localStorage.getItem(SECRET_KEY)
  if (!secret || !StrKey.isValidEd25519SecretSeed(secret)) return null
  return Keypair.fromSecret(secret)
}

export function createKeypair(): Keypair {
  const kp = Keypair.random()
  localStorage.setItem(SECRET_KEY, kp.secret())
  return kp
}

export function forgetKeypair() {
  localStorage.removeItem(SECRET_KEY)
}

export const keySigner =
  (kp: Keypair): Signer =>
  async (tx) => {
    tx.sign(kp)
    return tx
  }

export interface AccountState {
  exists: boolean
  xlm: string
  usdc: string | null // null: no trustline
}

export async function accountState(address: string): Promise<AccountState> {
  try {
    const account = await server.loadAccount(address)
    let xlm = '0'
    let usdc: string | null = null
    for (const b of account.balances) {
      if (b.asset_type === 'native') xlm = b.balance
      else if ('asset_code' in b && b.asset_code === USDC.code && b.asset_issuer === USDC_ISSUER) usdc = b.balance
    }
    return { exists: true, xlm, usdc }
  } catch (e) {
    if (e instanceof NotFoundError) return { exists: false, xlm: '0', usdc: null }
    throw e
  }
}

export async function fundWithFriendbot(address: string) {
  const res = await fetch(`${FRIENDBOT_URL}/?addr=${encodeURIComponent(address)}`)
  if (!res.ok) {
    const body = await res.json().catch(() => null)
    // Friendbot refuses an account it already funded; that is fine for us.
    if (!String(body?.detail ?? '').includes('already funded')) {
      throw new Error(`Friendbot couldn’t fund the account (HTTP ${res.status}). Try again in a minute.`)
    }
  }
}

async function submit(address: string, sign: Signer, build: (b: TransactionBuilder) => TransactionBuilder, memo?: string) {
  const account = await server.loadAccount(address)
  let builder = new TransactionBuilder(account, { fee: FEE, networkPassphrase: NETWORK_PASSPHRASE }).setTimeout(120)
  if (memo !== undefined) builder = builder.addMemo(Memo.text(memo))
  const tx = await sign(build(builder).build())
  if (tx.networkPassphrase !== NETWORK_PASSPHRASE) throw new Error('Refusing to submit a transaction that is not for Stellar testnet.')
  try {
    const result = await server.submitTransaction(tx)
    return result.hash
  } catch (e) {
    throw new Error(horizonMessage(e), { cause: e })
  }
}

/** Turns Horizon's result codes into something a person can act on. */
function horizonMessage(e: unknown) {
  const codes = (e as { response?: { data?: { extras?: { result_codes?: { transaction?: string; operations?: string[] } } } } })
    ?.response?.data?.extras?.result_codes
  const all = [codes?.transaction, ...(codes?.operations ?? [])].filter(Boolean).join(', ')
  if (all.includes('op_underfunded')) return 'The wallet doesn’t have enough balance for this payment.'
  if (all.includes('op_no_trust')) return 'The receiving account can’t accept USDC.'
  if (all.includes('tx_bad_seq')) return 'The wallet sent two transactions at once. Try again.'
  if (all.includes('op_too_few_offers') || all.includes('op_over_source_max'))
    return 'The testnet exchange doesn’t have enough USDC right now. Try a smaller amount.'
  if (all) return `Stellar testnet rejected the transaction (${all}).`
  return e instanceof Error && e.message ? e.message : 'Stellar testnet did not accept the transaction.'
}

export function addUsdcTrustline(address: string, sign: Signer) {
  return submit(address, sign, (b) => b.addOperation(Operation.changeTrust({ asset: USDC })))
}

/** Buys `amount` test USDC with the account's own test XLM on the testnet DEX, like backend/cmd/testnet-setup. */
export async function buyUsdc(address: string, sign: Signer, amount: string) {
  const { records } = await server.strictReceivePaths([Asset.native()], USDC, amount).call()
  const best = records.reduce<(typeof records)[number] | null>(
    (a, r) => (!a || Number(r.source_amount) < Number(a.source_amount) ? r : a),
    null,
  )
  if (!best) throw new Error('The testnet exchange has no USDC on offer right now. Try again later.')
  const sendMax = (Number(best.source_amount) * 1.1).toFixed(7) // 10% slippage
  const path = best.path.map((a) => (a.asset_type === 'native' ? Asset.native() : new Asset(a.asset_code, a.asset_issuer)))
  return submit(address, sign, (b) =>
    b.addOperation(
      Operation.pathPaymentStrictReceive({
        sendAsset: Asset.native(),
        sendMax,
        destination: address,
        destAsset: USDC,
        destAmount: amount,
        path,
      }),
    ),
  )
}

/** Checks a request from the checkout before it is shown to the person. Throws with a readable reason. */
export function validateRequest(req: PaymentRequest) {
  if (req.network !== 'testnet') throw new Error('This wallet only pays on Stellar testnet.')
  if (!StrKey.isValidEd25519PublicKey(req.destination)) throw new Error('The payment destination is not a Stellar address.')
  if (!/^\d+(\.\d{1,7})?$/.test(req.amount) || Number(req.amount) <= 0) throw new Error('The payment amount is not valid.')
  if (req.assetCode !== USDC.code || req.assetIssuer !== USDC_ISSUER) throw new Error('This wallet only pays in testnet USDC.')
  if (new TextEncoder().encode(req.memo).length > 28) throw new Error('The payment memo is too long.')
}

export function payRequest(address: string, sign: Signer, req: PaymentRequest) {
  validateRequest(req)
  return submit(
    address,
    sign,
    (b) => b.addOperation(Operation.payment({ destination: req.destination, asset: USDC, amount: req.amount })),
    req.memo,
  )
}

export interface Activity {
  id: string
  direction: 'in' | 'out'
  amount: string
  asset: string
  counterparty: string
  at: string
  tx: string
}

export async function recentActivity(address: string): Promise<Activity[]> {
  const page = await server.payments().forAccount(address).order('desc').limit(8).call()
  return page.records.flatMap((r): Activity[] => {
    const base = { id: r.id, at: r.created_at, tx: r.transaction_hash }
    if (r.type === 'create_account') {
      return [{ ...base, direction: 'in', amount: r.starting_balance, asset: 'XLM', counterparty: r.funder }]
    }
    if (r.type === 'payment' || r.type === 'path_payment_strict_receive' || r.type === 'path_payment_strict_send') {
      const asset = r.asset_type === 'native' ? 'XLM' : (r.asset_code ?? '')
      // A swap to yourself shows as incoming USDC.
      const incoming = r.to === address
      return [{ ...base, direction: incoming ? 'in' : 'out', amount: r.amount, asset, counterparty: incoming ? r.from : r.to }]
    }
    return []
  })
}

const AMOUNT = /^\d+(\.\d{1,7})?$/

/** "10.5" -> 105000000n stroops. */
function stroops(amount: string) {
  const [whole, fraction = ''] = amount.split('.')
  return BigInt(whole) * 10_000_000n + BigInt(fraction.padEnd(7, '0'))
}

/** Checks a deposit request from the checkout before it is shown. Throws with a readable reason. */
export function validateDeposit(req: DepositRequest, address: string) {
  if (req.network !== 'testnet') throw new Error('This wallet only deposits on Stellar testnet.')
  if (req.account !== address) throw new Error('The deposit is for another account than this wallet’s.')
  if (!StrKey.isValidContract(req.contractId) || !StrKey.isValidContract(req.tokenContractId))
    throw new Error('The balance contract address is not valid.')
  if (!/^[0-9a-f]{64}$/.test(req.planKey)) throw new Error('The plan key is not valid.')
  if (!AMOUNT.test(req.deposit) || stroops(req.deposit) <= 0n) throw new Error('The deposit amount is not valid.')
  if (!AMOUNT.test(req.pricePerMb) || stroops(req.pricePerMb) <= 0n || stroops(req.pricePerMb) > stroops(req.deposit))
    throw new Error('The price per MB is not valid.')
  const expires = Date.parse(req.expiresAt)
  if (!(expires > Date.now())) throw new Error('The plan’s end date is not valid.')
}

const i128 = (amount: string) => nativeToScVal(stroops(amount), { type: 'i128' })

/** The arguments of open(user, plan_id, deposit, price_per_mb, expires_at) for req. */
function openArgs(req: DepositRequest) {
  const key = Uint8Array.from(req.planKey.match(/../g)!, (h) => parseInt(h, 16))
  return [
    new Address(req.account).toScVal(),
    nativeToScVal(key, { type: 'bytes' }),
    i128(req.deposit),
    i128(req.pricePerMb),
    nativeToScVal(BigInt(Math.floor(Date.parse(req.expiresAt) / 1000)), { type: 'u64' }),
  ]
}

function sameCall(fn: xdr.InvokeContractArgs, contract: string, name: string, args: xdr.ScVal[]) {
  return (
    Address.fromScAddress(fn.contractAddress).toString() === contract &&
    fn.functionName.toString() === name &&
    fn.args.length === args.length &&
    fn.args.every((a, i) => a.toXDR('base64') === args[i].toXDR('base64'))
  )
}

const MAX_FEE = 10_000_000 // 1 XLM; a deposit costs a few hundredths

/**
 * Refuses a deposit transaction that does anything but what the person is shown: exactly one call
 * of open on the balance contract with the request's values, from the request's account, whose
 * only authorised sub-call is the USDC transfer of the deposit into the contract.
 */
export function checkDepositTx(tx: Transaction, req: DepositRequest) {
  const refuse = (why: string) => new Error(`The wallet refused to sign: ${why}. Nothing was sent.`)
  if (tx.networkPassphrase !== NETWORK_PASSPHRASE) throw refuse('the transaction is not for Stellar testnet')
  if (tx.source !== req.account) throw refuse('the transaction is from another account')
  if (Number(tx.fee) > MAX_FEE) throw refuse('the network fee is unexpectedly high')
  const op = tx.operations[0]
  if (tx.operations.length !== 1 || op.type !== 'invokeHostFunction') throw refuse('it is not a single contract call')
  const args = openArgs(req)
  const fn = op.func
  if (fn.type !== 'hostFunctionTypeInvokeContract' || !sameCall(fn.invokeContract, req.contractId, 'open', args))
    throw refuse('it is not an open of the shown plan on the shown contract')
  const transfer = [args[0], new Address(req.contractId).toScVal(), args[2]]
  for (const entry of op.auth ?? []) {
    const root = entry.rootInvocation
    if (
      entry.credentials.type !== 'sorobanCredentialsSourceAccount' ||
      root.function.type !== 'sorobanAuthorizedFunctionTypeContractFn' ||
      !sameCall(root.function.contractFn, req.contractId, 'open', args) ||
      !root.subInvocations.every(
        (sub) =>
          sub.function.type === 'sorobanAuthorizedFunctionTypeContractFn' &&
          sameCall(sub.function.contractFn, req.tokenContractId, 'transfer', transfer) &&
          sub.subInvocations.length === 0,
      )
    )
      throw refuse('it authorises more than the deposit')
  }
}

/** A deposit transaction, simulated and checked, ready to sign. */
export interface PreparedDeposit {
  request: DepositRequest
  tx: Transaction
  feeXlm: string
}

const CONTRACT_ERRORS: Record<string, string> = {
  '1': 'This plan was already opened.',
  '2': 'The deposit amount is not valid.',
  '3': 'The price per MB is not valid.',
  '4': 'The plan’s end date has passed.',
}

/** Builds open(...) with the account as source, simulates it on testnet RPC and checks the result. */
export async function prepareDeposit(req: DepositRequest, rpcUrl = RPC_URL): Promise<PreparedDeposit> {
  validateDeposit(req, req.account)
  const account = await server.loadAccount(req.account)
  const tx = new TransactionBuilder(account, { fee: FEE, networkPassphrase: NETWORK_PASSPHRASE })
    .addOperation(new Contract(req.contractId).call('open', ...openArgs(req)))
    .setTimeout(300)
    .build()
  const sim = await new rpc.Server(rpcUrl).simulateTransaction(tx)
  if (rpc.Api.isSimulationError(sim)) {
    const code = /Error\(Contract, #(\d+)\)/.exec(sim.error)?.[1]
    // #10 comes from the USDC token contract: the balance is too low.
    if (code === '10') throw new Error('The wallet doesn’t have enough USDC for this deposit.')
    throw new Error(CONTRACT_ERRORS[code ?? ''] ?? `Stellar testnet refused the deposit (${sim.error.split('\n')[0]}).`)
  }
  const prepared = rpc.assembleTransaction(tx, sim).build()
  checkDepositTx(prepared, req)
  return { request: req, tx: prepared, feeXlm: (Number(prepared.fee) / 1e7).toFixed(7) }
}

/** Signs and submits a prepared deposit, re-checked after signing. Resolves with the transaction hash. */
export async function sendDeposit(prepared: PreparedDeposit, sign: Signer) {
  const tx = await sign(prepared.tx)
  checkDepositTx(tx, prepared.request)
  try {
    const result = await server.submitTransaction(tx)
    return result.hash
  } catch (e) {
    throw new Error(horizonMessage(e), { cause: e })
  }
}
