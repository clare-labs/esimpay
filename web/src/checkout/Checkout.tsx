import { useEffect, useMemo, useRef, useState, type CSSProperties } from 'react'
import {
  ApiError,
  createApi,
  depositRequest,
  paymentRequest,
  type DepositFunction,
  TESTNET_PASSPHRASE,
  type Order,
  type OrderStatus,
  type PayFunction,
  type Plan,
  type ShareKycFunction,
  type SignChallengeFunction,
} from './api'
import { accentTokens } from './color'
import { Countries } from './Countries'
import { Identity, SignInError, type Authed, type Session } from './Identity'
import { ErrorBox, Skeleton } from './parts'
import { Plans } from './Plans'
import { Review } from './Review'
import { Status } from './Status'

export type Theme = 'light' | 'dark' | 'auto'

export interface CheckoutProps {
  apiBase: string
  pay?: PayFunction
  /** With `account`, lets pay-as-you-go plans be bought: the wallet deposits into the balance contract. */
  deposit?: DepositFunction
  /** With `account`, lets plans that need an ID check be bought: the wallet signs the SEP-10 challenge. */
  signChallenge?: SignChallengeFunction
  /** Optional: the wallet shares identity details it stores, with the person's consent. */
  shareKyc?: ShareKycFunction
  /** The Stellar account (G...) the wallet signs in with. */
  account?: string
  theme?: Theme
  accent?: string
}

type View =
  | { step: 'countries' }
  | { step: 'plans'; country: string }
  | { step: 'identity'; planId: string; autoStart: boolean }
  | { step: 'review'; planId: string }

interface Stored {
  id: string
  txHash?: string
}

const POLL_MS = 3000
// The watcher may confirm a payment whose ledger closed just before expiry a little after it.
const LATE_CONFIRMATION_MS = 60_000
const STEPS = ['Destination', 'Plan', 'Payment', 'eSIM']
const STEPS_WITH_ID = ['Destination', 'Plan', 'Identity', 'Payment', 'eSIM']
const STEPS_PAYG = ['Destination', 'Plan', 'Deposit', 'eSIM']
const ACCOUNT = /^G[A-Z2-7]{55}$/

// Which plan's identity step is open, so a reload comes back to it. Never the token.
function readIdentityStep(key: string) {
  try {
    return sessionStorage.getItem(key)
  } catch {
    return null
  }
}
function writeIdentityStep(key: string, planId: string | null) {
  try {
    if (planId) sessionStorage.setItem(key, planId)
    else sessionStorage.removeItem(key)
  } catch {
    // Storage blocked: a reload starts over, which is safe.
  }
}

function readStored(key: string): Stored | null {
  try {
    const value = JSON.parse(localStorage.getItem(key) ?? 'null')
    return typeof value?.id === 'string' ? value : null
  } catch {
    return null
  }
}

function writeStored(key: string, value: Stored | null) {
  try {
    if (value) localStorage.setItem(key, JSON.stringify(value))
    else localStorage.removeItem(key)
  } catch {
    // Storage may be blocked (private mode, sandboxed frames); the order just won't survive a reload.
  }
}

const message = (e: unknown) => (e instanceof Error && e.message ? e.message : 'Something went wrong.')

function useNow(active: boolean) {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (!active) return
    const timer = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(timer)
  }, [active])
  return now
}

