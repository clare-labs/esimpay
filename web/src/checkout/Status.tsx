import { useId, type Ref } from 'react'
import type { Order, OrderStatus, Plan } from './api'
import { Flag } from './Flag'
import { formatAmount, formatData, formatDays, parseLpa } from './format'
import { AlertIcon, CheckIcon } from './icons'
import { CopyField, TxLink } from './parts'
import { PaygStatus } from './Payg'
import { Qr } from './Qr'

export function Status({ headingRef, ...props }: {
  order: Order
  status: OrderStatus
  plan: Plan | undefined
  txHash: string | null
  pollError: boolean
  ending: boolean
  endError: string | null
  onEndPlan: () => void
  onStartOver: () => void
  headingRef: Ref<HTMLHeadingElement>
}) {
  const { order, status, plan } = props
  const ids = useId()
  const amount = `${formatAmount(order.amount_usdc)} USDC`
  const what = order.payg ? 'deposit' : 'payment'
  const paymentTx = order.payment_tx_hash ?? props.txHash
  const heading = (text: string) => (
    <h2 id={`${ids}-h`} ref={headingRef} tabIndex={-1}>
      {text}
    </h2>
  )
  const startOver = (label: string) => (
    <button type="button" className={status === 'fulfilled' ? 'secondary wide' : 'primary'} onClick={props.onStartOver}>
      {label}
    </button>
  )
  const support = (
    <p>
      Contact eSIM Pay support with order number <span className="mono-ish">{order.id}</span>.
    </p>
  )

  if (order.payg && (status === 'active' || status === 'closing' || status === 'closed' || status === 'refunded')) {
    return <PaygStatus {...props} order={{ ...order, payg: order.payg }} headingRef={headingRef} />
  }

  if (status === 'pending' || status === 'paid') {
    const paid = status === 'paid'
    return (
      <section aria-labelledby={`${ids}-h`} aria-busy="true">
        {heading(paid ? `${order.payg ? 'Deposit' : 'Payment'} confirmed` : `Confirming your ${what}`)}
        <p className="lede">
          {paid
            ? 'Your eSIM is being issued. This page updates on its own.'
            : 'Stellar testnet usually confirms within a few seconds. You can keep this page open or come back to it later.'}
        </p>
        <ol className="progress">
          <li className="done">
            <CheckIcon />
            <span>
              {order.payg ? 'Deposit' : 'Payment'} of {amount} sent
              {paymentTx && (
                <>
                  <br />
                  <TxLink hash={paymentTx}>View {what}</TxLink>
                </>
              )}
            </span>
          </li>
          <li className={paid ? 'done' : 'current'} aria-current={paid ? undefined : 'step'}>
            {paid ? <CheckIcon /> : <span className="spinner" aria-hidden="true" />}
            <span>{paid ? 'Confirmed on Stellar testnet' : 'Waiting for confirmation on Stellar testnet'}</span>
          </li>
          <li className={paid ? 'current' : 'todo'} aria-current={paid ? 'step' : undefined}>
            {paid ? <span className="spinner" aria-hidden="true" /> : <span className="dot" aria-hidden="true" />}
            <span>eSIM issued</span>
          </li>
        </ol>
        {props.pollError && <p className="notice">eSIM Pay can’t be reached right now. Retrying…</p>}
      </section>
    )
  }

  if (status === 'fulfilled' && order.esim) {
    return (
      <section aria-labelledby={`${ids}-h`} className="result">
        {heading('Your eSIM is ready')}
        <EsimPass esim={order.esim} plan={plan} />

        <InstallSteps />
        <p className="footnote">
          Paid {amount}
          {paymentTx && (
            <>
              {' '}
              <TxLink hash={paymentTx}>View payment</TxLink>
            </>
          )}
        </p>
        {startOver('Buy another eSIM')}
      </section>
    )
  }

  if (status === 'refunded') {
    return (
      <section aria-labelledby={`${ids}-h`} className="result">
        <span className="result-mark result-mark-neutral" aria-hidden="true">
          <CheckIcon />
        </span>
        {heading('Your payment was refunded')}
        <p className="lede">
          We couldn’t issue an eSIM for this order, so the full {amount} went back to the wallet that paid.
        </p>
        <ul className="links" role="list">
          {order.refund_tx_hash && (
            <li>
              <TxLink hash={order.refund_tx_hash}>View refund</TxLink>
            </li>
          )}
          {paymentTx && (
            <li>
              <TxLink hash={paymentTx}>View original payment</TxLink>
            </li>
          )}
        </ul>
        {startOver('Choose another plan')}
      </section>
    )
  }

  if (status === 'refund_failed' || status === 'fulfilled') {
    // `fulfilled` without eSIM details should not happen; treat it as needing support rather than showing nothing.
    return (
      <section aria-labelledby={`${ids}-h`} className="result">
        <span className="result-mark result-mark-danger" aria-hidden="true">
          <AlertIcon />
        </span>
        {heading('We couldn’t issue your eSIM')}
        <p className="lede">
          {status === 'refund_failed'
            ? `The automatic refund didn’t go through either. Your payment of ${amount} is recorded and will be returned by hand.`
            : `Your payment of ${amount} is recorded, but the eSIM details are missing.`}
        </p>
        {support}
        {paymentTx && (
          <p>
            <TxLink hash={paymentTx}>View payment</TxLink>
          </p>
        )}
        {startOver('Back to destinations')}
      </section>
    )
  }

  // expired
  return (
    <section aria-labelledby={`${ids}-h`} className="result">
      <span className="result-mark result-mark-neutral" aria-hidden="true">
        <AlertIcon />
      </span>
      {heading('This order expired')}
      {paymentTx ? (
        <>
          <p className="lede">
            Your payment arrived after the price hold ended, so it didn’t buy an eSIM. It is recorded for a refund.
          </p>
          {support}
          <p>
            <TxLink hash={paymentTx}>View payment</TxLink>
          </p>
        </>
      ) : (
        <p className="lede">The price hold ended before a payment was sent. Nothing left your wallet.</p>
      )}
      {startOver('Start again')}
    </section>
  )
}

