import { getNetworkDetails, isConnected, requestAccess, signTransaction } from '@stellar/freighter-api'
import { TransactionBuilder, type Transaction } from '@stellar/stellar-sdk'
import { NETWORK_PASSPHRASE, type Signer } from './stellar'

// Varial is the new name of the Freighter extension; the API package keeps the old name.
const NAME = 'Varial'

export async function freighterInstalled(): Promise<boolean> {
  const res = await isConnected()
  return !res.error && res.isConnected
}

async function assertTestnet() {
  const net = await getNetworkDetails()
  if (net.error) throw new Error(`${NAME} didn’t report its network: ${net.error.message}`)
  if (net.networkPassphrase !== NETWORK_PASSPHRASE) {
    throw new Error(`${NAME} is set to ${net.network || 'another network'}. Switch it to Testnet and try again.`)
  }
}

/** Asks the extension for access and returns the account address. Rejects unless it is on testnet. */
export async function connectFreighter(): Promise<string> {
  const access = await requestAccess()
  if (access.error || !access.address) throw new Error(access.error?.message || `${NAME} didn’t share an account.`)
  await assertTestnet()
  return access.address
}

export function freighterSigner(address: string): Signer {
  return async (tx: Transaction) => {
    if (tx.networkPassphrase !== NETWORK_PASSPHRASE) throw new Error('Refusing to sign a transaction that is not for Stellar testnet.')
    // The person may have switched networks in the extension since connecting.
    await assertTestnet()
    const signed = await signTransaction(tx.toXDR(), { networkPassphrase: NETWORK_PASSPHRASE, address })
    if (signed.error) throw new Error(signed.error.message || `${NAME} didn’t sign the payment.`)
    return TransactionBuilder.fromXDR(signed.signedTxXdr, NETWORK_PASSPHRASE) as Transaction
  }
}