export function Checkout({ apiBase, pay, deposit, signChallenge, shareKyc, account, theme = 'auto', accent }: CheckoutProps) {
  const api = useMemo(() => createApi(apiBase), [apiBase])
  const storageKey = `esim-pay-checkout:order:${apiBase}`
  const identityKey = `esim-pay-checkout:identity:${apiBase}`
  const kycReady = !!signChallenge && !!account && ACCOUNT.test(account)
  const paygReady = !!deposit && !!account && ACCOUNT.test(account)
  // The SEP-10 token lives in memory only.
  const session = useRef<Session | null>(null)

  const [catalogue, setCatalogue] = useState<{ plans: Plan[] | null; error: string | null }>({ plans: null, error: null })
  const [catalogueLoad, setCatalogueLoad] = useState(0)
  const [view, setView] = useState<View>(() => {
    const planId = readStored(storageKey) ? null : readIdentityStep(identityKey)
    return planId ? { step: 'identity', planId, autoStart: false } : { step: 'countries' }
  })
  const [order, setOrder] = useState<Order | null>(null)
  const [txHash, setTxHash] = useState<string | null>(null)
  const [resume, setResume] = useState<'idle' | 'loading' | 'error'>(() => (readStored(storageKey) ? 'loading' : 'idle'))
  const [resumeError, setResumeError] = useState('')
  const [paying, setPaying] = useState(false)
  const [payError, setPayError] = useState<string | null>(null)
  const [pollError, setPollError] = useState(false)
  const [ending, setEnding] = useState(false)
  const [endError, setEndError] = useState<string | null>(null)

  useEffect(() => {
    let live = true
    api.plans().then(
      (plans) => live && setCatalogue({ plans, error: null }),
      (e) => live && setCatalogue({ plans: null, error: message(e) }),
    )
    return () => {
      live = false
    }
  }, [api, catalogueLoad])

  // Resume an order left open by a reload, so a pending payment is never offered twice.
  useEffect(() => {
    if (resume !== 'loading') return
    const stored = readStored(storageKey)
    if (!stored) return
    let live = true
    api.order(stored.id).then(
      (o) => {
        if (!live) return
        setOrder(o)
        setTxHash(stored.txHash ?? null)
        if (o.status === 'pending' && !stored.txHash) setView({ step: 'review', planId: o.plan_id })
        setResume('idle')
      },
      (e) => {
        if (!live) return
        if (e instanceof ApiError && e.status === 404) {
          writeStored(storageKey, null)
          setResume('idle')
        } else {
          setResumeError(message(e))
          setResume('error')
        }
      },
    )
    return () => {
      live = false
    }
  }, [api, resume, storageKey])

  const now = useNow(order?.status === 'pending' || order?.status === 'expired')
  const expiresAt = order ? Date.parse(order.expires_at) : 0
  const status: OrderStatus | undefined =
    order?.status === 'pending' && !txHash && now >= expiresAt ? 'expired' : order?.status
  const polling =
    !!order &&
    (status === 'pending' ||
      status === 'paid' ||
      status === 'active' ||
      status === 'closing' ||
      (status === 'expired' && !!txHash && now < expiresAt + LATE_CONFIRMATION_MS))
  const orderId = order?.id

  useEffect(() => {
    if (!polling || !orderId) return
    const timer = setInterval(() => {
      api.order(orderId).then(
        (o) => {
          setOrder(o)
          setPollError(false)
        },
        () => setPollError(true),
      )
    }, POLL_MS)
    return () => clearInterval(timer)
  }, [api, orderId, polling])

  const screen =
    resume !== 'idle' ? 'resume' : order && (txHash || status !== 'pending') ? 'status' : view.step
  const screenKey = screen === 'status' ? `status-${status}` : screen

  // Move focus to the new step's heading so keyboard and screen reader users land on it. Not on first render.
  const headingRef = useRef<HTMLHeadingElement>(null)
  const shownKey = useRef(screenKey)
  useEffect(() => {
    if (shownKey.current === screenKey) return
    shownKey.current = screenKey
    headingRef.current?.focus()
  }, [screenKey])

  useEffect(() => writeIdentityStep(identityKey, view.step === 'identity' ? view.planId : null), [identityKey, view])

  async function signIn(): Promise<Session> {
    if (!signChallenge || !account) throw new SignInError('This wallet can’t sign in.')
    const info = session.current?.info ?? (await api.stellarInfo())
    const challenge = await api.challenge(info, account)
    if (challenge.network_passphrase !== TESTNET_PASSPHRASE) throw new Error('eSIM Pay sent a sign-in request for another network.')
    let signed: unknown
    try {
      signed = await signChallenge({
        transaction: challenge.transaction,
        networkPassphrase: challenge.network_passphrase,
        serverSigningKey: info.signingKey,
        homeDomain: info.homeDomain,
      })
    } catch (e) {
      throw new SignInError(message(e))
    }
    if (typeof signed !== 'string' || !signed) throw new SignInError('The wallet did not return a signed sign-in request.')
    const { token } = await api.token(info, signed)
    const fresh = { account, info, token }
    session.current = fresh
    return fresh
  }

  const authed: Authed = async (fn) => {
    const held = session.current
    const current = held && held.account === account ? held : await signIn()
    try {
      return await fn(current)
    } catch (e) {
      if (!(e instanceof ApiError && e.status === 401)) throw e
      // The token expired mid-flow: sign in again, once, without bothering the person with an error.
      session.current = null
      return fn(await signIn())
    }
  }

  function startOver() {
    writeStored(storageKey, null)
    setOrder(null)
    setTxHash(null)
    setPayError(null)
    setPollError(false)
    setEndError(null)
    setResume('idle')
    setView({ step: 'countries' })
  }

  async function handlePay(plan: Plan) {
    if (plan.payg ? !deposit || !paygReady : !pay) return
    setPaying(true)
    setPayError(null)
    let current = order
    try {
      if (!current || current.plan_id !== plan.id) {
        current = plan.kyc_required
          ? await authed((s) => api.createOrder(plan.id, s.token))
          : await api.createOrder(plan.id, undefined, plan.payg ? account : undefined)
        writeStored(storageKey, { id: current.id })
        setOrder(current)
      }
    } catch (e) {
      if (e instanceof ApiError && e.code === 'kyc_required') {
        setView({ step: 'identity', planId: plan.id, autoStart: true })
        setPaying(false)
        return
      }
      setPayError(`The order couldn’t be created. ${message(e)}`)
      setPaying(false)
      return
    }
    try {
      const c = current
      const hash = c.payg ? await deposit!(depositRequest({ ...c, payg: c.payg })) : await pay!(paymentRequest(c))
      if (typeof hash !== 'string' || !/^[0-9a-f]{64}$/i.test(hash)) {
        throw new Error('The wallet did not return a transaction hash.')
      }
      writeStored(storageKey, { id: current.id, txHash: hash })
      setTxHash(hash)
    } catch (e) {
      setPayError(message(e))
    } finally {
      setPaying(false)
    }
  }

  async function endPlan() {
    if (!order) return
    setEnding(true)
    setEndError(null)
    try {
      setOrder(await api.closeOrder(order.id))
    } catch (e) {
      setEndError(message(e))
    } finally {
      setEnding(false)
    }
  }

  const plans = catalogue.plans
  const plan = order ? plans?.find((p) => p.id === order.plan_id) : undefined
  const flowPlanId = screen === 'status' ? order?.plan_id : 'planId' in view ? view.planId : undefined
  const flowPlan = plans?.find((p) => p.id === flowPlanId)
  const steps = flowPlan?.kyc_required ? STEPS_WITH_ID : flowPlan?.payg || order?.payg ? STEPS_PAYG : STEPS
  const payStep = steps.length - 2
  const stepIndex =
    screen === 'countries'
      ? 0
      : screen === 'plans'
        ? 1
        : screen === 'identity'
          ? 2
          : screen === 'review' || status === 'pending' || status === 'paid'
            ? payStep
            : payStep + 1

  const what = order?.payg ? 'Deposit' : 'Payment'
  const announcement =
    screen === 'status'
      ? {
          pending: `${what} sent. Waiting for confirmation on Stellar testnet.`,
          paid: `${what} confirmed. Your eSIM is being issued.`,
          fulfilled: 'Your eSIM is ready.',
          refunded: order?.payg ? 'Your deposit was returned.' : 'Your payment was refunded.',
          refund_failed: 'The eSIM could not be issued and the refund did not go through.',
          expired: 'This order expired.',
          active: 'Your eSIM is active.',
          closing: 'Ending your plan.',
          closed: 'Your plan ended.',
        }[status ?? 'pending']
      : paying
        ? `Waiting for your wallet to approve the ${flowPlan?.payg ? 'deposit' : 'payment'}.`
        : ''

  let body
  if (screen === 'resume') {
    body =
      resume === 'error' ? (
        <ErrorBox title="Your open order didn’t load" message={resumeError} onRetry={() => setResume('loading')}>
          <button type="button" className="link" onClick={startOver}>
            Forget it and start a new order
          </button>
        </ErrorBox>
      ) : (
        <Skeleton rows={2} label="Loading your order" />
      )
  } else if (screen === 'status' && order && status) {
    body = (
      <Status
        order={order}
        status={status}
        plan={plan}
        txHash={txHash}
        pollError={pollError}
        ending={ending}
        endError={endError}
        onEndPlan={endPlan}
        onStartOver={startOver}
        headingRef={headingRef}
      />
    )
  } else if (view.step === 'plans' && plans) {
    body = (
      <Plans
        country={view.country}
        plans={plans}
        onBack={() => setView({ step: 'countries' })}
        kycReady={kycReady}
        paygReady={paygReady}
        onPick={(p) => setView(p.kyc_required ? { step: 'identity', planId: p.id, autoStart: true } : { step: 'review', planId: p.id })}
        headingRef={headingRef}
      />
    )
  } else if (view.step === 'identity') {
    const idPlan = plans?.find((p) => p.id === view.planId)
    body =
      idPlan && kycReady ? (
        <Identity
          api={api}
          plan={idPlan}
          autoStart={view.autoStart}
          authed={authed}
          shareKyc={shareKyc}
          onAccepted={() => setView({ step: 'review', planId: idPlan.id })}
          onBack={() => setView({ step: 'plans', country: idPlan.country })}
          headingRef={headingRef}
        />
      ) : idPlan ? (
        <ErrorBox title="This wallet can’t do identity checks" message="Plans marked “ID check required” can’t be bought here.">
          <button type="button" className="link" onClick={() => setView({ step: 'plans', country: idPlan.country })}>
            Back to plans
          </button>
        </ErrorBox>
      ) : catalogue.error ? (
        <ErrorBox
          title="Plans didn’t load"
          message={catalogue.error}
          onRetry={() => {
            setCatalogue({ plans: null, error: null })
            setCatalogueLoad((n) => n + 1)
          }}
        />
      ) : (
        <Skeleton rows={2} label="Loading your plan" />
      )
  } else if (view.step === 'review') {
    const reviewPlan = plans?.find((p) => p.id === view.planId)
    body = reviewPlan ? (
      <Review
        plan={reviewPlan}
        order={order}
        now={now}
        canPay={reviewPlan.payg ? paygReady : !!pay}
        paying={paying}
        payError={payError}
        onPay={() => handlePay(reviewPlan)}
        onBack={() => {
          // Leaving an unpaid order abandons it; it expires on its own.
          writeStored(storageKey, null)
          setOrder(null)
          setPayError(null)
          setView({ step: 'plans', country: reviewPlan.country })
        }}
        headingRef={headingRef}
      />
    ) : catalogue.error ? (
      <ErrorBox
        title="Plans didn’t load"
        message={catalogue.error}
        onRetry={() => {
          setCatalogue({ plans: null, error: null })
          setCatalogueLoad((n) => n + 1)
        }}
      />
    ) : (
      <Skeleton rows={2} label="Loading your plan" />
    )
  } else {
    body = (
      <Countries
        plans={plans}
        error={catalogue.error}
        onRetry={() => {
          setCatalogue({ plans: null, error: null })
          setCatalogueLoad((n) => n + 1)
        }}
        onPick={(country) => setView({ step: 'plans', country })}
        headingRef={headingRef}
      />
    )
  }

  return (
    <div className="esim-root" data-theme={theme} style={(accent ? accentTokens(accent) : null) as CSSProperties}>
      <div className="checkout">
        <header className="checkout-head">
          <p className="brand">
            <span className="brand-mark" aria-hidden="true" />
            eSIM Pay
          </p>
          <ol className="steps" aria-label="Checkout steps">
            {steps.map((label, i) => (
              <li
                key={label}
                className={i < stepIndex ? 'done' : i === stepIndex ? 'current' : undefined}
                aria-current={i === stepIndex ? 'step' : undefined}
              >
                {label}
              </li>
            ))}
          </ol>
        </header>
        <div className="screen" key={screenKey}>
          {body}
        </div>
        <div className="sr-only" role="status" aria-live="polite">
          {announcement}
        </div>
      </div>
    </div>
  )
}
