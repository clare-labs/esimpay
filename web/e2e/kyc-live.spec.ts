import { expect, test, type APIRequestContext, type Page, type TestInfo } from '@playwright/test'
import { Keypair, Networks, WebAuth } from '@stellar/stellar-sdk'
import { KYC_FIELDS } from '../src/shared/kyc'
import { expectAccessible, shot } from './helpers'

// Plans that need an ID check, on real Stellar testnet against the running backend
// (make testnet-setup && make dev-backend). Each test creates and funds a fresh wallet.

const PLAN = 'kr-10gb-30d' // 21.57 USDC, marked kyc_required by the backend
const TOP_UPS = 3 // of 10 test USDC each

// A made-up test person with values distinctive enough to search for in traffic and logs.
const IDENTITY: Record<string, string> = {
  first_name: 'Quillon',
  last_name: 'Brackenridge',
  birth_date: '1987-11-05',
  email_address: 'quillon.brackenridge@example.com',
  address_country_code: 'NZL',
  id_type: 'passport',
  id_number: 'QB-778812',
}

const checkout = (page: Page) => page.locator('esim-pay-checkout')

async function stellarToml(request: APIRequestContext) {
  const text = await (await request.get('/api/.well-known/stellar.toml')).text()
  const get = (k: string) => new RegExp(`^${k}="([^"]*)"`, 'm').exec(text)?.[1] ?? ''
  return { signingKey: get('SIGNING_KEY'), auth: get('WEB_AUTH_ENDPOINT'), kyc: get('KYC_SERVER') }
}

/** Watches traffic and console; collects the SEP-10 token the page receives. */
function watch(page: Page) {
  const requests: { url: string; body: string; headers: string }[] = []
  const consoleLines: string[] = []
  const tokens: string[] = []
  page.on('request', (r) => requests.push({ url: r.url(), body: r.postData() ?? '', headers: JSON.stringify(r.headers()) }))
  page.on('console', (m) => consoleLines.push(m.text()))
  page.on('response', async (r) => {
    if (r.request().method() === 'POST' && new URL(r.url()).pathname === '/auth' && r.ok()) {
      tokens.push((await r.json()).token)
    }
  })
  return { requests, consoleLines, tokens }
}

async function createWallet(page: Page) {
  await page.goto('/')
  await page.getByRole('button', { name: 'Create test wallet' }).click()
  await expect(page.getByRole('heading', { name: 'Test wallet' })).toBeVisible({ timeout: 120_000 })
  await expect(page.getByTestId('usdc-balance')).toHaveText('0.00', { timeout: 30_000 })
  for (let i = 1; i <= TOP_UPS; i++) {
    await page.getByRole('button', { name: 'Add 10 test USDC' }).click()
    await expect(page.getByTestId('usdc-balance')).toHaveText(`${i * 10}.00`, { timeout: 120_000 })
  }
  const address = (await page.getByTestId('wallet-address').getAttribute('data-address'))!
  console.log(`wallet: ${address}`)
  return address
}

async function pickPlan(page: Page) {
  await checkout(page).getByRole('button', { name: /^South Korea/ }).click()
  await checkout(page).getByRole('button', { name: /^10 GB for 30 days.*ID check required/ }).click()
  const sheet = page.getByRole('dialog', { name: 'Sign in to eSIM Pay' })
  await expect(sheet).toBeVisible({ timeout: 30_000 })
  await sheet.getByRole('button', { name: 'Sign in' }).click()
}

async function fill(page: Page, names: string[]) {
  for (const n of names) {
    const input = checkout(page).locator(`.kyc-form [name="${n}"]`)
    if (n === 'id_type') await input.selectOption(IDENTITY[n])
    else await input.fill(IDENTITY[n])
  }
  await checkout(page).getByRole('button', { name: 'Confirm identity' }).click()
}

