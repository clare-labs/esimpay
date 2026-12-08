import { WebAuth, type Transaction } from '@stellar/stellar-sdk'
import type { ChallengeRequest } from '../checkout/api'
import { NETWORK_PASSPHRASE } from './stellar'

/**
 * Checks a SEP-10 challenge the way a client must before signing it, with the SDK's
 * `WebAuth.readChallengeTx`: signed by the toml's SIGNING_KEY, sequence number 0, only manageData
 * operations, `<homeDomain> auth` as the first key, a matching web_auth_domain and valid time
 * bounds. Then: testnet, and the challenge is for `account`. Anything else (a payment dressed up as
 * a challenge, say) throws with a readable reason and must not be signed.
 */
export function readChallenge(req: ChallengeRequest, account: string): Transaction {
  if (req.networkPassphrase !== NETWORK_PASSPHRASE) throw new Error('This wallet only signs in on Stellar testnet.')
  let read
  try {
    read = WebAuth.readChallengeTx(req.transaction, req.serverSigningKey, NETWORK_PASSPHRASE, req.homeDomain, req.homeDomain)
  } catch (e) {
    const why = e instanceof Error && e.message ? e.message : 'unreadable transaction'
    throw new Error(`Refused to sign: this is not a valid sign-in request (${why}).`, { cause: e })
  }
  if (read.clientAccountID !== account) throw new Error('Refused to sign: the sign-in request is for another account.')
  if (read.memo) throw new Error('Refused to sign: shared-account sign-in is not supported.')
  return read.tx as Transaction
}
