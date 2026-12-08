import { expect, test, type APIRequestContext, type Page } from '@playwright/test'
import { expectAccessible, shot } from './helpers'

// Pay as you go on real Stellar testnet against the running backend with a balance contract
// (make testnet-setup, contracts/scripts/deploy-testnet.sh, make dev-backend). A fresh wallet deposits,
// the backend charges simulated usage, the wallet ends the plan and gets the rest back.

const PLAN = 'th-payg-15d' // 5 USDC deposit
const HORIZON = 'https://horizon-testnet.stellar.org'

const checkout = (page: Page) => page.locator('esim-pay-checkout')

type Payg = {
  deposit: string
  charged: string
  refunded?: string
  open_tx_hash?: string
  close_tx_hash?: string
  close_reason?: string
  charges: { amount: string; tx_hash: string }[]
}

const stroops = (s: string) => Math.round(Number(s) * 1e7)

async function usdc(request: APIRequestContext, address: string) {
  const account = await (await request.get(`${HORIZON}/accounts/${address}`)).json()
  return stroops(account.balances.find((b: { asset_code?: string }) => b.asset_code === 'USDC').balance)
}

test('deposits for pay as you go, is charged at least twice, ends the plan and gets the rest back', async ({ page, request }, info) => {
  const plans: { id: string; payg?: boolean }[] = await (await request.get('/api/plans')).json()
  test.skip(!plans.some((p) => p.id === PLAN && p.payg), 'the backend lists no pay-as-you-go plans: set BALANCE_CONTRACT_ID or deploy a balance contract')

  await page.goto('/')
  await page.getByRole('button', { name: 'Create test wallet' }).click()
  await expect(page.getByRole('heading', { name: 'Test wallet' })).toBeVisible({ timeout: 120_000 })
  await expect(page.getByTestId('usdc-balance')).toHaveText('0.00', { timeout: 30_000 })
  await page.getByRole('button', { name: 'Add 10 test USDC' }).click()
  await expect(page.getByTestId('usdc-balance')).toHaveText('10.00', { timeout: 120_000 })
  const address = (await page.getByTestId('wallet-address').getAttribute('data-address'))!
  console.log(`wallet: ${address}`)
  let before = 0
  await expect(async () => (before = await usdc(request, address))).toPass({ timeout: 30_000 })

  await checkout(page).getByRole('button', { name: /^Thailand/ }).click()
  await checkout(page).getByRole('button', { name: /^Pay as you go/ }).click()
  await checkout(page).getByRole('button', { name: 'Deposit 5.00 USDC' }).click()
  const sheet = page.getByRole('dialog', { name: 'Confirm deposit' })
  await expect(sheet).toBeVisible({ timeout: 60_000 })
  await sheet.getByRole('button', { name: 'Deposit 5.00 USDC' }).click()
  await expect(checkout(page).getByRole('heading', { name: 'Your eSIM is active' })).toBeVisible({ timeout: 120_000 })

  const stored = await page.evaluate(() => JSON.parse(localStorage.getItem('esim-pay-checkout:order:/api')!))
  console.log(`order id: ${stored.id}`)
  const order = async () => (await (await request.get(`/api/orders/${stored.id}`)).json()) as { status: string; plan_id: string; payg: Payg }

  await expect.poll(async () => (await order()).payg.charges.length, { timeout: 120_000, intervals: [5_000] }).toBeGreaterThanOrEqual(2)
  await expect(checkout(page).getByRole('link', { name: /charge 2/ })).toBeVisible({ timeout: 30_000 })
  await shot(page, info, 'payg-live-active')
  await expectAccessible(page, 'payg live active')

  await checkout(page).getByRole('button', { name: 'End plan and get the rest back' }).click()
  await checkout(page).getByRole('group', { name: 'End this plan now?' }).getByRole('button', { name: 'End plan' }).click()
  await expect(checkout(page).getByRole('heading', { name: 'Your plan ended' })).toBeVisible({ timeout: 120_000 })
  await shot(page, info, 'payg-live-closed')

  const done = await order()
  const p = done.payg
  console.log(`order ${stored.id}: ${done.status} (${p.close_reason}), charged ${p.charged}, returned ${p.refunded}`)
  console.log(`open tx: ${p.open_tx_hash}`)
  p.charges.forEach((c, i) => console.log(`charge ${i + 1} tx: ${c.tx_hash} (${c.amount} USDC)`))
  console.log(`close tx: ${p.close_tx_hash}`)
  expect(done.plan_id).toBe(PLAN)
  expect(done.status).toBe('closed')
  expect(p.close_reason).toBe('ended by user')
  expect(p.charges.length).toBeGreaterThanOrEqual(2)
  const charged = p.charges.reduce((sum, c) => sum + stroops(c.amount), 0)
  expect(stroops(p.charged)).toBe(charged)
  expect(stroops(p.refunded!)).toBe(stroops(p.deposit) - charged)

  // Retried: testnet Horizon sometimes drops a connection.
  await expect(async () => {
    for (const hash of [p.open_tx_hash, ...p.charges.map((c) => c.tx_hash), p.close_tx_hash]) {
      const tx = await (await request.get(`${HORIZON}/transactions/${hash}`)).json()
      expect(tx.successful, hash).toBe(true)
    }
  }).toPass({ timeout: 60_000 })
  // The deposit went out and the rest came back: the wallet is down by exactly the charges.
  let after = 0
  await expect(async () => (after = await usdc(request, address))).toPass({ timeout: 30_000 })
  console.log(`wallet USDC: ${before / 1e7} before, ${after / 1e7} after, ${charged / 1e7} charged`)
  expect(before - after).toBe(charged)
})
