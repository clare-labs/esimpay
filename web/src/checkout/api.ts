export interface Plan {
  id: string
  country: string
  country_name: string
  data_mb: number
  validity_days: number
  price_usdc: string
  kyc_required: boolean
  /** Pay-as-you-go: a deposit is held in the balance contract and usage is charged per MB. price_usdc is the deposit. */
  payg?: boolean
  price_per_mb_usdc?: string
  deposit_usdc?: string
}

export type OrderStatus =
  | 'pending'
  | 'paid'
  | 'fulfilled'
  | 'refunded'
  | 'refund_failed'
  | 'expired'
  // pay-as-you-go only
  | 'active'
  | 'closing'
  | 'closed'

/** A pay-as-you-go order's plan in the balance contract. Amounts are USDC. */
export interface Payg {
  contract_id: string
  plan_key: string
  account: string
  deposit: string
  price_per_mb: string
  expires_at: string
  token_contract_id: string
  network_passphrase: string
  usage_simulated: boolean
  mb_used: number
  charged: string
  remaining: string
  refunded?: string
  open_tx_hash?: string
  charges: { report_id: number; mb: number; amount: string; tx_hash: string; at: string }[]
  close_tx_hash?: string
  close_reason?: string
}

export interface Order {
  id: string
  plan_id: string
  amount_usdc: string
  asset_code: string
  asset_issuer: string
  pay_to: string
  memo_type: 'text'
  memo: string
  status: OrderStatus
  created_at: string
  expires_at: string
  payment_tx_hash?: string
  payer?: string
  esim?: { supplier_order_id: string; iccid: string; lpa: string }
  refund_tx_hash?: string
  payg?: Payg
}

/** What the module asks the host wallet to pay. The host signs and submits it, then resolves with the transaction hash. */
export interface PaymentRequest {
  destination: string
  amount: string
  assetCode: string
  assetIssuer: string
  memo: string
  network: 'testnet'
}

export type PayFunction = (request: PaymentRequest) => Promise<string>

/**
 * What the module asks the host wallet to deposit for a pay-as-you-go plan: the wallet calls
 * `open(account, planKey, deposit, pricePerMb, expiresAt)` on the balance contract with `account`
 * as the source, then resolves with the transaction hash. Amounts are USDC, expiresAt is ISO 8601.
 */
export interface DepositRequest {
  contractId: string
  planKey: string
  deposit: string
  pricePerMb: string
  expiresAt: string
  tokenContractId: string
  account: string
  network: 'testnet'
}

export type DepositFunction = (request: DepositRequest) => Promise<string>

/** A SEP-10 challenge for the host wallet to check and sign. It resolves with the signed transaction XDR. */
export interface ChallengeRequest {
  transaction: string
  networkPassphrase: string
  serverSigningKey: string
  homeDomain: string
}

export type SignChallengeFunction = (request: ChallengeRequest) => Promise<string>

export interface KycFieldInfo {
  name: string
  description: string
}

/** Asks the host wallet to share stored SEP-9 values. `recipient` is the KYC server URL they will be sent to. */
export interface ShareKycRequest {
  requested: KycFieldInfo[]
  recipient: string
}

export type ShareKycFunction = (request: ShareKycRequest) => Promise<Record<string, string> | null>

export interface KycField {
  type: string
  description: string
  choices?: string[]
}

export interface KycCustomer {
  status: 'ACCEPTED' | 'NEEDS_INFO' | string
  fields?: Record<string, KycField>
  provided_fields?: Record<string, KycField>
}

/** What the module reads from the API's stellar.toml (SEP-1). */
export interface StellarInfo {
  signingKey: string
  webAuthEndpoint: string
  kycServer: string
  homeDomain: string
}

export const TESTNET_PASSPHRASE = 'Test SDF Network ; September 2015'

export class ApiError extends Error {
  constructor(
    message: string,
    readonly status = 0,
    readonly detail = '',
    readonly code = '',
  ) {
    super(message)
  }
}

/** Reads top-level KEY="value" lines. shortcut: no tables or arrays; enough for the four keys used here. */
export function parseToml(text: string) {
  const out: Record<string, string> = {}
  for (const line of text.split('\n')) {
    const m = /^\s*([A-Z_]+)\s*=\s*"([^"]*)"\s*$/.exec(line)
    if (m) out[m[1]] = m[2]
  }
  return out
}