/** The eSIM as a boarding-pass ticket: QR code and the details to enter by hand. */
export function EsimPass({ esim, plan, payg }: { esim: NonNullable<Order['esim']>; plan: Plan | undefined; payg?: boolean }) {
  const { address, code } = parseLpa(esim.lpa)
  return (
    <article className="ticket pass" aria-label="eSIM">
      <div className="ticket-main">
        <div className="ticket-route">
          {plan && <Flag country={plan.country} size="lg" />}
          <div>
            <p className="ticket-country">{plan?.country_name ?? 'eSIM'}</p>
            {plan && (
              <p className="ticket-sub">
                {payg ? `Pay as you go, up to ${formatDays(plan.validity_days)}` : `${formatData(plan.data_mb)} for ${formatDays(plan.validity_days)}`}
              </p>
            )}
          </div>
          <span className="stamp" aria-hidden="true">
            <CheckIcon />
          </span>
        </div>
        <div className="qr-frame">
          <Qr value={esim.lpa} label={`QR code of the eSIM activation string ${esim.lpa}`} />
        </div>
        <p className="footnote center">Scan from the phone that will use the eSIM, or enter the details below.</p>
      </div>
      <div className="ticket-stub">
        <dl className="details">
          <CopyField label="SM-DP+ address" value={address} />
          <CopyField label="Activation code" value={code} />
          <CopyField label="Activation string" value={esim.lpa} />
          <div className="copy-field">
            <dt>ICCID</dt>
            <dd>
              <span className="copy-value">{esim.iccid}</span>
            </dd>
          </div>
        </dl>
      </div>
    </article>
  )
}

export function InstallSteps() {
  return (
    <>
      <h3>Install it</h3>
      <div className="install">
        <section aria-label="iPhone">
          <h4>iPhone</h4>
          <ol>
            <li>Open Settings, then Cellular (or Mobile Data), then Add eSIM.</li>
            <li>Choose Use QR Code and scan, or Enter Details Manually and paste the SM-DP+ address and activation code.</li>
            <li>When you arrive, turn on the new line for data and allow data roaming on it.</li>
          </ol>
        </section>
        <section aria-label="Android">
          <h4>Android</h4>
          <ol>
            <li>Open Settings, then Network &amp; internet, then SIMs, and tap Add eSIM or Download a SIM.</li>
            <li>Scan the QR code, or choose to enter a code and paste the activation string.</li>
            <li>When you arrive, pick the eSIM for mobile data and turn on roaming for it.</li>
          </ol>
        </section>
      </div>
    </>
  )
}
