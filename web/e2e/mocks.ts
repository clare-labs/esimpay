import type { Page } from '@playwright/test'
import { Keypair } from '@stellar/stellar-sdk'

const USDC_ISSUER = 'GBBD47IF6LWK7P7MDEVSCWR7DPUWV3NY3DTQEVFL4NAT4AQH3ZLLFLA5'
const MERCHANT = 'GB35QRA35C5GCI6BXP4XTISOQGCFYVEBVZGYGWKZLCW6SVI2IH367ETA'
export const LPA = 'LPA:1$smdp.example-esim.test$K2-1V3M9Q-8XZ7TP'
export const REFUND_TX = 'f'.repeat(8) + randomHex().slice(8)

// Same shape and prices as the backend's fake supplier catalogue.
const PLANS = [
  ['jp-1gb-7d', 'JP', 'Japan', 1024, 7, '5.1800000', false],
  ['jp-5gb-15d', 'JP', 'Japan', 5120, 15, '14.9400000', false],
  ['jp-20gb-30d', 'JP', 'Japan', 20480, 30, '36.2300000', true],
  ['kr-3gb-10d', 'KR', 'South Korea', 3072, 10, '9.1900000', false],
  ['kr-10gb-30d', 'KR', 'South Korea', 10240, 30, '21.5700000', true],
  ['vn-2gb-7d', 'VN', 'Vietnam', 2048, 7, '3.8300000', false],
  ['vn-10gb-30d', 'VN', 'Vietnam', 10240, 30, '12.6700000', false],
  ['th-3gb-8d', 'TH', 'Thailand', 3072, 8, '6.8900000', false],
  ['th-15gb-30d', 'TH', 'Thailand', 15360, 30, '18.9700000', false],
].map(([id, country, country_name, data_mb, validity_days, price_usdc, kyc_required]) => ({
  id,
  country,
  country_name,
  data_mb,
  validity_days,
  price_usdc,
  kyc_required,
}))

function randomHex() {
  return Array.from(crypto.getRandomValues(new Uint8Array(32)), (b) => b.toString(16).padStart(2, '0')).join('')
}

export interface MockOptions {
  final: 'fulfilled' | 'refunded'
  ttlMs?: number
}

/**
 * A stateful stand-in for the eSIM Pay API under /api. After the wallet submits the payment, each
 * GET of the order moves it one step: pending, then paid, then `final`.
 */
export async function mockApi(page: Page, options: MockOptions) {
  const state: { order: Record<string, unknown> | null; txHash: string | null; polls: number } = {
    order: null,
    txHash: null,
    polls: 0,
  }

  await page.route('**/api/plans', (route) => route.fulfill({ json: PLANS }))
  await page.route('**/api/orders', async (route) => {
    const { plan_id } = route.request().postDataJSON()
    const plan = PLANS.find((p) => p.id === plan_id)!
    const now = Date.now()
    state.order = {
      id: randomHex().slice(0, 32),
      plan_id,
      amount_usdc: plan.price_usdc,
      asset_code: 'USDC',
      asset_issuer: USDC_ISSUER,
      pay_to: MERCHANT,
      memo_type: 'text',
      memo: randomHex().slice(0, 16),
      status: 'pending',
      created_at: new Date(now).toISOString(),
      expires_at: new Date(now + (options.ttlMs ?? 15 * 60_000)).toISOString(),
    }
    await route.fulfill({ status: 201, json: state.order })
  })
  await page.route('**/api/orders/*', async (route) => {
    const o = state.order
    if (!o) return route.fulfill({ status: 404, json: { error: 'order not found' } })
    let body: Record<string, unknown> = { ...o, status: 'pending' }
    if (state.txHash) {
      const step = state.polls++
      if (step >= 1) body = { ...body, status: 'paid', payment_tx_hash: state.txHash, payer: 'G'.padEnd(56, 'A') }
      if (step >= 2 && options.final === 'fulfilled') {
        body = { ...body, status: 'fulfilled', esim: { supplier_order_id: 'sup-1042', iccid: '8981100022233344455', lpa: LPA } }
      }
      if (step >= 2 && options.final === 'refunded') body = { ...body, status: 'refunded', refund_tx_hash: REFUND_TX }
    } else if (Date.now() >= Date.parse(String(o.expires_at))) {
      body.status = 'expired'
    }
    await route.fulfill({ json: body })
  })
  return state
}

/** Seeds the demo wallet with a funded test key and answers Horizon locally. Returns the key's address. */
export async function mockWallet(page: Page, state: { txHash: string | null }) {
  const kp = Keypair.random()
  const address = kp.publicKey()
  await page.addInitScript((secret) => localStorage.setItem('esim-demo-wallet:secret', secret), kp.secret())

  const links = { self: { href: '' }, next: { href: '' }, prev: { href: '' } }
  await page.route('https://horizon-testnet.stellar.org/**', async (route) => {
    const url = new URL(route.request().url())
    if (route.request().method() === 'POST' && url.pathname === '/transactions') {
      state.txHash = randomHex()
      return route.fulfill({ json: { hash: state.txHash, successful: true, ledger: 1234567 } })
    }
    if (url.pathname.endsWith('/payments')) {
      return route.fulfill({
        json: {
          _links: links,
          _embedded: {
            records: [
              {
                id: '2',
                type: 'path_payment_strict_receive',
                created_at: '2026-12-08T07:41:00Z',
                transaction_hash: 'b'.repeat(64),
                asset_type: 'credit_alphanum4',
                asset_code: 'USDC',
                asset_issuer: USDC_ISSUER,
                from: address,
                to: address,
                amount: '50.0000000',
              },
              {
                id: '1',
                type: 'create_account',
                created_at: '2026-12-08T07:40:00Z',
                transaction_hash: 'a'.repeat(64),
                funder: 'GAIH3ULLFQ4DGSECF2AR555KZ4KNDGEKN4AFI4SU2M7B43MGK3QJZNSR',
                account: address,
                starting_balance: '10000.0000000',
              },
            ],
          },
        },
      })
    }
    if (url.pathname === `/accounts/${address}`) {
      return route.fulfill({
        json: {
          id: address,
          account_id: address,
          sequence: '4000000000',
          subentry_count: 1,
          thresholds: { low_threshold: 0, med_threshold: 0, high_threshold: 0 },
          flags: { auth_required: false, auth_revocable: false, auth_immutable: false, auth_clawback_enabled: false },
          balances: [
            { balance: '50.0000000', asset_type: 'credit_alphanum4', asset_code: 'USDC', asset_issuer: USDC_ISSUER, limit: '922337203685.4775807' },
            { balance: '9874.3021500', asset_type: 'native' },
          ],
          signers: [{ key: address, weight: 1, type: 'ed25519_public_key' }],
          data: {},
          _links: links,
        },
      })
    }
    return route.fulfill({ status: 404, json: { status: 404, title: 'Resource Missing' } })
  })
  return address
}
