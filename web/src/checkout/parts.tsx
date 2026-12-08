import { useState, type ReactNode } from 'react'
import { explorerTx } from './format'
import { AlertIcon, BackIcon, CheckIcon, CopyIcon, ExternalIcon } from './icons'

export function Skeleton({ rows, label }: { rows: number; label: string }) {
  return (
    <div className="skeleton" role="status" aria-label={label}>
      {Array.from({ length: rows }, (_, i) => (
        <div key={i} className="skeleton-row" aria-hidden="true">
          <span className="skeleton-block skeleton-flag" />
          <span className="skeleton-lines">
            <span className="skeleton-block" />
            <span className="skeleton-block skeleton-short" />
          </span>
        </div>
      ))}
    </div>
  )
}

export function ErrorBox(props: { title: string; message: string; onRetry?: () => void; children?: ReactNode }) {
  return (
    <div className="notice notice-error" role="alert">
      <AlertIcon />
      <div>
        <p className="notice-title">{props.title}</p>
        <p>{props.message}</p>
        {props.children}
        {props.onRetry && (
          <button type="button" className="secondary" onClick={props.onRetry}>
            Try again
          </button>
        )}
      </div>
    </div>
  )
}

export function BackButton({ onClick, children, disabled }: { onClick: () => void; children: ReactNode; disabled?: boolean }) {
  return (
    <button type="button" className="back" onClick={onClick} disabled={disabled}>
      <BackIcon />
      {children}
    </button>
  )
}

export function TxLink({ hash, children }: { hash: string; children: ReactNode }) {
  return (
    <a className="tx-link" href={explorerTx(hash)} target="_blank" rel="noopener noreferrer">
      {children}
      <ExternalIcon />
      <span className="sr-only"> (Stellar Expert, opens in a new tab)</span>
    </a>
  )
}

/** A label/value row whose value can be copied. */
export function CopyField({ label, value }: { label: string; value: string }) {
  const [state, setState] = useState<'idle' | 'copied' | 'failed'>('idle')
  async function copy() {
    try {
      await navigator.clipboard.writeText(value)
      setState('copied')
    } catch {
      setState('failed')
    }
  }
  return (
    <div className="copy-field">
      <dt>{label}</dt>
      <dd>
        <span className="copy-value">{value}</span>
        <button type="button" className="copy" onClick={copy} aria-label={`Copy ${label.toLowerCase()}`}>
          {state === 'copied' ? <CheckIcon /> : <CopyIcon />}
          <span aria-hidden="true">{state === 'copied' ? 'Copied' : 'Copy'}</span>
        </button>
        <span className="sr-only" role="status">
          {state === 'copied' ? `${label} copied` : state === 'failed' ? 'Copy failed. Select the text and copy it instead.' : ''}
        </span>
      </dd>
    </div>
  )
}
