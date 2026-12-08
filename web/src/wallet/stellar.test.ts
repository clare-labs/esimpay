// @vitest-environment node
// The XDR codec checks Uint8Array by realm, and jsdom brings its own.
import {
  Account,
  Address,
  Contract,
  Keypair,
  nativeToScVal,
  Networks,
  Operation,
  rpc,
  SorobanDataBuilder,
  TransactionBuilder,
  xdr,
} from '@stellar/stellar-sdk'
import { describe, expect, it } from 'vitest'
import type { DepositRequest, PaymentRequest } from '../checkout/api'
import { checkDepositTx, USDC_ISSUER, validateDeposit, validateRequest } from './stellar'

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

describe('deposit', () => {
  const user = Keypair.random().publicKey()
  const req: DepositRequest = {
    contractId: 'CBEZ65MNDA5MRDFLCWOXW2FCC57UUJRDKX67CKSPIMGKAPTFCEL3KL2B',
    planKey: 'ab'.repeat(32),
    deposit: '10.0000000',
    pricePerMb: '0.0040250',
    expiresAt: new Date(Date.now() + 30 * 86_400_000).toISOString(),
    tokenContractId: 'CBIELTK6YBZJU5UP2WWQEUCYKLPU6AUNZ2BQ4WWFEIE3USCIHMXQDAMA',
    account: user,
    network: 'testnet',
  }
  const i128 = (n: bigint) => nativeToScVal(n, { type: 'i128' })
  const args = (r: DepositRequest, deposit = 100_000_000n, price = 40_250n) => [
    new Address(r.account).toScVal(),
    nativeToScVal(Uint8Array.from(r.planKey.match(/../g)!, (h) => parseInt(h, 16)), { type: 'bytes' }),
    i128(deposit),
    i128(price),
    nativeToScVal(BigInt(Math.floor(Date.parse(r.expiresAt) / 1000)), { type: 'u64' }),
  ]
  /** The InvokeContractArgs of contract.fn(args), as a built transaction carries them. */
  function invokeArgs(contract: string, fn: string, a: xdr.ScVal[]) {
    const built = new TransactionBuilder(new Account(user, '1'), { fee: '100', networkPassphrase: Networks.TESTNET })
      .addOperation(new Contract(contract).call(fn, ...a))
      .setTimeout(300)
      .build()
    const func = (built.operations[0] as Operation.InvokeHostFunction).func
    if (func.type !== 'hostFunctionTypeInvokeContract') throw new Error('not a contract call')
    return { built, args: func.invokeContract }
  }
  const contractFn = (contract: string, fn: string, a: xdr.ScVal[]) =>
    xdr.SorobanAuthorizedFunction.sorobanAuthorizedFunctionTypeContractFn(invokeArgs(contract, fn, a).args)

  /** A transaction as the wallet assembles it from simulation: the call, with the user's auth for it and the token transfer. */
  function tx(opts: { contract?: string; fn?: string; args?: xdr.ScVal[]; transfer?: bigint; extraAuth?: boolean } = {}) {
    const { built, args: call } = invokeArgs(opts.contract ?? req.contractId, opts.fn ?? 'open', opts.args ?? args(req))
    const transfer = new xdr.SorobanAuthorizedInvocation({
      function: contractFn(req.tokenContractId, 'transfer', [
        new Address(user).toScVal(),
        new Address(req.contractId).toScVal(),
        i128(opts.transfer ?? 100_000_000n),
      ]),
      subInvocations: [],
    })
    const auth = [
      new xdr.SorobanAuthorizationEntry({
        credentials: xdr.SorobanCredentials.sorobanCredentialsSourceAccount(),
        rootInvocation: new xdr.SorobanAuthorizedInvocation({
          function: xdr.SorobanAuthorizedFunction.sorobanAuthorizedFunctionTypeContractFn(call),
          subInvocations: [transfer],
        }),
      }),
    ]
    if (opts.extraAuth) {
      auth.push(
        new xdr.SorobanAuthorizationEntry({
          credentials: xdr.SorobanCredentials.sorobanCredentialsSourceAccount(),
          rootInvocation: new xdr.SorobanAuthorizedInvocation({
            function: contractFn(req.tokenContractId, 'approve', [new Address(user).toScVal()]),
            subInvocations: [],
          }),
        }),
      )
    }
    return rpc
      .assembleTransaction(built, {
        id: '1',
        latestLedger: 5,
        transactionData: new SorobanDataBuilder().setResourceFee(30_000).build().toXDR('base64'),
        minResourceFee: '30000',
        results: [{ auth: auth.map((e) => e.toXDR('base64')), xdr: 'AAAAAQ==' }],
      } as unknown as rpc.Api.SimulateTransactionResponse)
      .build()
  }

  it('accepts exactly the open shown to the person', () => {
    expect(() => validateDeposit(req, user)).not.toThrow()
    expect(() => checkDepositTx(tx(), req)).not.toThrow()
  })

  it('refuses a call that is not open', () => {
    expect(() => checkDepositTx(tx({ fn: 'close' }), req)).toThrow('refused to sign')
  })

  it('refuses another contract', () => {
    expect(() => checkDepositTx(tx({ contract: req.tokenContractId }), req)).toThrow('refused to sign')
  })

  it('refuses other amounts', () => {
    expect(() => checkDepositTx(tx({ args: args(req, 100_000_001n) }), req)).toThrow('refused to sign')
    expect(() => checkDepositTx(tx({ args: args(req, 100_000_000n, 40_251n) }), req)).toThrow('refused to sign')
    expect(() => checkDepositTx(tx({ args: args({ ...req, expiresAt: new Date(Date.now() + 86_400_000).toISOString() }) }), req)).toThrow(
      'refused to sign',
    )
    expect(() => checkDepositTx(tx({ transfer: 200_000_000n }), req)).toThrow('authorises more than the deposit')
    expect(() => checkDepositTx(tx({ extraAuth: true }), req)).toThrow('authorises more than the deposit')
  })

  it('refuses a request for another account or network before building anything', () => {
    expect(() => validateDeposit(req, Keypair.random().publicKey())).toThrow('another account')
    expect(() => validateDeposit({ ...req, network: 'public' as 'testnet' }, user)).toThrow('only deposits on Stellar testnet')
    expect(() => validateDeposit({ ...req, contractId: user }, user)).toThrow('contract address is not valid')
    expect(() => validateDeposit({ ...req, deposit: '0' }, user)).toThrow('deposit amount is not valid')
    expect(() => validateDeposit({ ...req, expiresAt: '2020-01-01T00:00:00Z' }, user)).toThrow('end date')
  })
})
