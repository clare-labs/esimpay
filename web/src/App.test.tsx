import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'

vi.mock('@stellar/freighter-api', () => ({ isConnected: vi.fn().mockResolvedValue({ isConnected: false }) }))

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
