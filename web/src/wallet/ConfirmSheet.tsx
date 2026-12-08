import { useEffect, useId, useRef, useState } from 'react'
import type { PaymentRequest } from '../checkout/api'
import { formatAmount } from '../checkout/format'

/** The wallet's own confirmation step: nothing is signed until the person approves here. */
export function ConfirmSheet(props: {
  request: PaymentRequest
  from: string
  fromLabel: string
  balance: string | null // USDC available, when known
  onConfirm: () => Promise<void>
  onCancel: () => void
}) {
  const ref = useRef<HTMLDialogElement>(null)
  const ids = useId()
  const [sending, setSending] = useState(false)
  const amount = formatAmount(props.request.amount)
  const short = props.balance !== null && Number(props.balance) < Number(props.request.amount)

  useEffect(() => {
    const dialog = ref.current
    if (dialog && !dialog.open) dialog.showModal?.()
  }, [])

  async function confirm() {
    setSending(true)
    try {
      await props.onConfirm()
    } finally {
      setSending(false)
    }
  }

  return (
    <dialog
      ref={ref}
      className="sheet"
      aria-labelledby={`${ids}-h`}
      onCancel={(e) => {
        e.preventDefault()
        if (!sending) props.onCancel()
      }}
    >
      <div className="sheet-body">
        <span className="sheet-grip" aria-hidden="true" />
        <h2 id={`${ids}-h`}>Confirm payment</h2>
        <p className="sheet-amount">
          <span className="figure">{amount}</span> USDC
        </p>
        <dl className="sheet-facts">
          <div>
            <dt>To</dt>
            <dd>
              eSIM Pay checkout
              <span className="address-full">{props.request.destination}</span>
            </dd>
          </div>
          <div>
            <dt>Memo</dt>
            <dd className="address-full">{props.request.memo}</dd>
          </div>
          <div>
            <dt>From</dt>
            <dd>
              {props.fromLabel}
              <span className="address-full">{props.from}</span>
            </dd>
          </div>
          <div>
            <dt>Network</dt>
            <dd>Stellar testnet, fee at most 0.0001 XLM</dd>
          </div>
        </dl>
        {short && (
          <p className="inline-warning" role="alert">
            This wallet has {formatAmount(props.balance!)} USDC. Add test USDC first, then pay again.
          </p>
        )}
        <div className="sheet-actions">
          <button type="button" className="button secondary" onClick={props.onCancel} disabled={sending}>
            Cancel
          </button>
          <button type="button" className="button primary" onClick={confirm} disabled={sending || short} aria-busy={sending}>
            {sending ? 'Sending…' : `Send ${amount} USDC`}
          </button>
        </div>
      </div>
    </dialog>
  )
}