function httpUrl(value: string | undefined, key: string) {
  try {
    const url = new URL(value ?? '')
    if (url.protocol === 'https:' || url.protocol === 'http:') return url
  } catch {
    // fall through
  }
  throw new ApiError(`eSIM Pay’s stellar.toml has no valid ${key}.`)
}

export function createApi(base: string) {
  const root = base.replace(/\/+$/, '')

  async function send(url: string, init?: RequestInit): Promise<Response> {
    try {
      return await fetch(url, { ...init, signal: AbortSignal.timeout(15000) })
    } catch {
      throw new ApiError('eSIM Pay could not be reached. Check your connection and try again.')
    }
  }

  async function call<T>(url: string, init?: RequestInit): Promise<T> {
    const res = await send(url, init)
    const body = await res.json().catch(() => null)
    if (!res.ok) {
      const detail = typeof body?.error === 'string' ? body.error : `HTTP ${res.status}`
      throw new ApiError(`eSIM Pay returned an error (${detail}).`, res.status, detail, typeof body?.code === 'string' ? body.code : '')
    }
    return body as T
  }

  const json = (method: string, body: unknown, token?: string): RequestInit => ({
    method,
    headers: { 'Content-Type': 'application/json', ...(token ? { Authorization: `Bearer ${token}` } : {}) },
    body: JSON.stringify(body),
  })
  const bearer = (token: string): RequestInit => ({ headers: { Authorization: `Bearer ${token}` } })

  return {
    plans: () => call<Plan[]>(`${root}/plans`),
    createOrder: (planId: string, token?: string, account?: string) =>
      call<Order>(`${root}/orders`, json('POST', account ? { plan_id: planId, account } : { plan_id: planId }, token)),
    order: (id: string) => call<Order>(`${root}/orders/${encodeURIComponent(id)}`),
    closeOrder: (id: string) => call<Order>(`${root}/orders/${encodeURIComponent(id)}/close`, { method: 'POST' }),

    async stellarInfo(): Promise<StellarInfo> {
      const res = await send(`${root}/.well-known/stellar.toml`)
      if (!res.ok) throw new ApiError(`eSIM Pay’s stellar.toml didn’t load (HTTP ${res.status}).`, res.status)
      const toml = parseToml(await res.text())
      if (toml.NETWORK_PASSPHRASE !== TESTNET_PASSPHRASE) throw new ApiError('eSIM Pay is not set up for Stellar testnet.')
      if (!/^G[A-Z2-7]{55}$/.test(toml.SIGNING_KEY ?? '')) throw new ApiError('eSIM Pay’s stellar.toml has no valid SIGNING_KEY.')
      const auth = httpUrl(toml.WEB_AUTH_ENDPOINT, 'WEB_AUTH_ENDPOINT')
      const kyc = httpUrl(toml.KYC_SERVER, 'KYC_SERVER')
      return {
        signingKey: toml.SIGNING_KEY,
        webAuthEndpoint: auth.href.replace(/\/+$/, ''),
        kycServer: kyc.href.replace(/\/+$/, ''),
        homeDomain: auth.host,
      }
    },
    challenge: (info: StellarInfo, account: string) =>
      call<{ transaction: string; network_passphrase: string }>(`${info.webAuthEndpoint}?account=${encodeURIComponent(account)}`),
    token: (info: StellarInfo, transaction: string) =>
      call<{ token: string }>(info.webAuthEndpoint, json('POST', { transaction })),
    customer: (info: StellarInfo, token: string) => call<KycCustomer>(`${info.kycServer}/customer`, bearer(token)),
    putCustomer: (info: StellarInfo, token: string, fields: Record<string, string>) =>
      call<{ id: string }>(`${info.kycServer}/customer`, json('PUT', fields, token)),
  }
}

export type Api = ReturnType<typeof createApi>

export function paymentRequest(order: Order): PaymentRequest {
  return {
    destination: order.pay_to,
    amount: order.amount_usdc,
    assetCode: order.asset_code,
    assetIssuer: order.asset_issuer,
    memo: order.memo,
    network: 'testnet',
  }
}

export function depositRequest(order: Order & { payg: Payg }): DepositRequest {
  const p = order.payg
  return {
    contractId: p.contract_id,
    planKey: p.plan_key,
    deposit: p.deposit,
    pricePerMb: p.price_per_mb,
    expiresAt: p.expires_at,
    tokenContractId: p.token_contract_id,
    account: p.account,
    network: 'testnet',
  }
}
