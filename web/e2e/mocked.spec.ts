import { expect, test, type Page } from '@playwright/test'
import { decodeQr, expectAccessible, expectNoHorizontalScroll, shot, tabTo } from './helpers'
import { LPA, REFUND_TX, mockApi, mockWallet, type MockOptions } from './mocks'

// The demo wallet against a mocked eSIM Pay API and a mocked Horizon: no network needed.
// Runs once per project (390x844 and 1280x800, light and dark) and saves a screenshot of each state.

async function open(page: Page, options: MockOptions) {
  const state = await mockApi(page, options)
  await mockWallet(page, state)
  await page.goto('/')
  await expect(page.getByTestId('usdc-balance')).toHaveText('50.00')
  return state
}

const checkout = (page: Page) => page.locator('esim-pay-checkout')

async function goToReview(page: Page) {
  await checkout(page).getByRole('button', { name: /^Japan/ }).click()
  await checkout(page).getByRole('button', { name: /^1 GB for 7 days/ }).click()
  await expect(checkout(page).getByRole('heading', { name: 'Review your eSIM' })).toBeVisible()
}

test('buys an eSIM and shows a QR code that decodes to the activation string', async ({ page }, info) => {
  await open(page, { final: 'fulfilled' })
  await expect(page.getByText('Testnet demo')).toBeVisible()
  await expect(checkout(page).getByRole('heading', { name: 'Where are you travelling?' })).toBeVisible()
  await expectNoHorizontalScroll(page)
  await shot(page, info, '01-wallet-home')
  await expectAccessible(page, 'wallet home')

  await checkout(page).getByLabel('Search destinations').fill('viet')
  await expect(checkout(page).getByRole('button', { name: /^Vietnam/ })).toBeVisible()
  await expect(checkout(page).getByRole('button', { name: /^Japan/ })).toHaveCount(0)
  await shot(page, info, '02-country-picker')
  await expectAccessible(page, 'country picker')
  await checkout(page).getByLabel('Search destinations').fill('')

  await checkout(page).getByRole('button', { name: /^Japan/ }).click()
  await expect(checkout(page).getByRole('heading', { name: 'Japan' })).toBeVisible()
  // The demo wallet can sign in and share identity details, so ID-check plans are selectable here.
  await expect(checkout(page).getByRole('button', { name: /20 GB.*ID check required/ })).toBeEnabled()
  await expectNoHorizontalScroll(page)
  await shot(page, info, '03-plan-list')
  await expectAccessible(page, 'plan list')

  await checkout(page).getByRole('button', { name: /^1 GB for 7 days/ }).click()
  await expect(checkout(page).getByRole('button', { name: 'Pay 5.18 USDC' })).toBeEnabled()
  await expectNoHorizontalScroll(page)
  await shot(page, info, '04-review')
  await expectAccessible(page, 'review')

  await checkout(page).getByRole('button', { name: 'Pay 5.18 USDC' }).click()
  const sheet = page.getByRole('dialog', { name: 'Confirm payment' })
  await expect(sheet).toBeVisible()
  await expect(sheet).toContainText('GB35QRA35C5GCI6BXP4XTISOQGCFYVEBVZGYGWKZLCW6SVI2IH367ETA')
  await shot(page, info, '05-confirmation-sheet', false)
  await expectAccessible(page, 'confirmation sheet')

  await sheet.getByRole('button', { name: 'Send 5.18 USDC' }).click()
  await expect(checkout(page).getByRole('heading', { name: 'Confirming your payment' })).toBeVisible()
  await shot(page, info, '06-waiting')
  await expectAccessible(page, 'waiting')

  await expect(checkout(page).getByRole('heading', { name: 'Payment confirmed' })).toBeVisible()
  await expect(checkout(page).getByRole('link', { name: /View payment/ })).toHaveAttribute('href', /stellar\.expert\/explorer\/testnet\/tx\//)
  await shot(page, info, '07-paid')
  await expectAccessible(page, 'paid')

  await expect(checkout(page).getByRole('heading', { name: 'Your eSIM is ready' })).toBeVisible()
  const qr = checkout(page).getByTestId('esim-qr')
  await expect(qr).toHaveAttribute('aria-label', `QR code of the eSIM activation string ${LPA}`)
  expect(await decodeQr(qr)).toBe(LPA)
  await expect(checkout(page).getByText('smdp.example-esim.test', { exact: true })).toBeVisible()
  await expectNoHorizontalScroll(page)
  await shot(page, info, '08-fulfilled-qr')
  await expectAccessible(page, 'fulfilled')
})

test('shows a refund with a link to the refund transaction', async ({ page }, info) => {
  await open(page, { final: 'refunded' })
  await goToReview(page)
  await checkout(page).getByRole('button', { name: 'Pay 5.18 USDC' }).click()
  await page.getByRole('button', { name: 'Send 5.18 USDC' }).click()

  await expect(checkout(page).getByRole('heading', { name: 'Your payment was refunded' })).toBeVisible({ timeout: 20_000 })
  await expect(checkout(page).getByRole('link', { name: /View refund/ })).toHaveAttribute(
    'href',
    `https://stellar.expert/explorer/testnet/tx/${REFUND_TX}`,
  )
  await expectNoHorizontalScroll(page)
  await shot(page, info, '09-refunded')
  await expectAccessible(page, 'refunded')
})

test('stops offering payment once the order expires', async ({ page }, info) => {
  await open(page, { final: 'fulfilled', ttlMs: 6_000 })
  await goToReview(page)
  await checkout(page).getByRole('button', { name: 'Pay 5.18 USDC' }).click()
  // The person declines in the wallet: the checkout says so and keeps the order open.
  await page.getByRole('button', { name: 'Cancel' }).click()
  await expect(checkout(page).getByRole('alert')).toContainText('You cancelled the payment.')
  await expect(checkout(page).getByText('Price held for')).toBeVisible()

  await expect(checkout(page).getByRole('heading', { name: 'This order expired' })).toBeVisible({ timeout: 10_000 })
  await expect(checkout(page).getByRole('button', { name: /^Pay/ })).toHaveCount(0)
  await expect(checkout(page).getByText('Nothing left your wallet.')).toBeVisible()
  await shot(page, info, '10-expired')
  await expectAccessible(page, 'expired')
})

test('resumes the open order after a reload', async ({ page }, info) => {
  test.skip(info.project.name !== 'mobile-light', 'behaviour, not layout: one viewport is enough')
  await open(page, { final: 'fulfilled' })
  await goToReview(page)

  // Pending, not paid yet: back on the same order with its countdown.
  await checkout(page).getByRole('button', { name: 'Pay 5.18 USDC' }).click()
  await page.getByRole('button', { name: 'Cancel' }).click()
  const orderId = await page.evaluate(() => JSON.parse(localStorage.getItem('esim-pay-checkout:order:/api')!).id)
  await page.reload()
  await expect(checkout(page).getByRole('heading', { name: 'Review your eSIM' })).toBeVisible()
  await expect(checkout(page).getByText('Price held for')).toBeVisible()
  await checkout(page).getByText('Payment details').click()
  await expect(checkout(page).getByText(orderId)).toBeVisible()

  // Paid and waiting: a reload shows the wait, never a second Pay button.
  await checkout(page).getByRole('button', { name: 'Pay 5.18 USDC' }).click()
  await page.getByRole('button', { name: 'Send 5.18 USDC' }).click()
  await expect(checkout(page).getByRole('heading', { name: 'Confirming your payment' })).toBeVisible()
  await page.reload()
  await expect(checkout(page).getByRole('heading', { name: /Confirming your payment|Payment confirmed/ })).toBeVisible()
  await expect(checkout(page).getByRole('button', { name: /^Pay/ })).toHaveCount(0)
  await expect(checkout(page).getByRole('heading', { name: 'Your eSIM is ready' })).toBeVisible({ timeout: 15_000 })
})

test('completes a purchase with the keyboard only', async ({ page }, info) => {
  test.skip(info.project.name !== 'desktop-light', 'one keyboard run is enough')
  await open(page, { final: 'fulfilled' })

  await tabTo(page, /^input:Country name$/)
  await page.keyboard.type('Jap')
  await tabTo(page, /^Japan/)
  await page.keyboard.press('Enter')
  await tabTo(page, /^1 GB for 7 days/)
  await page.keyboard.press('Enter')
  await tabTo(page, /^Pay 5\.18 USDC$/)
  await page.keyboard.press('Enter')
  await expect(page.getByRole('dialog', { name: 'Confirm payment' })).toBeVisible()
  await tabTo(page, /^Send 5\.18 USDC$/, 10)
  await page.keyboard.press('Enter')

  await expect(checkout(page).getByRole('heading', { name: 'Your eSIM is ready' })).toBeVisible({ timeout: 15_000 })
  await tabTo(page, /^Copy activation code$/, 20)
})
