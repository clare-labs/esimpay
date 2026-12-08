import { expect, test } from '@playwright/test'
import { shot } from './helpers'
import { mockApi } from './mocks'

// Loads dist/esim-pay-checkout.js with one script tag into a page with hostile global CSS.
test('the embedded checkout keeps its own styles and leaves the host page alone', async ({ page }, info) => {
  await page.route('**/embed-fixture.html', (route) => route.fulfill({ path: 'e2e/fixtures/embed.html' }))
  const state = await mockApi(page, { final: 'fulfilled' })
  await page.goto('/embed-fixture.html')

  const checkout = page.locator('esim-pay-checkout')
  const heading = checkout.getByRole('heading', { name: 'Where are you travelling?' })
  await expect(heading).toBeVisible()
  await expect(checkout.getByRole('button', { name: /^Japan/ })).toBeVisible()

  const style = (selector: string, root?: 'shadow') =>
    page.evaluate(
      ([sel, inShadow]) => {
        const host = document.querySelector('esim-pay-checkout')!
        const el = (inShadow ? host.shadowRoot! : document).querySelector(sel)!
        const s = getComputedStyle(el)
        return {
          color: s.color,
          fontFamily: s.fontFamily,
          fontSize: s.fontSize,
          textTransform: s.textTransform,
          letterSpacing: s.letterSpacing,
          background: s.backgroundColor,
        }
      },
      [selector, root === 'shadow'] as const,
    )

  // Inside: our font, ink colour, type scale and casing, whatever the host says.
  const inner = await style('h2', 'shadow')
  expect(inner.fontFamily).toMatch(/^"EsimPay Sans"/)
  expect(inner.color).toBe('rgb(23, 32, 51)')
  expect(inner.fontSize).toBe('25px')
  expect(inner.textTransform).toBe('none')
  expect(inner.letterSpacing).not.toBe('3px')
  const row = await style('button.row', 'shadow')
  expect(row.background).toBe('rgb(255, 255, 255)')
  expect(row.color).toBe('rgb(23, 32, 51)')

  // Outside: the host's own rules still apply exactly as written.
  for (const sel of ['#host-title', '#host-text']) {
    const outer = await style(sel)
    expect(outer.color).toBe('rgb(255, 0, 0)')
    expect(outer.fontFamily).toBe('serif')
    expect(outer.textTransform).toBe('uppercase')
    expect(outer.letterSpacing).toBe('3px')
  }
  expect(await page.evaluate(() => document.querySelectorAll('style, link[rel=stylesheet]').length)).toBe(1)

  // And it works: the host's pay function is called and the result shows up.
  await checkout.getByRole('button', { name: /^Japan/ }).click()
  // This host sets only `pay`: no sign-in, so plans that need an ID check stay blocked.
  await expect(checkout.getByRole('button', { name: /20 GB.*ID check required/ })).toBeDisabled()
  await expect(checkout.getByText('which this wallet can’t do yet')).toBeVisible()
  await checkout.getByRole('button', { name: /^1 GB for 7 days/ }).click()
  const pay = checkout.getByRole('button', { name: 'Pay 5.18 USDC' })
  expect((await pay.evaluate((b) => getComputedStyle(b).backgroundColor))).toBe('rgb(11, 110, 102)')
  await shot(page, info, 'embed-host-page')
  state.txHash = '0'.repeat(63) + '1'
  await pay.click()
  await expect(checkout.getByRole('heading', { name: 'Your eSIM is ready' })).toBeVisible({ timeout: 15_000 })
})
