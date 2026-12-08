import { useState } from 'react'
import type { DepositRequest } from '../checkout/api'
import { formatAmount } from '../checkout/format'
import { Sheet } from './Sheet'

/**
 * The wallet's confirmation of a pay-as-you-go deposit. The transaction behind it was simulated
 * and checked to be exactly this open call before the sheet is shown; nothing is signed until
 * the person approves here.
 */
export function DepositSheet(props: {
  request: DepositRequest
  feeXlm: string
  from: string
  fromLabel: string
  balance: string | null // USDC available, when known
  onConfirm: () => Promise<void>
  onCancel: () => void
}) {
  const [sending, setSending] = useState(false)
  const { request } = props
  const deposit = formatAmount(request.deposit)
  const short = props.balance !== null && Number(props.balance) < Number(request.deposit)
  const ends = new Date(request.expiresAt).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' })

  async function confirm() {
    setSending(true)
    try {
      await props.onConfirm()
    } finally {
      setSending(false)
    }
  }

  return (
    <Sheet title="Confirm deposit" busy={sending} onCancel={props.onCancel}>
      <p className="sheet-amount">
        <span className="figure">{deposit}</span> USDC
      </p>
      <p className="sheet-note">
        Held in a Stellar contract for a pay-as-you-go eSIM. You are charged only for data used, at most{' '}
        {deposit} USDC. Unused USDC returns to this wallet when the plan ends or you end it.
      </p>
      <dl className="sheet-facts consent-facts">
        <div>
          <dt>Price</dt>
          <dd>{formatAmount(request.pricePerMb)} USDC per MB</dd>
        </div>
        <div>
          <dt>Most you can be charged</dt>
          <dd>{deposit} USDC, the whole deposit</dd>
        </div>
        <div>
          <dt>Plan ends</dt>
          <dd>{ends}</dd>
        </div>
        <div>
          <dt>Contract</dt>
          <dd>
            eSIM Pay balance contract
            <span className="address-full">{request.contractId}</span>
          </dd>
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
          <dd>Stellar testnet, fee at most {formatAmount(props.feeXlm)} XLM</dd>
        </div>
      </dl>
      {short && (
        <p className="inline-warning" role="alert">
          This wallet has {formatAmount(props.balance!)} USDC. Add test USDC first, then try again.
        </p>
      )}
      <div className="sheet-actions">
        <button type="button" className="button secondary" onClick={props.onCancel} disabled={sending}>
          Cancel
        </button>
        <button type="button" className="button primary" onClick={confirm} disabled={sending || short} aria-busy={sending}>
          {sending ? 'Sending…' : `Deposit ${deposit} USDC`}
        </button>
      </div>
    </Sheet>
  )
}
