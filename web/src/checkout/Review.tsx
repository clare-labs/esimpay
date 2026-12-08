import { useId, type Ref } from 'react'
import type { Order, Plan } from './api'
import { Flag } from './Flag'
import { formatAmount, formatCountdown, formatData, formatDays } from './format'
import { ClockIcon } from './icons'
import { BackButton, ErrorBox } from './parts'

export function Review({ headingRef, ...props }: {
  plan: Plan
  order: Order | null
  now: number
  canPay: boolean
  paying: boolean
  payError: string | null
  onPay: () => void
  onBack: () => void
  headingRef: Ref<HTMLHeadingElement>
}) {
  const { plan, order } = props
  const ids = useId()
  const amount = formatAmount(order?.amount_usdc ?? plan.price_usdc)
  const left = order ? Date.parse(order.expires_at) - props.now : 0

  return (
    <section aria-labelledby={`${ids}-h`}>
      <BackButton onClick={props.onBack} disabled={props.paying}>
        Plans
      </BackButton>
      <h2 id={`${ids}-h`} ref={headingRef} tabIndex={-1}>
        Review your eSIM
      </h2>

      <article className="ticket" aria-label="Order summary">
        <div className="ticket-main">
          <div className="ticket-route">
            <Flag country={plan.country} size="lg" />
            <div>
              <p className="ticket-country">{plan.country_name}</p>
              <p className="ticket-sub">Prepaid eSIM data</p>
            </div>
          </div>
          <dl className="ticket-facts">
            <div>
              <dt>Data</dt>
              <dd className="figure">{formatData(plan.data_mb)}</dd>
            </div>
            <div>
              <dt>Valid for</dt>
              <dd className="figure">{formatDays(plan.validity_days)}</dd>
            </div>
          </dl>
        </div>
        <div className="ticket-stub">
          <dl className="ticket-total">
            <div>
              <dt>Total</dt>
              <dd>
                <span className="figure">{amount}</span> USDC
              </dd>
            </div>
            <div>
              <dt>Network</dt>
              <dd>Stellar testnet</dd>
            </div>
          </dl>
          {order && (
            <p className={`hold ${left < 60_000 ? 'hold-short' : ''}`}>
              <ClockIcon />
              <span>
                Price held for <time dateTime={order.expires_at}>{formatCountdown(left)}</time>
              </span>
            </p>
          )}
        </div>
      </article>

      {props.payError && <ErrorBox title="Payment not sent" message={props.payError} />}
      {!props.canPay && (
        <p className="notice">This wallet hasn’t connected payments yet, so the order can’t be paid from here.</p>
      )}

      <button
        type="button"
        className="primary"
        onClick={props.onPay}
        disabled={!props.canPay || props.paying}
        aria-busy={props.paying}
      >
        {props.paying ? 'Waiting for your wallet…' : `Pay ${amount} USDC`}
      </button>
      <p className="footnote center">
        {order
          ? 'Your wallet shows the exact amount and memo before anything is sent.'
          : 'Starting the payment holds this price for a limited time.'}
      </p>

      {order && (
        <details className="pay-details">
          <summary>Payment details</summary>
          <dl>
            <div>
              <dt>Pay to</dt>
              <dd className="mono-ish">{order.pay_to}</dd>
            </div>
            <div>
              <dt>Memo</dt>
              <dd className="mono-ish">{order.memo}</dd>
            </div>
            <div>
              <dt>Order</dt>
              <dd className="mono-ish">{order.id}</dd>
            </div>
          </dl>
        </details>
      )}
    </section>
  )
}
