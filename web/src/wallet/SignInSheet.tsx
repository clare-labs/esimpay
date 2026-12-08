import { useState } from 'react'
import { Sheet } from './Sheet'

/** Approval for a SEP-10 sign-in. Shown only after the challenge passed readChallenge. */
export function SignInSheet(props: {
  homeDomain: string
  account: string
  accountLabel: string
  onApprove: () => Promise<void>
  onCancel: () => void
}) {
  const [signing, setSigning] = useState(false)

  async function approve() {
    setSigning(true)
    try {
      await props.onApprove()
    } finally {
      setSigning(false)
    }
  }

  return (
    <Sheet title="Sign in to eSIM Pay" busy={signing} onCancel={props.onCancel}>
      <p className="sheet-lede">
        eSIM Pay asks you to prove that you control this account. Signing moves no funds: this wallet checked that the
        request is a sign-in and nothing else.
      </p>
      <dl className="sheet-facts">
        <div>
          <dt>Site</dt>
          <dd>{props.homeDomain}</dd>
        </div>
        <div>
          <dt>Account</dt>
          <dd>
            {props.accountLabel}
            <span className="address-full">{props.account}</span>
          </dd>
        </div>
        <div>
          <dt>Network</dt>
          <dd>Stellar testnet, no fee</dd>
        </div>
      </dl>
      <div className="sheet-actions">
        <button type="button" className="button secondary" onClick={props.onCancel} disabled={signing}>
          Cancel
        </button>
        <button type="button" className="button primary" onClick={approve} disabled={signing} aria-busy={signing}>
          {signing ? 'Signing…' : 'Sign in'}
        </button>
      </div>
    </Sheet>
  )
}
