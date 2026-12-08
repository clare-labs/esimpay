import { Account, Asset, Keypair, Networks, Operation, TransactionBuilder } from '@stellar/stellar-sdk'
import { beforeEach, expect, it, vi } from 'vitest'

const freighter = vi.hoisted(() => ({
  isConnected: vi.fn(),
  requestAccess: vi.fn(),
  getNetworkDetails: vi.fn(),
  signTransaction: vi.fn(),
}))
vi.mock('@stellar/freighter-api', () => freighter)

const { connectFreighter, freighterInstalled, freighterSigner } = await import('./freighter')

const address = Keypair.random().publicKey()
const network = (passphrase: string, name: string) => ({ network: name, networkUrl: '', networkPassphrase: passphrase })

function tx(passphrase = Networks.TESTNET) {
  return new TransactionBuilder(new Account(address, '1'), { fee: '100', networkPassphrase: passphrase })
    .addOperation(Operation.payment({ destination: address, asset: Asset.native(), amount: '1' }))
    .setTimeout(60)
    .build()
}

beforeEach(() => {
  vi.resetAllMocks()
  freighter.requestAccess.mockResolvedValue({ address })
})

it('reports the extension as absent when it is not installed', async () => {
  freighter.isConnected.mockResolvedValue({ isConnected: false })
  expect(await freighterInstalled()).toBe(false)
})

it('refuses to connect when the extension is on another network', async () => {
  freighter.getNetworkDetails.mockResolvedValue(network(Networks.PUBLIC, 'PUBLIC'))
  await expect(connectFreighter()).rejects.toThrow('Varial is set to PUBLIC. Switch it to Testnet and try again.')
})

it('connects on testnet', async () => {
  freighter.getNetworkDetails.mockResolvedValue(network(Networks.TESTNET, 'TESTNET'))
  expect(await connectFreighter()).toBe(address)
})

it('refuses to sign if the extension switched away from testnet', async () => {
  freighter.getNetworkDetails.mockResolvedValue(network(Networks.PUBLIC, 'PUBLIC'))
  await expect(freighterSigner(address)(tx())).rejects.toThrow(/Switch it to Testnet/)
  expect(freighter.signTransaction).not.toHaveBeenCalled()
})

it('refuses to sign a transaction built for another network', async () => {
  freighter.getNetworkDetails.mockResolvedValue(network(Networks.TESTNET, 'TESTNET'))
  await expect(freighterSigner(address)(tx(Networks.PUBLIC))).rejects.toThrow(/not for Stellar testnet/)
  expect(freighter.signTransaction).not.toHaveBeenCalled()
})

it('signs on testnet with the testnet passphrase', async () => {
  freighter.getNetworkDetails.mockResolvedValue(network(Networks.TESTNET, 'TESTNET'))
  const unsigned = tx()
  freighter.signTransaction.mockResolvedValue({ signedTxXdr: unsigned.toXDR(), signerAddress: address })
  const signed = await freighterSigner(address)(unsigned)
  expect(signed.networkPassphrase).toBe(Networks.TESTNET)
  expect(freighter.signTransaction).toHaveBeenCalledWith(unsigned.toXDR(), { networkPassphrase: Networks.TESTNET, address })
})
