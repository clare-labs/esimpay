import { expect, test, type Page } from '@playwright/test'
import { Account, Asset, Keypair, Networks, Operation, TransactionBuilder, WebAuth } from '@stellar/stellar-sdk'
import { FIELD_META, KYC_FIELDS, SAMPLE_IDENTITY } from '../src/shared/kyc'
import { expectAccessible, expectNoHorizontalScroll, focusedName, shot, tabTo } from './helpers'
import { KYC_SERVER, mockApi, mockKyc, mockWallet } from './mocks'

// Plans that need an ID check, against mocked SEP-1/10/12 endpoints, the mocked API and Horizon.
// Runs once per project (390x844 and 1280x800, light and dark) and screenshots each new state.

/** Digits to type into a date input for 1990-04-23: Chromium orders its segments by the OS time locale. */
function birthDateKeys() {
  const env = (globalThis as { process?: { env: Record<string, string | undefined> } }).process?.env ?? {}
  const os = (env.LC_ALL || env.LC_TIME || env.LANG || 'en_US').split(/[.@]/)[0].replace('_', '-')
  let locale = 'en-US'
  try {
    locale = Intl.getCanonicalLocales(os)[0]
  } catch {
    // C or POSIX: Chromium falls back to en-US
  }
  const parts = new Intl.DateTimeFormat(locale, { timeZone: 'UTC' }).formatToParts(new Date(Date.UTC(1990, 3, 23)))
  const digits: Record<string, string> = { day: '23', month: '04', year: '1990' }
  return parts.flatMap((p) => (p.type in digits ? [digits[p.type]] : [])).join('')
}

const checkout = (page: Page) => page.locator('esim-pay-checkout')
const formInputs = (page: Page) => checkout(page).locator('.kyc-form').locator('input, select')

async function open(page: Page, options: { identity?: Record<string, string>; expireFirstToken?: boolean } = {}) {
  const state = await mockApi(page, { final: 'fulfilled' })
  await mockWallet(page, state)
  const kyc = await mockKyc(page, options)
  if (options.identity) {
    await page.addInitScript((v) => localStorage.setItem('esim-demo-wallet:identity', v), JSON.stringify(options.identity))
  }
  const urls: string[] = []
  page.on('request', (r) => urls.push(r.url()))
  await page.goto('/')
  await expect(page.getByTestId('usdc-balance')).toHaveText('50.00')
  return { kyc, urls }
}

async function pickIdPlan(page: Page) {
  await checkout(page).getByRole('button', { name: /^Japan/ }).click()
  await checkout(page).getByRole('button', { name: /^20 GB for 30 days.*ID check required/ }).click()
}

async function signIn(page: Page) {
  const sheet = page.getByRole('dialog', { name: 'Sign in to eSIM Pay' })
  await expect(sheet).toBeVisible()
  await sheet.getByRole('button', { name: 'Sign in' }).click()
}

async function payAndFinish(page: Page) {
  await expect(checkout(page).getByRole('heading', { name: 'Review your eSIM' })).toBeVisible()
  await checkout(page).getByRole('button', { name: 'Pay 36.23 USDC' }).click()
  await page.getByRole('button', { name: 'Send 36.23 USDC' }).click()
  await expect(checkout(page).getByRole('heading', { name: 'Your eSIM is ready' })).toBeVisible({ timeout: 15_000 })
}

async function fillForm(page: Page, values: Record<string, string>) {
  for (const [name, value] of Object.entries(values)) {
    const input = checkout(page).locator(`.kyc-form [name="${name}"]`)
    if (FIELD_META[name].input === 'select') await input.selectOption(value)
    else await input.fill(value)
  }
}

