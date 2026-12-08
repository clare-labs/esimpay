import { useCallback, useEffect, useState } from 'react'
import type {
  ChallengeRequest,
  DepositFunction,
  PayFunction,
  PaymentRequest,
  ShareKycFunction,
  SignChallengeFunction,
} from './checkout/api'
import { formatAmount, shortKey } from './checkout/format'
import { ConfirmSheet } from './wallet/ConfirmSheet'
import { ConsentSheet } from './wallet/ConsentSheet'
import { DepositSheet } from './wallet/DepositSheet'
import { forgetIdentity, loadIdentity, pickShared, saveIdentity } from './wallet/identity'
import { IdentityPanel } from './wallet/IdentityPanel'
import { readChallenge } from './wallet/sep10'
import { SignInSheet } from './wallet/SignInSheet'
import { connectFreighter, freighterInstalled, freighterSigner } from './wallet/freighter'
import type { Transaction } from '@stellar/stellar-sdk'
import {
  accountState,
  addUsdcTrustline,
  buyUsdc,
  createKeypair,
  fundWithFriendbot,
  keySigner,
  loadKeypair,
  payRequest,
  prepareDeposit,
  sendDeposit,
  recentActivity,
  validateDeposit,
  validateRequest,
  type AccountState,
  type Activity,
  type PreparedDeposit,
} from './wallet/stellar'

const TOP_UP = '10'
const message = (e: unknown) => (e instanceof Error && e.message ? e.message : 'Something went wrong.')

type Freighter =
  | { state: 'checking' }
  | { state: 'absent' }
  | { state: 'ready'; error?: string }
  | { state: 'connected'; address: string }

interface Pending {
  request: PaymentRequest
  resolve: (hash: string) => void
  reject: (e: Error) => void
}

interface PendingDeposit {
  prepared: PreparedDeposit
  resolve: (hash: string) => void
  reject: (e: Error) => void
}

interface PendingSignIn {
  request: ChallengeRequest
  tx: Transaction
  account: string
  resolve: (signedXdr: string) => void
  reject: (e: Error) => void
}

interface PendingShare {
  recipient: string
  values: Record<string, string>
  missing: string[]
  resolve: (values: Record<string, string> | null) => void
}

