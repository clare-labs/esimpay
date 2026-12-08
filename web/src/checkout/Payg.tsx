import { useEffect, useId, useRef, useState, type Ref } from 'react'
import type { Order, OrderStatus, Payg, Plan } from './api'
import { formatAmount, formatData } from './format'
import { CheckIcon } from './icons'
import { ErrorBox, TxLink } from './parts'
import { EsimPass, InstallSteps } from './Status'

const REASONS: Record<string, string> = {
  expired: 'The plan reached its end date.',
  'ended by user': 'You ended the plan.',
  'deposit used up': 'The deposit was used up.',
}
const SHOWN_CHARGES = 5

const usdc = (amount: string) => `${formatAmount(amount)} USDC`
const dateTime = (iso: string) => new Date(iso).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' })
const clock = (iso: string) => new Date(iso).toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit', second: '2-digit' })

/** A pay-as-you-go order once its deposit is in: active, ending, ended, or returned in full. */
export function PaygStatus({ headingRef, ...props }: {
  order: Order & { payg: Payg }
  status: OrderStatus
  plan: Plan | undefined
  pollError: boolean
  ending: boolean
  endError: string | null
  onEndPlan: () => void
  onStartOver: () => void
  headingRef: Ref<HTMLHeadingElement>
}) {
  const { order, status } = props
  const p = order.payg
  const ids = useId()
  const [confirming, setConfirming] = useState(false)
  const confirmRef = useRef<HTMLHeadingElement>(null)
  const endRef = useRef<HTMLButtonElement>(null)
  const wasConfirming = useRef(false)

  // Focus follows the confirmation: onto its question when it opens, back to the button when it closes.
  useEffect(() => {
    if (confirming) confirmRef.current?.focus()
    else if (wasConfirming.current) endRef.current?.focus()
    wasConfirming.current = confirming
  }, [confirming])

  const heading = (text: string) => (
    <h2 id={`${ids}-h`} ref={headingRef} tabIndex={-1}>
      {text}
    </h2>
  )
  const links = (closeLabel: string) => (
    <ul className="links" role="list">
      {p.close_tx_hash && (
        <li>
          <TxLink hash={p.close_tx_hash}>{closeLabel}</TxLink>
        </li>
      )}
      {p.open_tx_hash && (
        <li>
          <TxLink hash={p.open_tx_hash}>View deposit</TxLink>
        </li>
      )}
    </ul>
  )
  const startOver = (label: string) => (
    <button type="button" className="primary" onClick={props.onStartOver}>
      {label}
    </button>
  )

  if (status === 'refunded') {
    const returned = usdc(p.refunded ?? p.deposit)
    return (
      <section aria-labelledby={`${ids}-h`} className="result">
        <span className="result-mark result-mark-neutral" aria-hidden="true">
          <CheckIcon />
        </span>
        {heading('Your deposit was returned')}
        <p className="lede">
          {p.close_reason?.startsWith('deposit rejected')
            ? `The deposit didn’t match this order, so the plan never started and ${returned} went back to your wallet.`
            : `We couldn’t issue an eSIM for this plan, so the full ${returned} deposit went back to your wallet. Nothing was charged.`}
        </p>
        {links('View refund')}
        {startOver('Choose another plan')}
      </section>
    )
  }

  if (status === 'closed') {
    return (
      <section aria-labelledby={`${ids}-h`} className="result">
        <span className="result-mark result-mark-success" aria-hidden="true">
          <CheckIcon />
        </span>
        {heading('Your plan ended')}
        <p className="lede">
          {REASONS[p.close_reason ?? ''] ?? 'The plan is closed.'} You paid {usdc(p.charged)} for the data you used and{' '}
          {usdc(p.refunded ?? '0')} went back to your wallet.
        </p>
        <Usage payg={p} closed />
        {links('View the return of the rest')}
        {startOver('Buy another eSIM')}
      </section>
    )
  }

  const closing = status === 'closing'
  return (
    <section aria-labelledby={`${ids}-h`} className="result" aria-busy={closing}>
      {heading(closing ? 'Ending your plan' : 'Your eSIM is active')}
      <p className="lede">
        {closing
          ? 'eSIM Pay is closing the plan on Stellar testnet. The unused balance goes back to your wallet in a few seconds.'
          : `You pay only for the data you use. The plan ends ${dateTime(p.expires_at)} unless you end it sooner; the unused balance then goes back to your wallet.`}
      </p>
      {closing && (
        <p className="working">
          <span className="spinner" aria-hidden="true" />
          Returning {usdc(p.remaining)} to your wallet
        </p>
      )}
      {!closing && order.esim && <EsimPass esim={order.esim} plan={props.plan} payg />}
      <Usage payg={p} />

      {!closing && !confirming && (
        <button type="button" className="secondary wide" ref={endRef} onClick={() => setConfirming(true)}>
          End plan and get the rest back
        </button>
      )}
      {!closing && confirming && (
        <div className="confirm" role="group" aria-labelledby={`${ids}-c`}>
          <h3 id={`${ids}-c`} ref={confirmRef} tabIndex={-1}>
            End this plan now?
          </h3>
          <p>
            The eSIM stops working and nothing more is charged. {usdc(p.remaining)} goes back to your wallet;{' '}
            {usdc(p.charged)} for the {formatData(p.mb_used)} used stays with eSIM Pay. This can’t be undone.
          </p>
          {props.endError && <ErrorBox title="The plan didn’t end" message={props.endError} />}
          <div className="confirm-actions">
            <button type="button" className="secondary" onClick={() => setConfirming(false)} disabled={props.ending}>
              Keep the plan
            </button>
            <button type="button" className="primary" onClick={props.onEndPlan} disabled={props.ending} aria-busy={props.ending}>
              {props.ending ? 'Ending…' : 'End plan'}
            </button>
          </div>
        </div>
      )}
      {props.pollError && <p className="notice">eSIM Pay can’t be reached right now. Retrying…</p>}
      {!closing && <InstallSteps />}
      {links('View close')}
    </section>
  )
}