test('a stored identity is shared in one tap, with every identity state screenshotted', async ({ page }, info) => {
  const { kyc } = await open(page)
  const panel = page.getByRole('region', { name: 'Identity' })

  await expect(panel.getByText('No identity stored.', { exact: false })).toBeVisible()
  await expectNoHorizontalScroll(page)
  await shot(page, info, '11-identity-empty')
  await expectAccessible(page, 'identity empty')

  await panel.getByRole('button', { name: 'Fill with sample test identity' }).click()
  await expect(panel.locator('.masked')).toHaveCount(7)
  await expect(panel.getByText(SAMPLE_IDENTITY.last_name, { exact: true })).toHaveCount(0)
  await expectNoHorizontalScroll(page)
  await shot(page, info, '12-identity-filled')
  await expectAccessible(page, 'identity filled')
  await panel.getByRole('button', { name: 'Show values' }).click()
  await expect(panel.getByText(SAMPLE_IDENTITY.last_name, { exact: true })).toBeVisible()
  await panel.getByRole('button', { name: 'Hide values' }).click()
  await expect(panel.getByText(SAMPLE_IDENTITY.last_name, { exact: true })).toHaveCount(0)

  await pickIdPlan(page)
  const signInSheet = page.getByRole('dialog', { name: 'Sign in to eSIM Pay' })
  await expect(signInSheet).toContainText('localhost:4173')
  await shot(page, info, '13-sign-in-sheet', false)
  await expectAccessible(page, 'sign-in sheet')
  await signIn(page)

  const consent = page.getByRole('dialog', { name: 'Share your details?' })
  await expect(consent).toBeVisible()
  await expect(consent).toContainText(KYC_SERVER)
  for (const name of KYC_FIELDS) await expect(consent).toContainText(FIELD_META[name].label)
  await expect(consent).toContainText(SAMPLE_IDENTITY.email_address)
  await shot(page, info, '14-consent-sheet', false)
  await expectAccessible(page, 'consent sheet')
  await consent.getByRole('button', { name: 'Share 7 details' }).click()

  await expect(checkout(page).getByRole('heading', { name: 'Your wallet shared your details' })).toBeVisible()
  await expect(checkout(page).getByRole('list', { name: 'Details shared by your wallet' }).getByRole('listitem')).toHaveCount(7)
  await expect(checkout(page).getByRole('listitem').filter({ hasText: SAMPLE_IDENTITY.last_name })).toHaveCount(0)
  await expect(checkout(page).locator('.steps li[aria-current="step"]')).toHaveText('Identity')
  await expectNoHorizontalScroll(page)
  await shot(page, info, '15-shared-confirmation')
  await expectAccessible(page, 'shared confirmation')

  await checkout(page).getByRole('button', { name: 'Continue to payment' }).click()
  await payAndFinish(page)
  expect(kyc.puts).toEqual([SAMPLE_IDENTITY])
})

test('a wallet without an identity gets the form, with a field error', async ({ page }, info) => {
  const { kyc } = await open(page)
  await pickIdPlan(page)
  await signIn(page)

  await expect(checkout(page).getByRole('heading', { name: 'Confirm your identity' })).toBeVisible()
  await expect(page.getByRole('dialog')).toHaveCount(0) // nothing stored: no consent sheet
  await expect(formInputs(page)).toHaveCount(7)
  await expect(checkout(page).getByText('Testnet demo.')).toBeVisible()
  await expectNoHorizontalScroll(page)
  await shot(page, info, '16-kyc-form')
  await expectAccessible(page, 'identity form')

  await fillForm(page, { ...SAMPLE_IDENTITY, birth_date: '2015-06-01' })
  await checkout(page).getByRole('button', { name: 'Confirm identity' }).click()
  const birth = checkout(page).getByLabel('Date of birth')
  await expect(birth).toHaveAttribute('aria-invalid', 'true')
  await expect(birth).toBeFocused()
  await expect(checkout(page).getByText('You must be at least 18 years old.')).toBeVisible()
  expect(kyc.puts).toEqual([])
  await expectNoHorizontalScroll(page)
  await shot(page, info, '17-kyc-form-error')
  await expectAccessible(page, 'identity form with an error')

  await birth.fill(SAMPLE_IDENTITY.birth_date)
  await checkout(page).getByRole('button', { name: 'Confirm identity' }).click()
  await payAndFinish(page)
  expect(kyc.puts).toEqual([SAMPLE_IDENTITY])
})

