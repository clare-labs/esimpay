import { useEffect, useMemo, useRef, useState, type CSSProperties } from 'react'
import { ApiError, createApi, paymentRequest, type Order, type OrderStatus, type PayFunction, type Plan } from './api'
import { accentTokens } from './color'
import { Countries } from './Countries'
import { ErrorBox, Skeleton } from './parts'
import { Plans } from './Plans'
import { Review } from './Review'
import { Status } from './Status'

export type Theme = 'light' | 'dark' | 'auto'

export interface CheckoutProps {
  apiBase: string
  pay?: PayFunction
  theme?: Theme
  accent?: string
}

type View = { step: 'countries' } | { step: 'plans'; country: string } | { step: 'review'; planId: string }

interface Stored {
  id: string
  txHash?: string
}

const POLL_MS = 3000
// The watcher may confirm a payment whose ledger closed just before expiry a little after it.
const LATE_CONFIRMATION_MS = 60_000
const STEPS = ['Destination', 'Plan', 'Payment', 'eSIM']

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

export function Checkout({ apiBase, pay, theme = 'auto', accent }: CheckoutProps) {
  const api = useMemo(() => createApi(apiBase), [apiBase])
  const storageKey = `esim-pay-checkout:order:${apiBase}`

  const [catalogue, setCatalogue] = useState<{ plans: Plan[] | null; error: string | null }>({ plans: null, error: null })
  const [catalogueLoad, setCatalogueLoad] = useState(0)
  const [view, setView] = useState<View>({ step: 'countries' })
  const [order, setOrder] = useState<Order | null>(null)
  const [txHash, setTxHash] = useState<string | null>(null)
  const [resume, setResume] = useState<'idle' | 'loading' | 'error'>(() => (readStored(storageKey) ? 'loading' : 'idle'))
  const [resumeError, setResumeError] = useState('')
  const [paying, setPaying] = useState(false)
  const [payError, setPayError] = useState<string | null>(null)
  const [pollError, setPollError] = useState(false)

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

  function startOver() {
    writeStored(storageKey, null)
    setOrder(null)
    setTxHash(null)
    setPayError(null)
    setPollError(false)
    setResume('idle')
    setView({ step: 'countries' })
  }

  async function handlePay(plan: Plan) {
    if (!pay) return
    setPaying(true)
    setPayError(null)
    let current = order
    try {
      if (!current || current.plan_id !== plan.id) {
        current = await api.createOrder(plan.id)
        writeStored(storageKey, { id: current.id })
        setOrder(current)
      }
    } catch (e) {
      setPayError(`The order couldn’t be created. ${message(e)}`)
      setPaying(false)
      return
    }
    try {
      const hash = await pay(paymentRequest(current))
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

  const plans = catalogue.plans
  const plan = order ? plans?.find((p) => p.id === order.plan_id) : undefined
  const stepIndex =
    screen === 'countries' ? 0 : screen === 'plans' ? 1 : screen === 'review' || status === 'pending' || status === 'paid' ? 2 : 3

  const announcement =
    screen === 'status'
      ? {
          pending: 'Payment sent. Waiting for confirmation on Stellar testnet.',
          paid: 'Payment confirmed. Your eSIM is being issued.',
          fulfilled: 'Your eSIM is ready.',
          refunded: 'Your payment was refunded.',
          refund_failed: 'The eSIM could not be issued and the refund did not go through.',
          expired: 'This order expired.',
        }[status ?? 'pending']
      : paying
        ? 'Waiting for your wallet to approve the payment.'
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
        onPick={(p) => setView({ step: 'review', planId: p.id })}
        headingRef={headingRef}
      />
    )
  } else if (view.step === 'review') {
    const reviewPlan = plans?.find((p) => p.id === view.planId)
    body = reviewPlan ? (
      <Review
        plan={reviewPlan}
        order={order}
        now={now}
        canPay={!!pay}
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
            {STEPS.map((label, i) => (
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