/** Pays on the review screen, waits for `paid` or later and checks the order against the API and Horizon. */
async function payAndCheck(page: Page, request: APIRequestContext, info: TestInfo, label: string) {
  await expect(checkout(page).getByRole('heading', { name: 'Review your eSIM' })).toBeVisible({ timeout: 30_000 })
  await checkout(page).getByRole('button', { name: /^Pay \d+\.\d+ USDC$/ }).click()
  const sheet = page.getByRole('dialog', { name: 'Confirm payment' })
  await expect(sheet).toBeVisible({ timeout: 30_000 })
  await sheet.getByRole('button', { name: /^Send/ }).click()
  await expect(
    checkout(page).getByRole('heading', {
      name: /Payment confirmed|Your eSIM is ready|Your payment was refunded|We couldn’t issue your eSIM/,
    }),
  ).toBeVisible({ timeout: 120_000 })
  await shot(page, info, `${label}-paid`)

  const stored = await page.evaluate(() => JSON.parse(localStorage.getItem('esim-pay-checkout:order:/api')!))
  console.log(`order id: ${stored.id}`)
  console.log(`payment tx: ${stored.txHash}`)
  const order = await (await request.get(`/api/orders/${stored.id}`)).json()
  expect(['paid', 'fulfilled', 'refunded', 'refund_failed']).toContain(order.status)
  expect(order.plan_id).toBe(PLAN)
  const plans: { id: string; kyc_required: boolean }[] = await (await request.get('/api/plans')).json()
  expect(plans.find((p) => p.id === PLAN)?.kyc_required).toBe(true)
  const tx = await (await request.get(`https://horizon-testnet.stellar.org/transactions/${stored.txHash}`)).json()
  expect(tx.successful).toBe(true)
  console.log(`order status: ${order.status}, plan ${order.plan_id}, Horizon successful: ${tx.successful}`)
  return order
}

/** Signs in from the test itself with the wallet's key and reads the KYC status. */
async function kycStatus(page: Page, request: APIRequestContext) {
  const toml = await stellarToml(request)
  const secret = await page.evaluate(() => localStorage.getItem('esim-demo-wallet:secret')!)
  const kp = Keypair.fromSecret(secret)
  const { transaction } = await (await request.get(`${toml.auth}?account=${kp.publicKey()}`)).json()
  const domain = new URL(toml.auth).host
  const { tx } = WebAuth.readChallengeTx(transaction, toml.signingKey, Networks.TESTNET, domain, domain)
  tx.sign(kp)
  const { token } = await (await request.post(toml.auth, { data: { transaction: tx.toXDR() } })).json()
  const customer = await (await request.get(`${toml.kyc}/customer`, { headers: { Authorization: `Bearer ${token}` } })).json()
  console.log(`kyc status: ${customer.status}, provided: ${Object.keys(customer.provided_fields ?? {}).sort().join(', ')}`)
  return customer
}

/** Identity values only ever went to the KYC server; the token never reached storage. */
async function expectPrivacy(page: Page, w: ReturnType<typeof watch>, request: APIRequestContext) {
  const { kyc } = await stellarToml(request)
  // The three-letter country code and the id_type choice are too short or common to search for.
  const values = Object.entries(IDENTITY)
    .filter(([k]) => k !== 'address_country_code' && k !== 'id_type')
    .flatMap(([, v]) => [v, encodeURIComponent(v)])
  const leaks = w.requests.filter((r) => values.some((v) => r.url.includes(v) || r.body.includes(v) || r.headers.includes(v)))
  expect(leaks.map((r) => r.url).filter((u) => u !== `${kyc}/customer`)).toEqual([])
  expect(w.consoleLines.filter((l) => values.some((v) => l.includes(v)))).toEqual([])
  expect(w.tokens.length).toBeGreaterThan(0)
  const storage = await page.evaluate(() => JSON.stringify({ ...localStorage }) + JSON.stringify({ ...sessionStorage }))
  for (const token of w.tokens) {
    expect(storage).not.toContain(token)
    expect(w.consoleLines.filter((l) => l.includes(token))).toEqual([])
  }
  const hosts = [...new Set(w.requests.map((r) => new URL(r.url).host))].sort()
  console.log(`hosts contacted: ${hosts.join(', ')}`)
  expect(hosts.filter((h) => !['localhost:4173', 'localhost:8080', 'horizon-testnet.stellar.org', 'friendbot.stellar.org'].includes(h))).toEqual([])
  console.log(`requests: ${w.requests.length}, ${leaks.length} carried identity values, all to ${kyc}/customer; token in no storage or console line`)
}

