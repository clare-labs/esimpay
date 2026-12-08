import { expect, test } from '@playwright/test'
import { expectAccessible, shot } from './helpers'

// Real Stellar testnet and the real backend (make testnet-setup && make dev-backend). Needs network.
const ALLOWED_HOSTS = new Set(['localhost:4173', 'horizon-testnet.stellar.org', 'friendbot.stellar.org'])

test('creates and funds a wallet, tops up USDC and pays for an eSIM on testnet', async ({ page, request }, info) => {
  const requests: { url: string; body: string }[] = []
  const consoleLines: string[] = []
  page.on('request', (r) => requests.push({ url: r.url(), body: r.postData() ?? '' }))
  page.on('console', (m) => consoleLines.push(m.text()))

  await page.goto('/')
  await page.getByRole('button', { name: 'Create test wallet' }).click()
  await expect(page.getByRole('heading', { name: 'Test wallet' })).toBeVisible({ timeout: 120_000 })
  await expect(page.getByTestId('usdc-balance')).toHaveText('0.00', { timeout: 30_000 })
  const address = await page.getByTestId('wallet-address').getAttribute('data-address')
  console.log(`wallet: ${address}`)

  await page.getByRole('button', { name: 'Add 10 test USDC' }).click()
  await expect(page.getByTestId('usdc-balance')).toHaveText('10.00', { timeout: 120_000 })
  await shot(page, info, '01-wallet-home')
  await expectAccessible(page, 'live wallet home')

  const checkout = page.locator('esim-pay-checkout')
  await checkout.getByRole('button', { name: /^Japan/ }).click()
  await checkout.getByRole('button', { name: /^1 GB for 7 days/ }).click()
  await shot(page, info, '02-review')
  await checkout.getByRole('button', { name: /^Pay \d+\.\d+ USDC$/ }).click()
  const sheet = page.getByRole('dialog', { name: 'Confirm payment' })
  await expect(sheet).toBeVisible({ timeout: 30_000 })
  await shot(page, info, '03-confirmation-sheet', false)
  await sheet.getByRole('button', { name: /^Send/ }).click()

  await expect(checkout.getByRole('heading', { name: /Confirming your payment|Payment confirmed/ })).toBeVisible({
    timeout: 60_000,
  })
  await shot(page, info, '04-waiting')
  await expect(
    checkout.getByRole('heading', {
      name: /Payment confirmed|Your eSIM is ready|Your payment was refunded|We couldn’t issue your eSIM/,
    }),
  ).toBeVisible({ timeout: 120_000 })
  const link = checkout.getByRole('link', { name: /View payment/ }).first()
  await expect(link).toHaveAttribute('href', /^https:\/\/stellar\.expert\/explorer\/testnet\/tx\/[0-9a-f]{64}$/)
  await shot(page, info, '05-paid')
  await expectAccessible(page, 'live paid')

  // The order the page paid, checked against the backend and Horizon.
  const stored = await page.evaluate(() => JSON.parse(localStorage.getItem('esim-pay-checkout:order:/api')!))
  console.log(`order id: ${stored.id}`)
  console.log(`payment tx: ${stored.txHash}`)
  const order = await (await request.get(`/api/orders/${stored.id}`)).json()
  expect(['paid', 'fulfilled', 'refunded', 'refund_failed']).toContain(order.status)
  expect(order.payment_tx_hash).toBe(stored.txHash)
  const tx = await (await request.get(`https://horizon-testnet.stellar.org/transactions/${stored.txHash}`)).json()
  expect(tx.successful).toBe(true)
  expect(tx.memo_type).toBe('text')
  expect(tx.memo).toBe(order.memo)
  console.log(`order status: ${order.status}, memo ${order.memo}, Horizon successful: ${tx.successful}`)

  // A plan without the ID-check mark never signs in or touches the KYC server.
  expect(requests.map((r) => r.url).filter((u) => /\/auth\b|\/kyc\/|stellar\.toml/.test(new URL(u).pathname))).toEqual([])

  // Only our hosts were contacted, and the test key's secret never left the browser storage.
  const hosts = [...new Set(requests.map((r) => new URL(r.url).host))].sort()
  console.log(`hosts contacted: ${hosts.join(', ')}`)
  expect(hosts.filter((h) => !ALLOWED_HOSTS.has(h))).toEqual([])
  const secret = await page.evaluate(() => localStorage.getItem('esim-demo-wallet:secret')!)
  expect(secret).toMatch(/^S[A-Z2-7]{55}$/)
  const local = requests.filter((r) => new URL(r.url).host === 'localhost:4173')
  expect(local.filter((r) => r.url.includes(secret) || r.body.includes(secret))).toEqual([])
  expect(requests.filter((r) => r.url.includes(secret) || r.body.includes(secret))).toEqual([])
  expect(consoleLines.filter((l) => l.includes(secret))).toEqual([])
  console.log(`requests: ${requests.length} (${local.length} to localhost); console lines: ${consoleLines.length}; secret found in none`)
})