function Usage({ payg: p, closed }: { payg: Payg; closed?: boolean }) {
  const ids = useId()
  const deposit = Number(p.deposit)
  const share = deposit > 0 ? Math.min(100, (Number(p.charged) / deposit) * 100) : 0
  const recent = [...p.charges].reverse().slice(0, SHOWN_CHARGES)
  return (
    <article className="usage" aria-labelledby={`${ids}-u`}>
      <div className="usage-head">
        <h3 id={`${ids}-u`}>{closed ? 'Final usage' : 'Usage'}</h3>
        <span className="sim-tag">Simulated usage</span>
      </div>
      <p className="usage-mb">
        <span className="figure">{formatData(p.mb_used)}</span> used
      </p>
      <div className="usage-bar" aria-hidden="true">
        <span style={{ inlineSize: `${share}%` }} />
      </div>
      <dl className="usage-facts">
        <div>
          <dt>Charged</dt>
          <dd>{usdc(p.charged)}</dd>
        </div>
        <div>
          <dt>{closed ? 'Returned' : 'Remaining'}</dt>
          <dd>{usdc(closed ? (p.refunded ?? '0') : p.remaining)}</dd>
        </div>
        <div>
          <dt>Price</dt>
          <dd>{usdc(p.price_per_mb)} per MB</dd>
        </div>
        <div>
          <dt>Deposit</dt>
          <dd>{usdc(p.deposit)}</dd>
        </div>
      </dl>
      {p.usage_simulated && (
        <p className="footnote">
          This test eSIM carries no traffic, so eSIM Pay reports simulated usage at a fixed pace and charges each report on
          Stellar testnet.
        </p>
      )}
      {recent.length > 0 && (
        <>
          <h4 className="charges-title">Charges</h4>
          <ol className="charges" role="list">
            {recent.map((c) => (
              <li key={c.report_id}>
                <span className="charge-what">
                  {formatData(c.mb)} · {usdc(c.amount)}
                </span>
                <time dateTime={c.at}>{clock(c.at)}</time>
                <TxLink hash={c.tx_hash}>
                  View<span className="sr-only"> charge {c.report_id}</span>
                </TxLink>
              </li>
            ))}
          </ol>
          {p.charges.length > SHOWN_CHARGES && (
            <p className="footnote">and {p.charges.length - SHOWN_CHARGES} earlier charges</p>
          )}
        </>
      )}
    </article>
  )
}
