import { Keypair } from '@stellar/stellar-sdk'
import { expect, it } from 'vitest'
import type { PaymentRequest } from '../checkout/api'
import { USDC_ISSUER, validateRequest } from './stellar'

const ok: PaymentRequest = {
  destination: Keypair.random().publicKey(),
  amount: '5.1800000',
  assetCode: 'USDC',
  assetIssuer: USDC_ISSUER,
  memo: 'nvezlnaq2fk7v5ut',
  network: 'testnet',
}

it('accepts a testnet USDC request and refuses anything else', () => {
  expect(() => validateRequest(ok)).not.toThrow()
  expect(() => validateRequest({ ...ok, network: 'public' as 'testnet' })).toThrow('only pays on Stellar testnet')
  expect(() => validateRequest({ ...ok, destination: 'GNOTANADDRESS' })).toThrow('not a Stellar address')
  expect(() => validateRequest({ ...ok, amount: '-1' })).toThrow('amount is not valid')
  expect(() => validateRequest({ ...ok, amount: '1.12345678' })).toThrow('amount is not valid')
  expect(() => validateRequest({ ...ok, assetIssuer: Keypair.random().publicKey() })).toThrow('only pays in testnet USDC')
  expect(() => validateRequest({ ...ok, memo: 'x'.repeat(29) })).toThrow('memo is too long')
})
