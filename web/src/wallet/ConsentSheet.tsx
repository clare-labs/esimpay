import { CHOICE_LABELS, fieldLabel, sortFields } from '../shared/kyc'
import { Sheet } from './Sheet'

const host = (url: string) => {
  try {
    return new URL(url).host
  } catch {
    return url
  }
}

/** Asks before the wallet shares stored identity fields, showing exactly what goes where. */
export function ConsentSheet(props: {
  recipient: string
  values: Record<string, string>
  missing: string[] // asked for, but not stored in this wallet
  onShare: () => void
  onDecline: () => void
}) {
  const names = sortFields(Object.keys(props.values))
  return (
    <Sheet title="Share your details?" onCancel={props.onDecline}>
      <p className="sheet-lede">
        eSIM Pay checkout asks for {names.length === 1 ? 'this detail' : `these ${names.length} details`} for an identity
        check. Only what is listed here is shared, once.
      </p>
      <dl className="sheet-facts consent-facts">
        <div>
          <dt>Sent to</dt>
          <dd>
            {host(props.recipient)}
            <span className="address-full">{props.recipient}</span>
          </dd>
        </div>
        {names.map((n) => (
          <div key={n}>
            <dt>{fieldLabel(n)}</dt>
            <dd className="consent-value">{CHOICE_LABELS[props.values[n]] ?? props.values[n]}</dd>
          </div>
        ))}
      </dl>
      {props.missing.length > 0 && (
        <p className="sheet-note">
          Not stored in this wallet, so eSIM Pay will ask you for: {sortFields(props.missing).map((n) => fieldLabel(n)).join(', ')}.
        </p>
      )}
      <p className="sheet-note">Test identity from this wallet. Never real data.</p>
      <div className="sheet-actions">
        <button type="button" className="button secondary" onClick={props.onDecline}>
          Decline
        </button>
        <button type="button" className="button primary" onClick={props.onShare}>
          Share {names.length === 1 ? '1 detail' : `${names.length} details`}
        </button>
      </div>
    </Sheet>
  )
}