export function App() {
  const [keypair, setKeypair] = useState(loadKeypair)
  const [account, setAccount] = useState<AccountState | null>(null)
  const [activity, setActivity] = useState<Activity[] | null>(null)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [busy, setBusy] = useState<{ kind: 'setup' | 'topup'; label: string } | null>(null)
  const [actionError, setActionError] = useState<string | null>(null)
  const [notice, setNotice] = useState('')
  const [freighter, setFreighter] = useState<Freighter>({ state: 'checking' })
  const [signer, setSigner] = useState<'key' | 'freighter'>('key')
  const [pending, setPending] = useState<Pending | null>(null)
  const [pendingDeposit, setPendingDeposit] = useState<PendingDeposit | null>(null)
  const [pendingSignIn, setPendingSignIn] = useState<PendingSignIn | null>(null)
  const [pendingShare, setPendingShare] = useState<PendingShare | null>(null)
  const [identity, setIdentity] = useState(loadIdentity)
  const [reload, setReload] = useState(0)
  const address = keypair?.publicKey() ?? null

  useEffect(() => {
    if (!address) return
    let live = true
    Promise.all([accountState(address), recentActivity(address).catch(() => [])]).then(
      ([state, list]) => {
        if (!live) return
        setAccount(state)
        setActivity(list)
        setLoadError(null)
      },
      (e) => live && setLoadError(`Couldn’t load the wallet from Stellar testnet. ${message(e)}`),
    )
    return () => {
      live = false
    }
  }, [address, reload])

  useEffect(() => {
    freighterInstalled().then(
      (yes) => setFreighter(yes ? { state: 'ready' } : { state: 'absent' }),
      () => setFreighter({ state: 'absent' }),
    )
  }, [])

  const refresh = () => setReload((n) => n + 1)

  async function run(kind: 'setup' | 'topup', label: string, done: string, work: () => Promise<void>) {
    setBusy({ kind, label })
    setActionError(null)
    setNotice('')
    try {
      await work()
      setNotice(done)
    } catch (e) {
      setActionError(message(e))
    } finally {
      setBusy(null)
      refresh()
    }
  }

  function setUp() {
    return run('setup', 'Creating the key', 'Your test wallet is ready.', async () => {
      const kp = keypair ?? createKeypair()
      setKeypair(kp)
      const addr = kp.publicKey()
      let state = await accountState(addr)
      if (!state.exists) {
        setBusy({ kind: 'setup', label: 'Getting test XLM from Friendbot' })
        await fundWithFriendbot(addr)
        state = await accountState(addr)
      }
      if (state.usdc === null) {
        setBusy({ kind: 'setup', label: 'Adding USDC to the wallet' })
        await addUsdcTrustline(addr, keySigner(kp))
      }
    })
  }

  function topUp() {
    if (!keypair) return
    return run('topup', `Buying ${TOP_UP} test USDC`, `Added ${TOP_UP} test USDC.`, async () => {
      await buyUsdc(keypair.publicKey(), keySigner(keypair), TOP_UP)
    })
  }

  async function connect() {
    try {
      const addr = await connectFreighter()
      setFreighter({ state: 'connected', address: addr })
      setSigner('freighter')
    } catch (e) {
      setFreighter({ state: 'ready', error: message(e) })
    }
  }


  const payer =
    signer === 'freighter' && freighter.state === 'connected'
      ? { address: freighter.address, label: 'Varial account', sign: freighterSigner(freighter.address), balance: null }
      : keypair
        ? { address: keypair.publicKey(), label: 'Built-in test key', sign: keySigner(keypair), balance: account?.usdc ?? null }
        : null
  const hasPayer = !!payer
  const payerAddress = payer?.address

  // The checkout calls this; it resolves once the person confirms and the payment is submitted.
  const pay = useCallback<PayFunction>(
    (request) =>
      new Promise((resolve, reject) => {
        try {
          if (!hasPayer) throw new Error('Set up the test wallet first.')
          validateRequest(request)
        } catch (e) {
          reject(e)
          return
        }
        setPending({ request, resolve, reject })
      }),
    [hasPayer],
  )

  async function confirmPayment() {
    if (!pending) return
    try {
      if (!payer) throw new Error('Set up the test wallet before paying.')
      const hash = await payRequest(payer.address, payer.sign, pending.request)
      pending.resolve(hash)
      refresh()
    } catch (e) {
      pending.reject(e instanceof Error ? e : new Error(message(e)))
    } finally {
      setPending(null)
    }
  }

  function cancelPayment() {
    pending?.reject(new Error('You cancelled the payment.'))
    setPending(null)
  }

  // The checkout calls this for a pay-as-you-go plan. The open call is built and simulated first and
  // refused unless it is exactly the deposit shown; the person then confirms it in the sheet.
  const deposit = useCallback<DepositFunction>(
    async (request) => {
      if (!payerAddress) throw new Error('Set up the test wallet first.')
      validateDeposit(request, payerAddress)
      const prepared = await prepareDeposit(request)
      return new Promise((resolve, reject) => setPendingDeposit({ prepared, resolve, reject }))
    },
    [payerAddress],
  )

  async function confirmDeposit() {
    if (!pendingDeposit) return
    try {
      if (!payer || payer.address !== pendingDeposit.prepared.request.account) throw new Error('The signing account changed. Try again.')
      pendingDeposit.resolve(await sendDeposit(pendingDeposit.prepared, payer.sign))
      refresh()
    } catch (e) {
      pendingDeposit.reject(e instanceof Error ? e : new Error(message(e)))
    } finally {
      setPendingDeposit(null)
    }
  }

  function cancelDeposit() {
    pendingDeposit?.reject(new Error('You cancelled the deposit.'))
    setPendingDeposit(null)
  }

  // The checkout calls this to sign in (SEP-10). Anything that is not a valid challenge for this
  // account is refused before the person even sees it.
  const signChallenge = useCallback<SignChallengeFunction>(
    (request) =>
      new Promise((resolve, reject) => {
        let tx: Transaction
        try {
          if (!payerAddress) throw new Error('Set up the test wallet first.')
          tx = readChallenge(request, payerAddress)
        } catch (e) {
          reject(e)
          return
        }
        setPendingSignIn({ request, tx, account: payerAddress, resolve, reject })
      }),
    [payerAddress],
  )

  async function approveSignIn() {
    if (!pendingSignIn) return
    try {
      if (!payer || payer.address !== pendingSignIn.account) throw new Error('The signing account changed. Try again.')
      const signed = await payer.sign(pendingSignIn.tx)
      pendingSignIn.resolve(signed.toXDR())
    } catch (e) {
      pendingSignIn.reject(e instanceof Error ? e : new Error(message(e)))
    } finally {
      setPendingSignIn(null)
    }
  }

  function cancelSignIn() {
    pendingSignIn?.reject(new Error('You cancelled the sign-in.'))
    setPendingSignIn(null)
  }

  // The checkout calls this for identity details. Nothing leaves without the person's consent.
  const shareKyc = useCallback<ShareKycFunction>(
    ({ requested, recipient }) =>
      new Promise((resolve) => {
        const names = Array.isArray(requested) ? requested.map((r) => r?.name).filter((n) => typeof n === 'string') : []
        const values = pickShared(identity, names)
        if (!values) {
          resolve(null)
          return
        }
        setPendingShare({ recipient: String(recipient), values, missing: names.filter((n) => !(n in values)), resolve })
      }),
    [identity],
  )

  function answerShare(share: boolean) {
    pendingShare?.resolve(share ? pendingShare.values : null)
    setPendingShare(null)
  }

  const ready = !!account?.exists && account.usdc !== null

  return (
    <div className="app">
      <header className="topbar">
        <div className="topbar-inner">
          <p className="wordmark">
            <TernMark />
            Tern
          </p>
          <p className="testnet-badge">Testnet demo</p>
        </div>
      </header>

      <main className="layout">
        <section className="panel account" aria-labelledby="account-h">
          {!address || busy?.kind === 'setup' || (account && !ready) ? (
            <div className="setup">
              <h1 id="account-h">{address ? 'Finish setting up your test wallet' : 'Set up a test wallet'}</h1>
              <p className="muted">
                Creates a Stellar testnet key in this browser, gets test XLM from Friendbot and adds USDC to the wallet.
                Test funds have no value.
              </p>
              <button type="button" className="button primary" onClick={setUp} disabled={!!busy} aria-busy={!!busy}>
                {busy ? `${busy.label}…` : address ? 'Finish setup' : 'Create test wallet'}
              </button>
            </div>
          ) : (
            <>
              <div className="account-head">
                <h1 id="account-h">Test wallet</h1>
                {address && <CopyAddress address={address} />}
              </div>
              {account ? (
                <div className="balances">
                  <p className="balance-main">
                    <span className="figure" data-testid="usdc-balance">
                      {formatAmount(account.usdc ?? '0')}
                    </span>{' '}
                    USDC
                  </p>
                  <p className="balance-sub">
                    <span className="figure" data-testid="xlm-balance">
                      {Number(account.xlm).toLocaleString('en-US', { maximumFractionDigits: 2 })}
                    </span>{' '}
                    XLM
                  </p>
                </div>
              ) : loadError ? null : (
                <div className="balances" aria-label="Loading balances">
                  <span className="skeleton-line wide" />
                  <span className="skeleton-line" />
                </div>
              )}
              <div className="account-actions">
                <button
                  type="button"
                  className={`button ${account && Number(account.usdc ?? 0) < 1 ? 'primary' : 'secondary'}`}
                  onClick={topUp}
                  disabled={!!busy || !account}
                  aria-busy={!!busy}
                >
                  {busy ? `${busy.label}…` : `Add ${TOP_UP} test USDC`}
                </button>
                <a
                  className="text-link"
                  href={`https://stellar.expert/explorer/testnet/account/${address}`}
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  View on Stellar Expert<span className="sr-only"> (opens in a new tab)</span>
                </a>
              </div>
              <p className="hint">Swaps test XLM for USDC on the Stellar testnet exchange.</p>
            </>
          )}
          {loadError && (
            <p className="inline-error" role="alert">
              {loadError}{' '}
              <button type="button" className="text-link" onClick={refresh}>
                Try again
              </button>
            </p>
          )}
          {actionError && (
            <p className="inline-error" role="alert">
              {actionError}
            </p>
          )}
          <p className="sr-only" role="status">
            {busy ? `${busy.label}…` : notice}
          </p>
        </section>

        <section className="buy" aria-labelledby="buy-h">
          <h2 id="buy-h" className="section-title">
            Buy eSIM
          </h2>
          <esim-pay-checkout
            api-base="/api"
            theme="auto"
            account={payerAddress}
            pay={pay}
            deposit={deposit}
            signChallenge={signChallenge}
            shareKyc={shareKyc}
          />
        </section>

        <section className="panel signer" aria-labelledby="signer-h">
          <h2 id="signer-h" className="section-title">
            Pay with
          </h2>
          <fieldset className="choices">
            <legend className="sr-only">Account that signs payments</legend>
            <label className="choice">
              <input type="radio" name="signer" checked={signer === 'key'} onChange={() => setSigner('key')} />
              <span>
                <span className="choice-title">Built-in test key</span>
                <span className="choice-sub">Stored in this browser only</span>
              </span>
            </label>
            <label className={`choice ${freighter.state === 'connected' ? '' : 'choice-off'}`}>
              <input
                type="radio"
                name="signer"
                checked={signer === 'freighter'}
                disabled={freighter.state !== 'connected'}
                onChange={() => setSigner('freighter')}
                aria-describedby="freighter-note"
              />
              <span>
                <span className="choice-title">Varial (formerly Freighter)</span>
                <span className="choice-sub" id="freighter-note">
                  {freighter.state === 'checking' && 'Looking for the extension…'}
                  {freighter.state === 'absent' && 'Unavailable: the Varial extension isn’t installed in this browser.'}
                  {freighter.state === 'ready' && (freighter.error ?? 'Extension found. Connect to use it.')}
                  {freighter.state === 'connected' && `Connected: ${shortKey(freighter.address)}`}
                </span>
              </span>
            </label>
          </fieldset>
          {freighter.state === 'ready' && (
            <button type="button" className="button secondary" onClick={connect}>
              Connect Varial (formerly Freighter)
            </button>
          )}
        </section>

        <IdentityPanel
          identity={identity}
          onSave={(next) => setIdentity(saveIdentity(next))}
          onDelete={() => {
            forgetIdentity()
            setIdentity({})
          }}
        />

        <section className="panel activity" aria-labelledby="activity-h">
          <h2 id="activity-h" className="section-title">
            Recent payments
          </h2>
          {!address ? (
            <p className="muted">Payments show up here once the wallet is set up.</p>
          ) : activity === null ? (
            <p className="muted">Loading…</p>
          ) : activity.length === 0 ? (
            <p className="muted">No payments yet.</p>
          ) : (
            <ul className="activity-list">
              {activity.map((a) => (
                <ActivityRow key={a.id} item={a} self={address} />
              ))}
            </ul>
          )}
        </section>
      </main>

      <footer className="footer">
        <p>
          A sample wallet on Stellar testnet showing how a wallet embeds eSIM Pay. Keys stay in this browser. Test funds
          have no value.
        </p>
      </footer>

      {pending && payer && (
        <ConfirmSheet
          request={pending.request}
          from={payer.address}
          fromLabel={payer.label}
          balance={payer.balance}
          onConfirm={confirmPayment}
          onCancel={cancelPayment}
        />
      )}
      {pendingDeposit && payer && (
        <DepositSheet
          request={pendingDeposit.prepared.request}
          feeXlm={pendingDeposit.prepared.feeXlm}
          from={payer.address}
          fromLabel={payer.label}
          balance={payer.balance}
          onConfirm={confirmDeposit}
          onCancel={cancelDeposit}
        />
      )}
      {pendingSignIn && payer && (
        <SignInSheet
          homeDomain={pendingSignIn.request.homeDomain}
          account={pendingSignIn.account}
          accountLabel={payer.label}
          onApprove={approveSignIn}
          onCancel={cancelSignIn}
        />
      )}
      {pendingShare && (
        <ConsentSheet
          recipient={pendingShare.recipient}
          values={pendingShare.values}
          missing={pendingShare.missing}
          onShare={() => answerShare(true)}
          onDecline={() => answerShare(false)}
        />
      )}
    </div>
  )
}

