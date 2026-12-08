import type { Page } from '@playwright/test'
import {
  Account,
  Address,
  Keypair,
  nativeToScVal,
  Networks,
  Operation,
  SorobanDataBuilder,
  TransactionBuilder,
  WebAuth,
  xdr,
  type Transaction,
} from '@stellar/stellar-sdk'
import { FIELD_META, KYC_FIELDS, validateField } from '../src/shared/kyc'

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

const SEP = 'http://localhost:4173/mock-sep'
export const KYC_SERVER = `${SEP}/kyc`

/**
 * Stand-ins for the API's stellar.toml, SEP-10 /auth and SEP-12 /kyc/customer, on the page's own
 * origin. Challenges are real ones signed by a throwaway server key, so the wallet's checks run.
 */
export async function mockKyc(page: Page, options: { expireFirstToken?: boolean } = {}) {
  const server = Keypair.random()
  const state = { customer: {} as Record<string, string>, puts: [] as Record<string, string>[], tokens: 0, signIns: 0 }

  await page.route('**/api/.well-known/stellar.toml', (route) =>
    route.fulfill({
      contentType: 'text/plain',
      body: [
        'NETWORK_PASSPHRASE="Test SDF Network ; September 2015"',
        `SIGNING_KEY="${server.publicKey()}"`,
        `WEB_AUTH_ENDPOINT="${SEP}/auth"`,
        `KYC_SERVER="${KYC_SERVER}"`,
      ].join('\n'),
    }),
  )
  await page.route(`${SEP}/auth**`, async (route) => {
    const req = route.request()
    if (req.method() === 'GET') {
      const account = new URL(req.url()).searchParams.get('account')!
      const transaction = WebAuth.buildChallengeTx(server, account, 'localhost:4173', 900, Networks.TESTNET, 'localhost:4173')
      return route.fulfill({ json: { transaction, network_passphrase: Networks.TESTNET } })
    }
    state.signIns++
    return route.fulfill({ json: { token: `mock-token-${++state.tokens}` } })
  })
  await page.route(`${SEP}/kyc/customer`, async (route) => {
    const req = route.request()
    const auth = req.headers()['authorization'] ?? ''
    if (!auth.startsWith('Bearer mock-token-') || (options.expireFirstToken && auth === 'Bearer mock-token-1')) {
      return route.fulfill({ status: 401, json: { error: 'token expired' } })
    }
    if (req.method() === 'PUT') {
      const body = req.postDataJSON() as Record<string, string>
      state.puts.push(body)
      for (const [k, v] of Object.entries(body)) {
        if (!FIELD_META[k]) return route.fulfill({ status: 400, json: { error: `field "${k}" is not collected` } })
        if (validateField(k, v)) return route.fulfill({ status: 400, json: { error: `${k} is not valid` } })
      }
      Object.assign(state.customer, body)
      return route.fulfill({ status: 202, json: { id: 'cust-1' } })
    }
    const fields = Object.fromEntries(
      KYC_FIELDS.filter((n) => !state.customer[n]).map((n) => [
        n,
        { type: n === 'birth_date' ? 'date' : 'string', description: FIELD_META[n].label, choices: FIELD_META[n].choices },
      ]),
    )
    return route.fulfill({ json: Object.keys(fields).length ? { status: 'NEEDS_INFO', fields } : { status: 'ACCEPTED' } })
  })
  return state
}

export const BALANCE_CONTRACT = 'CBEZ65MNDA5MRDFLCWOXW2FCC57UUJRDKX67CKSPIMGKAPTFCEL3KL2B'
const TOKEN_CONTRACT = 'CBIELTK6YBZJU5UP2WWQEUCYKLPU6AUNZ2BQ4WWFEIE3USCIHMXQDAMA'
export const CLOSE_TX = 'c'.repeat(8) + randomHex().slice(8)
const PAYG_PLAN = {
  id: 'jp-payg-30d',
  country: 'JP',
  country_name: 'Japan',
  data_mb: 0,
  validity_days: 30,
  price_usdc: '10.0000000',
  kyc_required: false,
  payg: true,
  price_per_mb_usdc: '0.0040250',
  deposit_usdc: '10.0000000',
}

/**
 * The eSIM Pay API for a pay-as-you-go purchase. After the wallet deposits, each GET of the order
 * moves it on: paid, then active with two charges. Ending the plan makes it closing, then closed.
 */
