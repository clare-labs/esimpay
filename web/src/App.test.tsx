import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { SAMPLE_IDENTITY } from './shared/kyc'

vi.mock('@stellar/freighter-api', () => ({ isConnected: vi.fn().mockResolvedValue({ isConnected: false }) }))

// jsdom has <dialog> but no showModal.
HTMLDialogElement.prototype.showModal ??= function (this: HTMLDialogElement) {
  this.open = true
}

const { App } = await import('./App')
const { defineCheckout } = await import('./checkout/element')

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  localStorage.clear()
})

it('starts as a testnet demo wallet with setup, the embedded checkout and Varial unavailable', async () => {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('[]')))
  defineCheckout()
  render(<App />)

  expect(screen.getByText('Testnet demo')).toBeTruthy()
  expect(screen.getByRole('heading', { name: 'Set up a test wallet' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Create test wallet' })).toBeTruthy()
  const checkout = document.querySelector('esim-pay-checkout')!
  expect(checkout.getAttribute('api-base')).toBe('/api')
  expect(typeof checkout.pay).toBe('function')

  expect(await screen.findByText('Unavailable: the Varial extension isn’t installed in this browser.')).toBeTruthy()
  expect((screen.getByRole('radio', { name: /Varial \(formerly Freighter\)/ }) as HTMLInputElement).disabled).toBe(true)
  expect(screen.queryByRole('button', { name: /Connect Varial/ })).toBeNull()
})

it('rejects a payment request before any wallet exists', async () => {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('[]')))
  defineCheckout()
  render(<App />)
  const pay = document.querySelector('esim-pay-checkout')!.pay!
  await expect(
    pay({ destination: 'G', amount: '1', assetCode: 'USDC', assetIssuer: 'G', memo: 'm', network: 'testnet' }),
  ).rejects.toThrow('Set up the test wallet first.')
})

const IDENTITY = 'esim-demo-wallet:identity'
const requested = (...names: string[]) => names.map((name) => ({ name, description: name }))

it('stores a test identity in this browser, masked until revealed, and edits and deletes it', async () => {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('[]')))
  defineCheckout()
  render(<App />)
  const panel = screen.getByRole('region', { name: 'Identity' })
  expect(within(panel).getByText(/No identity stored/)).toBeTruthy()

  fireEvent.click(within(panel).getByRole('button', { name: 'Fill with sample test identity' }))
  expect(JSON.parse(localStorage.getItem(IDENTITY)!)).toEqual(SAMPLE_IDENTITY)
  expect(within(panel).queryByText('Traveller')).toBeNull()
  expect(within(panel).getAllByText('Hidden')).toHaveLength(7)
  fireEvent.click(within(panel).getByRole('button', { name: 'Show values' }))
  expect(within(panel).getByText('Traveller')).toBeTruthy()

  fireEvent.click(within(panel).getByRole('button', { name: 'Edit' }))
  fireEvent.change(within(panel).getByLabelText('ID number'), { target: { value: '' } })
  fireEvent.change(within(panel).getByLabelText('Country of residence'), { target: { value: 'jpn' } })
  fireEvent.click(within(panel).getByRole('button', { name: 'Save identity' }))
  const { id_number, ...rest } = SAMPLE_IDENTITY
  expect(id_number).toBeTruthy()
  expect(JSON.parse(localStorage.getItem(IDENTITY)!)).toEqual({ ...rest, address_country_code: 'JPN' })

  fireEvent.click(within(panel).getByRole('button', { name: 'Delete identity' }))
  expect(localStorage.getItem(IDENTITY)).toBeNull()
  expect(within(panel).getByText(/No identity stored/)).toBeTruthy()
})

it('consent sheet: share returns only the requested fields the wallet has', async () => {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('[]')))
  localStorage.setItem(IDENTITY, JSON.stringify(SAMPLE_IDENTITY))
  defineCheckout()
  render(<App />)
  const shareKyc = document.querySelector('esim-pay-checkout')!.shareKyc!

  const result = shareKyc({ requested: requested('first_name', 'birth_date', 'photo_id_front'), recipient: 'https://kyc.test/kyc' })
  const sheet = await screen.findByRole('dialog', { name: 'Share your details?' })
  expect(sheet.textContent).toContain('https://kyc.test/kyc')
  expect(sheet.textContent).toContain('First name')
  expect(sheet.textContent).toContain('Test')
  expect(sheet.textContent).toContain('1990-04-23')
  expect(sheet.textContent).not.toContain('Traveller')
  fireEvent.click(within(sheet).getByRole('button', { name: 'Share 2 details' }))
  await expect(result).resolves.toEqual({ first_name: 'Test', birth_date: '1990-04-23' })
  expect(screen.queryByRole('dialog')).toBeNull()
})

it('consent sheet: decline returns null, and a wallet with nothing stored returns null without asking', async () => {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('[]')))
  localStorage.setItem(IDENTITY, JSON.stringify({ first_name: 'Test' }))
  defineCheckout()
  render(<App />)
  const shareKyc = document.querySelector('esim-pay-checkout')!.shareKyc!

  const declined = shareKyc({ requested: requested('first_name', 'last_name'), recipient: 'https://kyc.test/kyc' })
  const sheet = await screen.findByRole('dialog', { name: 'Share your details?' })
  expect(sheet.textContent).toContain('will ask you for: Last name')
  fireEvent.click(within(sheet).getByRole('button', { name: 'Decline' }))
  await expect(declined).resolves.toBeNull()

  await expect(shareKyc({ requested: requested('id_number'), recipient: 'https://kyc.test/kyc' })).resolves.toBeNull()
  expect(screen.queryByRole('dialog')).toBeNull()
})