test('a partial identity is shared and only the missing fields are asked for', async ({ page }, info) => {
  test.skip(info.project.name !== 'mobile-light', 'behaviour, not layout: one viewport is enough')
  const partial = { first_name: 'Test', last_name: 'Traveller', email_address: 'test.traveller@example.com' }
  const { kyc } = await open(page, { identity: partial })
  await pickIdPlan(page)
  await signIn(page)

  const consent = page.getByRole('dialog', { name: 'Share your details?' })
  await expect(consent).toContainText('Not stored in this wallet, so eSIM Pay will ask you for: Date of birth')
  await consent.getByRole('button', { name: 'Share 3 details' }).click()

  await expect(checkout(page).getByRole('heading', { name: 'Add the missing details' })).toBeVisible()
  const names = await formInputs(page).evaluateAll((els) => els.map((e) => e.getAttribute('name')))
  expect(names).toEqual(['birth_date', 'address_country_code', 'id_type', 'id_number'])
  await fillForm(page, { birth_date: '1990-04-23', address_country_code: 'VNM', id_type: 'passport', id_number: 'TEST-0001' })
  await checkout(page).getByRole('button', { name: 'Confirm identity' }).click()
  await expect(checkout(page).getByRole('heading', { name: 'Review your eSIM' })).toBeVisible()
  expect(kyc.puts).toEqual([partial, { birth_date: '1990-04-23', address_country_code: 'VNM', id_type: 'passport', id_number: 'TEST-0001' }])
})

test('declining, cancelling the sign-in and an expired token are all handled', async ({ page }, info) => {
  test.skip(info.project.name !== 'mobile-light', 'behaviour, not layout: one viewport is enough')
  const { kyc } = await open(page, { identity: SAMPLE_IDENTITY, expireFirstToken: true })
  await pickIdPlan(page)

  await page.getByRole('dialog', { name: 'Sign in to eSIM Pay' }).getByRole('button', { name: 'Cancel' }).click()
  await expect(checkout(page).getByRole('alert')).toContainText('You cancelled the sign-in.')
  await checkout(page).getByRole('button', { name: 'Try again' }).click()
  // The first token is refused as expired: the checkout signs in once more without showing an error.
  await signIn(page)
  await signIn(page)
  expect(kyc.signIns).toBe(2)

  await page.getByRole('dialog', { name: 'Share your details?' }).getByRole('button', { name: 'Decline' }).click()
  await expect(checkout(page).getByRole('heading', { name: 'Confirm your identity' })).toBeVisible()
  await expect(formInputs(page)).toHaveCount(7)
  expect(kyc.puts).toEqual([])

  // A reload mid-flow comes back to the identity step, signed out (the token was in memory only).
  await page.reload()
  await expect(checkout(page).getByRole('heading', { name: 'Verify your identity' })).toBeVisible()
  const stored = await page.evaluate(() => JSON.stringify({ ...localStorage }) + JSON.stringify({ ...sessionStorage }))
  expect(stored).not.toContain('mock-token')
})

test('a plan without the ID-check mark never signs in', async ({ page }, info) => {
  test.skip(info.project.name !== 'mobile-light', 'behaviour, not layout: one viewport is enough')
  const { urls } = await open(page, { identity: SAMPLE_IDENTITY })
  await checkout(page).getByRole('button', { name: /^Japan/ }).click()
  await checkout(page).getByRole('button', { name: /^1 GB for 7 days/ }).click()
  await checkout(page).getByRole('button', { name: 'Pay 5.18 USDC' }).click()
  await page.getByRole('button', { name: 'Send 5.18 USDC' }).click()
  await expect(checkout(page).getByRole('heading', { name: 'Your eSIM is ready' })).toBeVisible({ timeout: 15_000 })
  expect(urls.filter((u) => /\/auth|\/kyc|stellar\.toml/.test(u))).toEqual([])
})