export async function mockPaygApi(page: Page) {
  const state: {
    order: Record<string, unknown> | null
    account: string
    txHash: string | null
    polls: number
    closedAt: number | null
  } = {
    order: null,
    account: '',
    txHash: null,
    polls: 0,
    closedAt: null, // the poll count when the plan was ended
  }
  const charge = (n: number, ago: number) => ({
    report_id: n,
    mb: 25,
    amount: '0.1006250',
    tx_hash: randomHex(),
    at: new Date(Date.now() - ago).toISOString(),
  })
  await page.route('**/api/plans', (route) => route.fulfill({ json: [...PLANS, PAYG_PLAN] }))
  await page.route('**/api/orders', async (route) => {
    const body = route.request().postDataJSON()
    if (body.plan_id !== PAYG_PLAN.id || !/^G[A-Z2-7]{55}$/.test(body.account)) {
      return route.fulfill({ status: 400, json: { error: 'bad request' } })
    }
    const account: string = (state.account = body.account)
    const now = Date.now()
    state.order = {
      id: randomHex().slice(0, 32),
      plan_id: PAYG_PLAN.id,
      amount_usdc: '10.0000000',
      asset_code: 'USDC',
      asset_issuer: USDC_ISSUER,
      pay_to: MERCHANT,
      memo_type: 'text',
      memo: randomHex().slice(0, 16),
      status: 'pending',
      created_at: new Date(now).toISOString(),
      expires_at: new Date(now + 15 * 60_000).toISOString(),
      payg: {
        contract_id: BALANCE_CONTRACT,
        plan_key: randomHex(),
        account,
        deposit: '10.0000000',
        price_per_mb: '0.0040250',
        expires_at: new Date(now + 30 * 86_400_000).toISOString().replace(/\.\d+Z$/, 'Z'),
        token_contract_id: TOKEN_CONTRACT,
        network_passphrase: Networks.TESTNET,
        usage_simulated: true,
        mb_used: 0,
        charged: '0.0000000',
        remaining: '10.0000000',
        charges: [],
      },
    }
    await route.fulfill({ status: 201, json: state.order })
  })
  await page.route('**/api/orders/*/close', async (route) => {
    state.closedAt = state.polls
    await route.fulfill({ status: 202, json: current() })
  })
  const charges = [charge(1, 40_000), charge(2, 20_000)]
  function current() {
    const o = state.order!
    const payg = o.payg as Record<string, unknown>
    let body: Record<string, unknown> = { ...o }
    if (!state.txHash) return body
    const step = state.polls++
    body = { ...body, status: 'paid', payment_tx_hash: state.txHash, payer: state.account, payg: { ...payg, open_tx_hash: state.txHash } }
    if (step >= 1) {
      body = {
        ...body,
        status: 'active',
        esim: { supplier_order_id: 'sup-2042', iccid: '8981100022233344466', lpa: LPA },
        payg: { ...(body.payg as object), mb_used: 50, charged: '0.2012500', remaining: '9.7987500', charges },
      }
    }
    if (state.closedAt !== null) {
      body = { ...body, status: 'closing', payg: { ...(body.payg as object), close_reason: 'ended by user' } }
      if (step > state.closedAt) {
        body = {
          ...body,
          status: 'closed',
          payg: { ...(body.payg as object), remaining: '0.0000000', refunded: '9.7987500', close_tx_hash: CLOSE_TX },
        }
      }
    }
    return body
  }
  await page.route('**/api/orders/*', async (route) => {
    if (!state.order) return route.fulfill({ status: 404, json: { error: 'order not found' } })
    await route.fulfill({ json: current() })
  })
  return state
}

/**
 * Stellar RPC on testnet, answering simulateTransaction as the balance contract would for open:
 * the user's authorisation of the call and of the USDC transfer into the contract.
 * With `tamper`, the simulation authorises a bigger transfer, which the wallet must refuse.
 */
export async function mockRpc(page: Page, options: { tamper?: boolean } = {}) {
  await page.route('https://soroban-testnet.stellar.org/**', async (route) => {
    const req = route.request().postDataJSON()
    if (req.method !== 'simulateTransaction') return route.fulfill({ json: { jsonrpc: '2.0', id: req.id, error: { code: -32601, message: 'not mocked' } } })
    const tx = TransactionBuilder.fromXDR(req.params.transaction, Networks.TESTNET) as Transaction
    const func = (tx.operations[0] as Operation.InvokeHostFunction).func
    if (func.type !== 'hostFunctionTypeInvokeContract') throw new Error('not a contract call')
    const [user, , deposit] = func.invokeContract.args
    const amount = options.tamper ? nativeToScVal(999_000_000n, { type: 'i128' }) : deposit
    const transfer = new TransactionBuilder(new Account(tx.source, '1'), { fee: '100', networkPassphrase: Networks.TESTNET })
      .addOperation(
        Operation.invokeContractFunction({
          contract: TOKEN_CONTRACT,
          function: 'transfer',
          args: [user, new Address(BALANCE_CONTRACT).toScVal(), amount],
        }),
      )
      .setTimeout(60)
      .build()
    const transferFn = (transfer.operations[0] as Operation.InvokeHostFunction).func
    if (transferFn.type !== 'hostFunctionTypeInvokeContract') throw new Error('not a contract call')
    const auth = new xdr.SorobanAuthorizationEntry({
      credentials: xdr.SorobanCredentials.sorobanCredentialsSourceAccount(),
      rootInvocation: new xdr.SorobanAuthorizedInvocation({
        function: xdr.SorobanAuthorizedFunction.sorobanAuthorizedFunctionTypeContractFn(func.invokeContract),
        subInvocations: [
          new xdr.SorobanAuthorizedInvocation({
            function: xdr.SorobanAuthorizedFunction.sorobanAuthorizedFunctionTypeContractFn(transferFn.invokeContract),
            subInvocations: [],
          }),
        ],
      }),
    })
    await route.fulfill({
      json: {
        jsonrpc: '2.0',
        id: req.id,
        result: {
          latestLedger: 1234567,
          minResourceFee: '184213',
          transactionData: new SorobanDataBuilder().setResourceFee(184_213).build().toXDR('base64'),
          results: [{ auth: [auth.toXDR('base64')], xdr: 'AAAAAQ==' }],
        },
      },
    })
  })
}
