import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import jsQR from 'jsqr'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import type { Order, Plan } from './api'
import { Checkout } from './Checkout'

const API = '/api'
const STORE = `esim-pay-checkout:order:${API}`
const TX = 'a'.repeat(64)
const LPA = 'LPA:1$smdp.example-esim.test$K2-1V3M9Q-8XZ7TP'

const plans: Plan[] = [
  { id: 'jp-1gb-7d', country: 'JP', country_name: 'Japan', data_mb: 1024, validity_days: 7, price_usdc: '5.1800000', kyc_required: false },
  { id: 'jp-20gb-30d', country: 'JP', country_name: 'Japan', data_mb: 20480, validity_days: 30, price_usdc: '36.2300000', kyc_required: true },
  { id: 'vn-2gb-7d', country: 'VN', country_name: 'Vietnam', data_mb: 2048, validity_days: 7, price_usdc: '3.8300000', kyc_required: false },
]

function order(overrides: Partial<Order> = {}): Order {
  return {
    id: 'ord-1',
    plan_id: 'jp-1gb-7d',
    amount_usdc: '5.1800000',
    asset_code: 'USDC',
    asset_issuer: 'GBBD47IF6LWK7P7MDEVSCWR7DPUWV3NY3DTQEVFL4NAT4AQH3ZLLFLA5',
    pay_to: 'GB35QRA35C5GCI6BXP4XTISOQGCFYVEBVZGYGWKZLCW6SVI2IH367ETA',
    memo_type: 'text',
    memo: 'memo123',
    status: 'pending',
    created_at: new Date().toISOString(),
    expires_at: new Date(Date.now() + 15 * 60_000).toISOString(),
    ...overrides,
  }
}

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status })

/** Stubs fetch with a handler per "METHOD path". */
function api(routes: Record<string, () => Response>) {
  const fetchMock = vi.fn(async (url: string, init?: RequestInit) => {
    const key = `${init?.method ?? 'GET'} ${url.replace(API, '')}`
    const route = routes[key]
    if (!route) throw new Error(`unexpected request ${key}`)
    return route()
  })
  vi.stubGlobal('fetch', fetchMock)
  return fetchMock
}

/** Reads the QR's SVG path back into modules and decodes them with jsQR, like a camera would. */
function decodeQr(svg: Element) {
  const size = Number(svg.getAttribute('viewBox')!.split(' ')[2])
  const dark = new Set([...svg.querySelector('path')!.getAttribute('d')!.matchAll(/M(\d+) (\d+)/g)].map((m) => `${m[1]},${m[2]}`))
  const scale = 4
  const px = size * scale
  const data = new Uint8ClampedArray(px * px * 4)
  for (let y = 0; y < px; y++) {
    for (let x = 0; x < px; x++) {
      const v = dark.has(`${Math.floor(x / scale)},${Math.floor(y / scale)}`) ? 0 : 255
      data.set([v, v, v, 255], (y * px + x) * 4)
    }
  }
  return jsQR(data, px, px)?.data
}

beforeEach(() => localStorage.clear())
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

it('lists destinations, filters them, and blocks a plan that needs an ID check', async () => {
  api({ 'GET /plans': () => json(plans) })
  render(<Checkout apiBase={API} pay={vi.fn()} />)

  fireEvent.change(await screen.findByLabelText('Search destinations'), { target: { value: 'viet' } })
  expect(screen.queryByRole('button', { name: /^Japan/ })).toBeNull()
  fireEvent.change(screen.getByLabelText('Search destinations'), { target: { value: '' } })
  fireEvent.click(screen.getByRole('button', { name: /^Japan/ }))

  const kyc = screen.getByRole('button', { name: /^20 GB for 30 days, ID check required/ }) as HTMLButtonElement
  expect(kyc.disabled).toBe(true)
  expect(screen.getByText(/need identity verification, which this wallet can’t do yet/)).toBeTruthy()
  fireEvent.click(kyc)
  expect(screen.queryByRole('heading', { name: 'Review your eSIM' })).toBeNull()

  fireEvent.click(screen.getByRole('button', { name: /^1 GB for 7 days, 5.18 USDC/ }))
  expect(screen.getByRole('heading', { name: 'Review your eSIM' })).toBeTruthy()
})

it('shows an API error with a way to retry', async () => {
  let fail = true
  api({ 'GET /plans': () => (fail ? json({ error: 'internal error' }, 500) : json(plans)) })
  render(<Checkout apiBase={API} pay={vi.fn()} />)

  const alert = await screen.findByRole('alert')
  expect(alert.textContent).toContain('Destinations didn’t load')
  expect(alert.textContent).toContain('eSIM Pay returned an error (internal error).')
  fail = false
  fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
  expect(await screen.findByRole('button', { name: /^Japan/ })).toBeTruthy()
})