test('(a) a wallet with a saved identity buys an ID-check plan without typing any identity data', async ({ page, request }, info) => {
  const w = watch(page)
  // The wallet already holds the identity before checkout starts.
  await page.addInitScript((v) => localStorage.setItem('esim-demo-wallet:identity', v), JSON.stringify(IDENTITY))
  await createWallet(page)
  let typedIntoIdentity = false
  await page.exposeFunction('__identityTyped', () => (typedIntoIdentity = true))
  await page.evaluate(() =>
    document.querySelector('esim-pay-checkout')!.shadowRoot!.addEventListener(
      'input',
      () => (window as unknown as { __identityTyped: () => void }).__identityTyped(),
      true,
    ),
  )

  await pickPlan(page)
  const consent = page.getByRole('dialog', { name: 'Share your details?' })
  await expect(consent).toBeVisible({ timeout: 30_000 })
  await expect(consent).toContainText(IDENTITY.last_name)
  await consent.getByRole('button', { name: 'Share 7 details' }).click()
  await expect(checkout(page).getByRole('heading', { name: 'Your wallet shared your details' })).toBeVisible({ timeout: 30_000 })
  await shot(page, info, 'kyc-a-shared')
  await expectAccessible(page, 'live shared confirmation')
  await checkout(page).getByRole('button', { name: 'Continue to payment' }).click()

  await payAndCheck(page, request, info, 'kyc-a')
  expect(typedIntoIdentity).toBe(false)
  expect(await checkout(page).locator('.kyc-form').count()).toBe(0)
  const customer = await kycStatus(page, request)
  expect(customer.status).toBe('ACCEPTED')
  expect(Object.keys(customer.provided_fields).sort()).toEqual([...KYC_FIELDS].sort())
  await expectPrivacy(page, w, request)
})

test('(b) a fresh wallet with no identity completes the form and buys the plan', async ({ page, request }, info) => {
  const w = watch(page)
  await createWallet(page)
  await pickPlan(page)
  await expect(checkout(page).getByRole('heading', { name: 'Confirm your identity' })).toBeVisible({ timeout: 30_000 })
  const names = await checkout(page).locator('.kyc-form').locator('input, select').evaluateAll((els) => els.map((e) => e.getAttribute('name')))
  expect(names).toEqual([...KYC_FIELDS])
  await shot(page, info, 'kyc-b-form')
  await fill(page, names as string[])
  await payAndCheck(page, request, info, 'kyc-b')
  expect((await kycStatus(page, request)).status).toBe('ACCEPTED')
  await expectPrivacy(page, w, request)
})

test('(c) a partial identity is shared and only the missing fields are asked for', async ({ page, request }, info) => {
  const w = watch(page)
  await createWallet(page)
  // Save three fields through the wallet's own Identity form.
  const panel = page.getByRole('region', { name: 'Identity' })
  await panel.getByRole('button', { name: 'Enter details' }).click()
  for (const n of ['first_name', 'last_name', 'email_address']) await panel.locator(`[name="${n}"]`).fill(IDENTITY[n])
  await panel.getByRole('button', { name: 'Save identity' }).click()
  await expect(panel.locator('.masked')).toHaveCount(3)

  await pickPlan(page)
  const consent = page.getByRole('dialog', { name: 'Share your details?' })
  await expect(consent).toBeVisible({ timeout: 30_000 })
  await consent.getByRole('button', { name: 'Share 3 details' }).click()
  await expect(checkout(page).getByRole('heading', { name: 'Add the missing details' })).toBeVisible({ timeout: 30_000 })
  const names = await checkout(page).locator('.kyc-form').locator('input, select').evaluateAll((els) => els.map((e) => e.getAttribute('name')))
  expect(names).toEqual(['birth_date', 'address_country_code', 'id_type', 'id_number'])
  await shot(page, info, 'kyc-c-form')
  await fill(page, names as string[])
  await payAndCheck(page, request, info, 'kyc-c')
  expect((await kycStatus(page, request)).status).toBe('ACCEPTED')
  await expectPrivacy(page, w, request)
})
