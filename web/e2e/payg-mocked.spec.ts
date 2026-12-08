import { expect, test, type Page } from '@playwright/test'
import { decodeQr, expectAccessible, expectNoHorizontalScroll, shot } from './helpers'
import { BALANCE_CONTRACT, CLOSE_TX, LPA, mockPaygApi, mockRpc, mockWallet } from './mocks'

// Pay as you go in the demo wallet against a mocked eSIM Pay API, Horizon and Stellar RPC: no
// network needed. Runs once per project (390x844 and 1280x800, light and dark) with a screenshot of each state.

const checkout = (page: Page) => page.locator('esim-pay-checkout')

async function open(page: Page, options: { tamper?: boolean } = {}) {
  const state = await mockPaygApi(page)
  const address = await mockWallet(page, state)
  await mockRpc(page, options)
  await page.goto('/')
  await expect(page.getByTestId('usdc-balance')).toHaveText('50.00')
  await checkout(page).getByRole('button', { name: /^Japan/ }).click()
  return { state, address }
}

async function check(page: Page, name: string) {
  await expectNoHorizontalScroll(page)
  await expectAccessible(page, name)
}

test('deposits for pay as you go, shows simulated usage, ends the plan and shows what came back', async ({ page }, info) => {
  const { state, address } = await open(page)
  const row = checkout(page).getByRole('button', { name: /^Pay as you go/ })
  await expect(row).toBeEnabled()
  await expect(row).toContainText('0.004025 USDC per MB')
  await expect(row).toContainText('10.00 USDC deposit')
  await shot(page, info, 'payg-01-plan-list')
  await check(page, 'payg plan list')

  await row.click()
  await checkout(page).getByRole('button', { name: 'Deposit 10.00 USDC' }).click()
  const sheet = page.getByRole('dialog', { name: 'Confirm deposit' })
  await expect(sheet).toBeVisible()
  await expect(sheet).toContainText('0.004025 USDC per MB')
  await expect(sheet).toContainText('10.00 USDC, the whole deposit')
  await expect(sheet).toContainText('Unused USDC returns to this wallet')
  await expect(sheet).toContainText(BALANCE_CONTRACT)
  expect(state.account).toBe(address)
  await shot(page, info, 'payg-02-deposit-sheet', false)
  await check(page, 'payg deposit sheet')

  await sheet.getByRole('button', { name: 'Deposit 10.00 USDC' }).click()
  await expect(checkout(page).getByRole('heading', { name: 'Your eSIM is active' })).toBeVisible({ timeout: 20_000 })
  expect(await decodeQr(checkout(page).getByTestId('esim-qr'))).toBe(LPA)
  const usage = checkout(page).getByRole('article', { name: 'Usage' })
  await expect(usage).toContainText('Simulated usage')
  await expect(usage).toContainText('50 MB')
  await expect(usage).toContainText('9.79875 USDC')
  await expect(usage.getByRole('link', { name: /charge 2/ })).toHaveAttribute('href', /stellar\.expert\/explorer\/testnet\/tx\/[0-9a-f]{64}$/)
  await shot(page, info, 'payg-03-active-usage')
  await check(page, 'payg active usage')

  await checkout(page).getByRole('button', { name: 'End plan and get the rest back' }).click()
  const confirm = checkout(page).getByRole('group', { name: 'End this plan now?' })
  await expect(confirm).toBeVisible()
  await expect(confirm).toContainText('9.79875 USDC goes back to your wallet')
  await confirm.scrollIntoViewIfNeeded()
  await shot(page, info, 'payg-04-end-plan-confirmation', false)
  await check(page, 'payg end-plan confirmation')

  await confirm.getByRole('button', { name: 'End plan' }).click()
  await expect(checkout(page).getByRole('heading', { name: 'Your plan ended' })).toBeVisible({ timeout: 20_000 })
  await expect(checkout(page).getByText(/You paid 0.20125 USDC for the data you used and 9.79875 USDC went back/)).toBeVisible()
  await expect(checkout(page).getByRole('link', { name: /View the return of the rest/ })).toHaveAttribute('href', new RegExp(`${CLOSE_TX}$`))
  await shot(page, info, 'payg-05-closed')
  await check(page, 'payg closed')

  // A reload comes back to the closed plan.
  await page.reload()
  await expect(checkout(page).getByRole('heading', { name: 'Your plan ended' })).toBeVisible()
})

test('the wallet refuses a simulated deposit that would move more than it shows', async ({ page }, info) => {
  test.skip(info.project.name !== 'mobile-light', 'behaviour, not layout: one viewport is enough')
  const { state } = await open(page, { tamper: true })
  await checkout(page).getByRole('button', { name: /^Pay as you go/ }).click()
  await checkout(page).getByRole('button', { name: 'Deposit 10.00 USDC' }).click()
  await expect(checkout(page).getByRole('alert')).toContainText('The wallet refused to sign')
  await expect(page.getByRole('dialog', { name: 'Confirm deposit' })).toHaveCount(0)
  expect(state.txHash).toBeNull()
})
