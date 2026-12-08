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
  const payg = !!plan.payg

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
              <p className="ticket-sub">{payg ? 'Pay-as-you-go eSIM data' : 'Prepaid eSIM data'}</p>
            </div>
          </div>
          <dl className="ticket-facts">
            {payg ? (
              <div>
                <dt>Price</dt>
                <dd className="payg-price">
                  <span className="figure">{formatAmount(plan.price_per_mb_usdc ?? '0')}</span> USDC per MB
                </dd>
              </div>
            ) : (
              <div>
                <dt>Data</dt>
                <dd className="figure">{formatData(plan.data_mb)}</dd>
              </div>
            )}
            <div>
              <dt>{payg ? 'Up to' : 'Valid for'}</dt>
              <dd className="figure">{formatDays(plan.validity_days)}</dd>
            </div>
          </dl>
        </div>
        <div className="ticket-stub">
          <dl className="ticket-total">
            <div>
              <dt>{payg ? 'Deposit' : 'Total'}</dt>
              <dd>
                <span className="figure">{amount}</span> USDC
              </dd>
            </div>
            <div>
              <dt>Network</dt>
              <dd>Stellar testnet</dd>
            </div>
          </dl>
          {payg && (
            <p className="payg-note">
              You pay only for the data you use, at most the deposit. When the plan ends, or when you end it, the
              unused balance returns to your wallet.
            </p>
          )}
          {order && (
            <p className={`hold ${left < 60_000 ? 'hold-short' : ''}`}>
              <ClockIcon />
              <span>
                {payg ? 'Deposit within' : 'Price held for'} <time dateTime={order.expires_at}>{formatCountdown(left)}</time>
              </span>
            </p>
          )}
        </div>
      </article>

      {props.payError && <ErrorBox title={payg ? 'Deposit not sent' : 'Payment not sent'} message={props.payError} />}
      {!props.canPay && (
        <p className="notice">
          {payg
            ? 'This wallet can’t make contract deposits yet, so this plan can’t be bought from here.'
            : 'This wallet hasn’t connected payments yet, so the order can’t be paid from here.'}
        </p>
      )}

      <button
        type="button"
        className="primary"
        onClick={props.onPay}
        disabled={!props.canPay || props.paying}
        aria-busy={props.paying}
      >
        {props.paying ? 'Waiting for your wallet…' : `${payg ? 'Deposit' : 'Pay'} ${amount} USDC`}
      </button>
      <p className="footnote center">
        {payg
          ? 'Your wallet shows the deposit, the price per MB and the contract before anything is sent.'
          : order
            ? 'Your wallet shows the exact amount and memo before anything is sent.'
            : 'Starting the payment holds this price for a limited time.'}
      </p>

      {order && (
        <details className="pay-details">
          <summary>{payg ? 'Deposit details' : 'Payment details'}</summary>
          <dl>
            {order.payg ? (
              <>
                <div>
                  <dt>Balance contract</dt>
                  <dd className="mono-ish">{order.payg.contract_id}</dd>
                </div>
                <div>
                  <dt>Plan key</dt>
                  <dd className="mono-ish">{order.payg.plan_key}</dd>
                </div>
              </>
            ) : (
              <>
                <div>
                  <dt>Pay to</dt>
                  <dd className="mono-ish">{order.pay_to}</dd>
                </div>
                <div>
                  <dt>Memo</dt>
                  <dd className="mono-ish">{order.memo}</dd>
                </div>
              </>
            )}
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
