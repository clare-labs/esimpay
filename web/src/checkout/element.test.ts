import { afterEach, expect, it, vi } from 'vitest'
import { accentTokens } from './color'
import { defineCheckout } from './element'
import { formatAmount, formatCountdown, formatData, parseLpa } from './format'

afterEach(() => {
  document.body.replaceChildren()
  vi.unstubAllGlobals()
})

it('renders inside a shadow root and takes pay set before the element was defined', async () => {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('[]')))
  const el = document.createElement('esim-pay-checkout')
  const pay = async () => 'x'
  ;(el as unknown as { pay: unknown }).pay = pay
  el.setAttribute('api-base', '/api')
  el.setAttribute('theme', 'dark')
  el.setAttribute('accent', '#1d4ed8')
  document.body.append(el)
  defineCheckout()

  await vi.waitFor(() => expect(el.shadowRoot?.querySelector('h2')?.textContent).toBe('Where are you travelling?'))
  expect(el.pay).toBe(pay)
  expect(el.shadowRoot!.querySelector('style')).not.toBeNull()
  const root = el.shadowRoot!.querySelector<HTMLElement>('.esim-root')!
  expect(root.dataset.theme).toBe('dark')
  expect(root.style.getPropertyValue('--accent-light')).toBe('#1d4ed8')
  expect(document.head.querySelector('style')).toBeNull()
})

it('keeps a host accent readable in both themes', () => {
  expect(accentTokens('#1d4ed8')).toEqual({
    '--accent-light': '#1d4ed8',
    '--accent-dark': expect.stringMatching(/^#[0-9a-f]{6}$/),
    '--on-accent-light': '#ffffff',
    '--on-accent-dark': '#0f1620',
  })
  // Too light for white text on a light page: darkened, and gets dark text on dark.
  expect(accentTokens('#ffe066')!['--accent-light']).not.toBe('#ffe066')
  expect(accentTokens('red; background: url(x)')).toBeNull()
})

it('formats amounts, data, countdowns and activation strings', () => {
  expect(formatAmount('5.1800000')).toBe('5.18')
  expect(formatAmount('10.0000000')).toBe('10.00')
  expect(formatAmount('0.1234567')).toBe('0.1234567')
  expect(formatData(1024)).toBe('1 GB')
  expect(formatData(512)).toBe('512 MB')
  expect(formatCountdown(61_000)).toBe('1:01')
  expect(formatCountdown(-5)).toBe('0:00')
  expect(parseLpa('LPA:1$smdp.io$ABC-123')).toEqual({ address: 'smdp.io', code: 'ABC-123' })
})