test('completes the identity form with the keyboard only', async ({ page }, info) => {
  test.skip(info.project.name !== 'desktop-light', 'one keyboard run is enough')
  const { kyc } = await open(page)

  await tabTo(page, /^input:Country name$/)
  await page.keyboard.type('Jap')
  await tabTo(page, /^Japan/)
  await page.keyboard.press('Enter')
  await tabTo(page, /^20 GB for 30 days/)
  await page.keyboard.press('Enter')
  await expect(page.getByRole('dialog', { name: 'Sign in to eSIM Pay' })).toBeVisible()
  await tabTo(page, /^Sign in$/, 10)
  await page.keyboard.press('Enter')

  await expect(checkout(page).getByRole('heading', { name: 'Confirm your identity' })).toBeVisible()
  await tabTo(page, /^input:First name$/, 10)
  await page.keyboard.type(SAMPLE_IDENTITY.first_name)
  await page.keyboard.press('Tab')
  await page.keyboard.type(SAMPLE_IDENTITY.last_name)
  await page.keyboard.press('Tab')
  expect(await focusedName(page)).toBe('input:Date of birth')
  await page.keyboard.type(birthDateKeys())
  await tabTo(page, /^input:Email$/, 5)
  await page.keyboard.type(SAMPLE_IDENTITY.email_address)
  await page.keyboard.press('Tab')
  await page.keyboard.type('vnm') // upper-cased as you type
  await page.keyboard.press('Tab')
  expect(await focusedName(page)).toBe('select:ID type')
  await page.keyboard.type('Pass') // type-ahead picks Passport
  await page.keyboard.press('Tab')
  await page.keyboard.type(SAMPLE_IDENTITY.id_number)
  await tabTo(page, /^Confirm identity$/, 5)
  await page.keyboard.press('Enter')

  await expect(checkout(page).getByRole('heading', { name: 'Review your eSIM' })).toBeVisible()
  expect(kyc.puts).toEqual([SAMPLE_IDENTITY])
  await tabTo(page, /^Pay 36\.23 USDC$/)
  await page.keyboard.press('Enter')
  await tabTo(page, /^Send 36\.23 USDC$/, 10)
  await page.keyboard.press('Enter')
  await expect(checkout(page).getByRole('heading', { name: 'Your eSIM is ready' })).toBeVisible({ timeout: 15_000 })
})

test('the wallet refuses to sign a payment or a challenge from another server key', async ({ page }, info) => {
  test.skip(info.project.name !== 'mobile-light', 'behaviour, not layout: one viewport is enough')
  await open(page)
  const account = await page.getByTestId('wallet-address').getAttribute('data-address')
  const server = Keypair.random()
  const payment = new TransactionBuilder(new Account(account!, '4000000000'), { fee: '100', networkPassphrase: Networks.TESTNET })
    .addOperation(Operation.payment({ destination: server.publicKey(), asset: Asset.native(), amount: '9000' }))
    .setTimeout(300)
    .build()
  payment.sign(server)
  const otherKey = WebAuth.buildChallengeTx(Keypair.random(), account!, 'localhost:4173', 300, Networks.TESTNET, 'localhost:4173')

  for (const transaction of [payment.toXDR(), otherKey]) {
    const outcome = await page.evaluate(
      ([transaction, serverSigningKey]) =>
        document
          .querySelector('esim-pay-checkout')!
          .signChallenge!({ transaction, serverSigningKey, networkPassphrase: 'Test SDF Network ; September 2015', homeDomain: 'localhost:4173' })
          .then(
            () => 'signed',
            (e: Error) => e.message,
          ),
      [transaction, server.publicKey()] as const,
    )
    expect(outcome).toMatch(/^Refused to sign: this is not a valid sign-in request/)
    await expect(page.getByRole('dialog')).toHaveCount(0)
  }
})