function ActivityRow({ item, self }: { item: Activity; self: string }) {
  const swap = item.counterparty === self
  const title = swap
    ? `Bought ${formatAmount(item.amount)} ${item.asset}`
    : `${item.direction === 'in' ? 'Received' : 'Sent'} ${formatAmount(item.amount)} ${item.asset}`
  const when = new Date(item.at).toLocaleString('en-US', { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' })
  return (
    <li className={`activity-row ${item.direction}`}>
      <svg className="activity-icon" viewBox="0 0 20 20" aria-hidden="true" focusable="false">
        <path
          d={swap ? 'M4 7h11l-3-3M16 13H5l3 3' : item.direction === 'in' ? 'M10 4v11M5 10.5l5 5 5-5' : 'M10 16V5M5 9.5l5-5 5 5'}
        />
      </svg>
      <span className="activity-main">
        <a href={`https://stellar.expert/explorer/testnet/tx/${item.tx}`} target="_blank" rel="noopener noreferrer">
          {title}
          <span className="sr-only"> (opens in a new tab)</span>
        </a>
        <span className="activity-sub">
          {swap ? 'Testnet exchange' : `${item.direction === 'in' ? 'From' : 'To'} ${shortKey(item.counterparty)}`}
          <span aria-hidden="true">, </span>
          <time dateTime={item.at}>{when}</time>
        </span>
      </span>
    </li>
  )
}

function CopyAddress({ address }: { address: string }) {
  const [copied, setCopied] = useState(false)
  return (
    <p className="address-chip" data-testid="wallet-address" data-address={address}>
      <span title={address}>{shortKey(address)}</span>
      <button
        type="button"
        className="text-link"
        onClick={() => navigator.clipboard.writeText(address).then(() => setCopied(true), () => {})}
      >
        {copied ? 'Copied' : 'Copy address'}
      </button>
      <span className="sr-only" role="status">
        {copied ? 'Address copied' : ''}
      </span>
    </p>
  )
}

function TernMark() {
  // A tern in flight: two swept wings meeting at the body.
  return (
    <svg className="tern-mark" viewBox="0 0 32 20" aria-hidden="true" focusable="false">
      <path d="M1 3c5 1 9 4 13 9 1-3 3-5 6-6l11-4c-5 5-9 8-13 10-2 1-4 3-5 6C10 11 6 6 1 3Z" fill="currentColor" />
    </svg>
  )
}