it('keeps the order open when the host rejects the payment', async () => {
  api({ 'GET /plans': () => json(plans), 'POST /orders': () => json(order(), 201) })
  const pay = vi.fn().mockRejectedValue(new Error('You cancelled the payment.'))
  render(<Checkout apiBase={API} pay={pay} />)

  fireEvent.click(await screen.findByRole('button', { name: /^Japan/ }))
  fireEvent.click(screen.getByRole('button', { name: /^1 GB for 7 days/ }))
  fireEvent.click(screen.getByRole('button', { name: 'Pay 5.18 USDC' }))

  const alert = await screen.findByRole('alert')
  expect(alert.textContent).toContain('Payment not sent')
  expect(alert.textContent).toContain('You cancelled the payment.')
  expect(pay).toHaveBeenCalledWith({
    destination: 'GB35QRA35C5GCI6BXP4XTISOQGCFYVEBVZGYGWKZLCW6SVI2IH367ETA',
    amount: '5.1800000',
    assetCode: 'USDC',
    assetIssuer: 'GBBD47IF6LWK7P7MDEVSCWR7DPUWV3NY3DTQEVFL4NAT4AQH3ZLLFLA5',
    memo: 'memo123',
    network: 'testnet',
  })
  expect(screen.getByText('Price held for')).toBeTruthy()
  expect((screen.getByRole('button', { name: 'Pay 5.18 USDC' }) as HTMLButtonElement).disabled).toBe(false)
  expect(JSON.parse(localStorage.getItem(STORE)!)).toEqual({ id: 'ord-1' })
})

it('waits for confirmation once the host returns a transaction hash', async () => {
  api({ 'GET /plans': () => json(plans), 'POST /orders': () => json(order(), 201) })
  render(<Checkout apiBase={API} pay={vi.fn().mockResolvedValue(TX)} />)

  fireEvent.click(await screen.findByRole('button', { name: /^Japan/ }))
  fireEvent.click(screen.getByRole('button', { name: /^1 GB for 7 days/ }))
  fireEvent.click(screen.getByRole('button', { name: 'Pay 5.18 USDC' }))

  expect(await screen.findByRole('heading', { name: 'Confirming your payment' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: /^Pay/ })).toBeNull()
  expect(JSON.parse(localStorage.getItem(STORE)!)).toEqual({ id: 'ord-1', txHash: TX })
})

async function resume(o: Order, txHash?: string) {
  localStorage.setItem(STORE, JSON.stringify({ id: o.id, txHash }))
  api({ 'GET /plans': () => json(plans), [`GET /orders/${o.id}`]: () => json(o) })
  render(<Checkout apiBase={API} pay={vi.fn()} />)
}

it('fulfilled: renders a QR code whose payload is esim.lpa, with the activation details', async () => {
  await resume(
    order({
      status: 'fulfilled',
      payment_tx_hash: TX,
      esim: { supplier_order_id: 'sup-1', iccid: '8981100022233344455', lpa: LPA },
    }),
    TX,
  )
  expect(await screen.findByRole('heading', { name: 'Your eSIM is ready' })).toBeTruthy()
  const qr = screen.getByRole('img', { name: `QR code of the eSIM activation string ${LPA}` })
  expect(decodeQr(qr)).toBe(LPA)
  expect(screen.getByText('smdp.example-esim.test')).toBeTruthy()
  expect(screen.getByText('K2-1V3M9Q-8XZ7TP')).toBeTruthy()
  expect(screen.getByText('8981100022233344455')).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Copy activation code' })).toBeTruthy()
  expect(screen.getByRole('heading', { name: 'iPhone' })).toBeTruthy()
  expect(screen.getByRole('heading', { name: 'Android' })).toBeTruthy()
})

it('refunded: says the money went back and links the refund transaction', async () => {
  const refund = 'b'.repeat(64)
  await resume(order({ status: 'refunded', payment_tx_hash: TX, refund_tx_hash: refund }), TX)
  expect(await screen.findByRole('heading', { name: 'Your payment was refunded' })).toBeTruthy()
  expect(screen.getByText(/the full 5.18 USDC went back to the wallet that paid/)).toBeTruthy()
  expect(screen.getByRole('link', { name: /View refund/ }).getAttribute('href')).toBe(
    `https://stellar.expert/explorer/testnet/tx/${refund}`,
  )
  expect(screen.getByRole('link', { name: /View original payment/ }).getAttribute('href')).toContain(TX)
})

it('refund_failed: explains the refund did not go through and how to get the money back', async () => {
  await resume(order({ status: 'refund_failed', payment_tx_hash: TX }), TX)
  expect(await screen.findByRole('heading', { name: 'We couldn’t issue your eSIM' })).toBeTruthy()
  expect(screen.getByText(/automatic refund didn’t go through/)).toBeTruthy()
  expect(screen.getByText(/Contact eSIM Pay support with order number/).textContent).toContain('ord-1')
  expect(screen.getByRole('link', { name: /View payment/ }).getAttribute('href')).toContain(TX)
})

it('expired: no payment is offered after expires_at', async () => {
  await resume(order({ expires_at: new Date(Date.now() + 1200).toISOString() }))
  expect(await screen.findByRole('button', { name: 'Pay 5.18 USDC' })).toBeTruthy()
  expect(await screen.findByRole('heading', { name: 'This order expired' }, { timeout: 4000 })).toBeTruthy()
  expect(screen.queryByRole('button', { name: /^Pay/ })).toBeNull()
  expect(screen.getByText('The price hold ended before a payment was sent. Nothing left your wallet.')).toBeTruthy()
})

it('resumes a pending order after a reload without offering a second payment', async () => {
  await resume(order(), TX)
  expect(await screen.findByRole('heading', { name: 'Confirming your payment' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: /^Pay/ })).toBeNull()
})

it('forgets a stored order the API no longer knows', async () => {
  localStorage.setItem(STORE, JSON.stringify({ id: 'gone' }))
  api({ 'GET /plans': () => json(plans), 'GET /orders/gone': () => json({ error: 'order not found' }, 404) })
  render(<Checkout apiBase={API} pay={vi.fn()} />)
  expect(await screen.findByRole('heading', { name: 'Where are you travelling?' })).toBeTruthy()
  await waitFor(() => expect(localStorage.getItem(STORE)).toBeNull())
})
