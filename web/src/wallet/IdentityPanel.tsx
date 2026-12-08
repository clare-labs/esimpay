import { useEffect, useRef, useState, type FormEvent } from 'react'
import { KycInput } from '../shared/KycInput'
import { CHOICE_LABELS, FIELD_META, KYC_FIELDS, SAMPLE_IDENTITY, fieldLabel, validateField } from '../shared/kyc'
import type { Identity } from './identity'

/** The wallet's test identity: what it can share with apps the person approves, field by field. */
export function IdentityPanel(props: { identity: Identity; onSave: (identity: Identity) => void; onDelete: () => void }) {
  const [editing, setEditing] = useState(false)
  const [revealed, setRevealed] = useState(false)
  const [status, setStatus] = useState('')
  const stored = KYC_FIELDS.filter((n) => props.identity[n])
  const headingRef = useRef<HTMLHeadingElement>(null)

  function save(identity: Identity, done: string) {
    props.onSave(identity)
    setEditing(false)
    setStatus(done)
  }

  return (
    <section className="panel identity" aria-labelledby="identity-h">
      <div className="panel-head">
        <h2 id="identity-h" className="section-title" ref={headingRef} tabIndex={-1}>
          Identity
        </h2>
        <span className="test-tag">Test data</span>
      </div>
      <p className="muted small">
        A test identity this wallet can share with apps you approve, field by field. It stays in this browser. Never
        enter real details.
      </p>

      {editing ? (
        <IdentityForm
          identity={props.identity}
          onSave={(identity) => {
            save(identity, 'Test identity saved.')
            headingRef.current?.focus()
          }}
          onCancel={() => {
            setEditing(false)
            headingRef.current?.focus()
          }}
        />
      ) : stored.length === 0 ? (
        <div className="identity-empty">
          <p>No identity stored. Apps that need an ID check will ask you to type it.</p>
          <div className="identity-actions">
            <button type="button" className="button secondary" onClick={() => save(SAMPLE_IDENTITY, 'Sample test identity saved.')}>
              Fill with sample test identity
            </button>
            <button type="button" className="text-link" onClick={() => setEditing(true)}>
              Enter details
            </button>
          </div>
        </div>
      ) : (
        <>
          <dl className="identity-list" data-testid="identity-list">
            {KYC_FIELDS.map((n) => {
              const v = props.identity[n]
              return (
                <div key={n}>
                  <dt>{fieldLabel(n)}</dt>
                  <dd>
                    {!v ? (
                      <span className="muted">Not stored</span>
                    ) : revealed ? (
                      (CHOICE_LABELS[v] ?? v)
                    ) : (
                      <>
                        <span aria-hidden="true" className="masked">
                          ••••••
                        </span>
                        <span className="sr-only">Hidden</span>
                      </>
                    )}
                  </dd>
                </div>
              )
            })}
          </dl>
          <div className="identity-actions">
            <button type="button" className="button secondary" aria-pressed={revealed} onClick={() => setRevealed((r) => !r)}>
              {revealed ? 'Hide values' : 'Show values'}
            </button>
            <button type="button" className="button secondary" onClick={() => setEditing(true)}>
              Edit
            </button>
            <button
              type="button"
              className="text-link danger"
              onClick={() => {
                props.onDelete()
                setRevealed(false)
                setStatus('Test identity deleted.')
              }}
            >
              Delete identity
            </button>
          </div>
        </>
      )}
      <p className="sr-only" role="status">
        {status}
      </p>
    </section>
  )
}

function IdentityForm(props: { identity: Identity; onSave: (identity: Identity) => void; onCancel: () => void }) {
  const [values, setValues] = useState<Identity>(() => Object.fromEntries(KYC_FIELDS.map((n) => [n, props.identity[n] ?? ''])))
  const [errors, setErrors] = useState<Record<string, string>>({})
  const formRef = useRef<HTMLFormElement>(null)
  const focusName = useRef<string | null>(KYC_FIELDS[0])

  useEffect(() => {
    if (!focusName.current) return
    formRef.current?.querySelector<HTMLElement>(`[name="${focusName.current}"]`)?.focus()
    focusName.current = null
  })

  function submit(e: FormEvent) {
    e.preventDefault()
    // Empty fields are fine: a partial identity is shared partially. Filled ones must be valid.
    const found = Object.fromEntries(
      KYC_FIELDS.flatMap((n) => {
        const why = values[n].trim() ? validateField(n, values[n]) : null
        return why ? [[n, why]] : []
      }),
    )
    setErrors(found)
    const first = KYC_FIELDS.find((n) => found[n])
    if (first) {
      focusName.current = first
      return
    }
    props.onSave(values)
  }

  return (
    <form ref={formRef} className="identity-form" noValidate onSubmit={submit}>
      <p className="inline-warning">Test data only. Every field is optional.</p>
      {KYC_FIELDS.map((n) => {
        const id = `identity-${n}`
        const hint = FIELD_META[n].hint
        const error = errors[n]
        return (
          <div key={n} className={`form-field ${error ? 'invalid' : ''}`}>
            <label htmlFor={id}>{fieldLabel(n)}</label>
            {hint && (
              <p className="field-hint" id={`${id}-hint`}>
                {hint}
              </p>
            )}
            <KycInput
              id={id}
              name={n}
              value={values[n]}
              onValue={(v) => setValues((old) => ({ ...old, [n]: v }))}
              aria-invalid={error ? true : undefined}
              aria-describedby={[hint && `${id}-hint`, error && `${id}-error`].filter(Boolean).join(' ') || undefined}
            />
            {error && (
              <p className="field-error" id={`${id}-error`}>
                {error}
              </p>
            )}
          </div>
        )
      })}
      <div className="identity-actions">
        <button type="submit" className="button primary">
          Save identity
        </button>
        <button type="button" className="button secondary" onClick={() => setValues(SAMPLE_IDENTITY)}>
          Fill with sample test identity
        </button>
        <button type="button" className="text-link" onClick={props.onCancel}>
          Cancel
        </button>
      </div>
    </form>
  )
}
