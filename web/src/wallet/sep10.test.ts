// @vitest-environment node
// jsdom has its own Uint8Array, which the SDK’s XDR decoder rejects; browsers are fine.
import { Account, Asset, Keypair, Networks, Operation, TransactionBuilder, WebAuth } from '@stellar/stellar-sdk'
import { describe, expect, it } from 'vitest'
import { readChallenge } from './sep10'

const server = Keypair.random()
const user = Keypair.random()
const HOME = 'localhost:8080'

const challenge = (signer = server, home = HOME, account = user.publicKey(), passphrase = Networks.TESTNET) =>
  WebAuth.buildChallengeTx(signer, account, home, 900, passphrase, home)

const request = (transaction: string, overrides = {}) => ({
  transaction,
  networkPassphrase: Networks.TESTNET,
  serverSigningKey: server.publicKey(),
  homeDomain: HOME,
  ...overrides,
})

/** A challenge-shaped transaction with a real sequence number, signed by the server key. */
function withSequence(seq: string) {
  const tx = new TransactionBuilder(new Account(server.publicKey(), seq), { fee: '100', networkPassphrase: Networks.TESTNET })
    .addOperation(Operation.manageData({ name: `${HOME} auth`, value: 'a'.repeat(64), source: user.publicKey() }))
    .addOperation(Operation.manageData({ name: 'web_auth_domain', value: HOME, source: server.publicKey() }))
    .setTimeout(900)
    .build()
  tx.sign(server)
  return tx.toXDR()
}

describe('SEP-10 challenge validation', () => {
  it('accepts a valid challenge for this account, server key, home domain and testnet', () => {
    const tx = readChallenge(request(challenge()), user.publicKey())
    expect(tx.sequence).toBe('0')
    expect(tx.operations[0]).toMatchObject({ type: 'manageData', name: `${HOME} auth`, source: user.publicKey() })
  })

  it('refuses a challenge signed by a key other than the toml SIGNING_KEY', () => {
    const other = Keypair.random()
    // Built and signed by `other`, but the toml says `server`.
    expect(() => readChallenge(request(challenge(other)), user.publicKey())).toThrow(/Refused to sign/)
  })

  it('refuses a transaction with a non-zero sequence number', () => {
    expect(() => readChallenge(request(withSequence('-1')), user.publicKey())).not.toThrow() // sequence 0 is fine
    expect(() => readChallenge(request(withSequence('41')), user.publicKey())).toThrow(/sequence number should be zero/)
  })

  it('refuses a challenge for another home domain', () => {
    expect(() => readChallenge(request(challenge(server, 'evil.example')), user.publicKey())).toThrow(/home domain/)
  })

  it('refuses a normal payment transaction offered as a challenge', () => {
    // A real payment out of the user's account, even one the server key has signed too.
    const payment = new TransactionBuilder(new Account(user.publicKey(), '123456789'), {
      fee: '100',
      networkPassphrase: Networks.TESTNET,
    })
      .addOperation(Operation.payment({ destination: server.publicKey(), asset: Asset.native(), amount: '500' }))
      .setTimeout(900)
      .build()
    payment.sign(server)
    expect(() => readChallenge(request(payment.toXDR()), user.publicKey())).toThrow(/Refused to sign/)
  })

  it('refuses a challenge for another account or network', () => {
    expect(() => readChallenge(request(challenge()), Keypair.random().publicKey())).toThrow(/another account/)
    const pubnet = challenge(server, HOME, user.publicKey(), Networks.PUBLIC)
    expect(() => readChallenge(request(pubnet, { networkPassphrase: Networks.PUBLIC }), user.publicKey())).toThrow(/testnet/)
    expect(() => readChallenge(request(pubnet), user.publicKey())).toThrow(/Refused to sign/)
  })
})
