export interface Plan {
  id: string
  country: string
  country_name: string
  data_mb: number
  validity_days: number
  price_usdc: string
  kyc_required: boolean
}

export type OrderStatus = 'pending' | 'paid' | 'fulfilled' | 'refunded' | 'refund_failed' | 'expired'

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

export class ApiError extends Error {
  constructor(
    message: string,
    readonly status = 0,
  ) {
    super(message)
  }
}

export function createApi(base: string) {
  const root = base.replace(/\/+$/, '')

  async function call<T>(path: string, init?: RequestInit): Promise<T> {
    let res: Response
    try {
      res = await fetch(root + path, { ...init, signal: AbortSignal.timeout(15000) })
    } catch {
      throw new ApiError('eSIM Pay could not be reached. Check your connection and try again.')
    }
    const body = await res.json().catch(() => null)
    if (!res.ok) {
      const detail = typeof body?.error === 'string' ? body.error : `HTTP ${res.status}`
      throw new ApiError(`eSIM Pay returned an error (${detail}).`, res.status)
    }
    return body as T
  }

  return {
    plans: () => call<Plan[]>('/plans'),
    createOrder: (planId: string) =>
      call<Order>('/orders', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ plan_id: planId }),
      }),
    order: (id: string) => call<Order>(`/orders/${encodeURIComponent(id)}`),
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
