import { useEffect, useId, useRef, useState, type FormEvent, type RefObject } from 'react'
import { KycInput } from '../shared/KycInput'
import { FIELD_META, fieldError, fieldLabel, sortFields, validateField } from '../shared/kyc'
import { ApiError, type Api, type KycCustomer, type KycField, type Plan, type ShareKycFunction, type StellarInfo } from './api'
import { AlertIcon, CheckIcon, IdIcon } from './icons'
import { BackButton, ErrorBox } from './parts'

export interface Session {
  account: string
  info: StellarInfo
  token: string
}

/** Runs `fn` with a signed-in session, signing in first if needed and once more if the token expired. */
export type Authed = <T>(fn: (s: Session) => Promise<T>) => Promise<T>

/** Thrown when the wallet did not sign the sign-in request (declined, or refused it). */
export class SignInError extends Error {}

type Phase =
  | { kind: 'idle' }
  | { kind: 'working'; label: string }
  | { kind: 'error'; title: string; message: string }
  | { kind: 'shared'; names: string[] }
  | {
      kind: 'form'
      fields: [string, KycField][]
      shared: string[]
      initial: Record<string, string>
      serverError: { name: string; message: string } | null
    }

// Fields that sit side by side on wide screens when both are asked for.
const PAIRS: Record<string, string> = {
  first_name: 'last_name',
  last_name: 'first_name',
  id_type: 'id_number',
  id_number: 'id_type',
}

const message = (e: unknown) => (e instanceof Error && e.message ? e.message : 'Something went wrong.')
const kycMessage = (e: unknown) => (e instanceof ApiError && e.detail ? e.detail : message(e))

function listNames(names: string[]) {
  const labels = sortFields(names).map((n) => fieldLabel(n).toLowerCase())
  return labels.length < 2 ? (labels[0] ?? '') : `${labels.slice(0, -1).join(', ')} and ${labels.at(-1)}`
}

export function Identity({ headingRef, ...props }: {
  api: Api
  plan: Plan
  autoStart: boolean
  authed: Authed
  shareKyc?: ShareKycFunction
  onAccepted: () => void
  onBack: () => void
  headingRef: RefObject<HTMLHeadingElement | null>
}) {
  const { api, authed, shareKyc } = props
  const ids = useId()
  const [phase, setPhase] = useState<Phase>(props.autoStart ? { kind: 'working', label: 'Waiting for your wallet to sign you in…' } : { kind: 'idle' })
  const [announcement, setAnnouncement] = useState('')
  // Results that arrive after the person went back are dropped.
  const live = useRef(true)
  useEffect(() => {
    live.current = true
    return () => {
      live.current = false
    }
  }, [])

  // A new phase gets a new heading: move focus there. Not on first render (the checkout does that).
  const shownKind = useRef(phase.kind)
  useEffect(() => {
    if (shownKind.current === phase.kind) return
    shownKind.current = phase.kind
    headingRef.current?.focus()
  }, [phase.kind, headingRef])

  const show = (p: Phase) => live.current && setPhase(p)
  const customer = () => authed((s) => api.customer(s.info, s.token))

  async function start() {
    show({ kind: 'working', label: 'Waiting for your wallet to sign you in…' })
    setAnnouncement('Waiting for your wallet to sign you in.')
    const seen: { session?: Session } = {}
    try {
      let c: KycCustomer = await authed(async (s) => {
        seen.session = s
        if (live.current) setPhase({ kind: 'working', label: 'Checking your identity status…' })
        return api.customer(s.info, s.token)
      })
      if (!live.current) return
      if (c.status === 'ACCEPTED') {
        setAnnouncement('Identity already confirmed.')
        props.onAccepted()
        return
      }
      let shared: string[] = []
      let initial: Record<string, string> = {}
      let serverError: { name: string; message: string } | null = null
      const missing = sortFields(Object.keys(c.fields ?? {}))
      if (shareKyc && missing.length) {
        show({ kind: 'working', label: 'Waiting for your wallet to share your details…' })
        setAnnouncement('Your wallet is asking whether to share your details.')
        let values: Record<string, string> | null = null
        try {
          values = await shareKyc({
            requested: missing.map((name) => ({ name, description: c.fields![name].description })),
            recipient: seen.session!.info.kycServer,
          })
        } catch {
          values = null // A failing wallet is treated like a declined share: the form asks instead.
        }
        if (!live.current) return
        // Only what was asked for, and only non-empty strings.
        const picked = Object.fromEntries(
          missing.flatMap((n) => (typeof values?.[n] === 'string' && values[n].trim() !== '' ? [[n, values[n]]] : [])),
        )
        const names = Object.keys(picked)
        if (names.length) {
          show({ kind: 'working', label: 'Sending the details your wallet shared…' })
          try {
            await authed((s) => api.putCustomer(s.info, s.token, picked))
            shared = names
            c = await customer()
            if (!live.current) return
            if (c.status === 'ACCEPTED') {
              setAnnouncement(`Your wallet shared your ${listNames(names)}. Identity confirmed.`)
              show({ kind: 'shared', names })
              return
            }
          } catch (e) {
            if (!(e instanceof ApiError && e.status === 400)) throw e
            // The server refused a shared value: show it in the form, with the reason on its field.
            initial = picked
            serverError = fieldError(e.detail, missing) ?? { name: missing[0], message: e.detail }
          }
        }
      }
      const fields = sortFields(Object.keys(c.fields ?? {})).map((n): [string, KycField] => [n, c.fields![n]])
      setAnnouncement(`${fields.length} ${fields.length === 1 ? 'detail is' : 'details are'} needed.`)
      show({ kind: 'form', fields, shared, initial, serverError })
    } catch (e) {
      if (!live.current) return
      setAnnouncement('')
      show(
        e instanceof SignInError
          ? { kind: 'error', title: 'You’re not signed in', message: message(e) }
          : { kind: 'error', title: 'The identity check didn’t load', message: kycMessage(e) },
      )
    }
  }

  // Started from the plan list; on a reload the person starts it with the button instead.
  const started = useRef(false)
  useEffect(() => {
    if (!props.autoStart || started.current) return
    started.current = true
    start()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const heading = (text: string) => (
    <h2 id={`${ids}-h`} ref={headingRef} tabIndex={-1}>
      {text}
    </h2>
  )

  let body
  if (phase.kind === 'shared') {
    body = (
      <>
        <span className="result-mark result-mark-success" aria-hidden="true">
          <CheckIcon />
        </span>
        {heading('Your wallet shared your details')}
        <p className="lede">Your identity check is complete. Your wallet sent these details to eSIM Pay:</p>
        <ul className="shared-list" role="list" aria-label="Details shared by your wallet">
          {sortFields(phase.names).map((n) => (
            <li key={n}>
              <CheckIcon />
              {fieldLabel(n)}
            </li>
          ))}
        </ul>
        <button type="button" className="primary" onClick={props.onAccepted}>
          Continue to payment
        </button>
      </>
    )
  } else if (phase.kind === 'form') {
    body = (
      <>
        {heading(phase.shared.length ? 'Add the missing details' : 'Confirm your identity')}
        <IdentityForm
          key={phase.fields.map(([n]) => n).join()}
          {...phase}
          onSubmit={async (values) => {
            try {
              await authed((s) => api.putCustomer(s.info, s.token, values))
            } catch (e) {
              if (e instanceof ApiError && e.status === 400) {
                return fieldError(e.detail, Object.keys(values)) ?? kycMessage(e)
              }
              return e instanceof SignInError ? `You’re not signed in. ${message(e)}` : kycMessage(e)
            }
            try {
              const c = await customer()
              if (c.status === 'ACCEPTED') {
                setAnnouncement('Identity confirmed.')
                props.onAccepted()
                return null
              }
              const fields = sortFields(Object.keys(c.fields ?? {})).map((n): [string, KycField] => [n, c.fields![n]])
              show({ kind: 'form', fields, shared: phase.shared, initial: {}, serverError: null })
              return null
            } catch (e) {
              return kycMessage(e)
            }
          }}
        />
      </>
    )
  } else {
    body = (
      <>
        <span className="result-mark result-mark-neutral" aria-hidden="true">
          <IdIcon />
        </span>
        {heading('Verify your identity')}
        <p className="lede">
          This plan needs an identity check. Your wallet signs you in with your Stellar account and can share details it
          already stores, so you may not need to type anything.
        </p>
        {phase.kind === 'working' && (
          <p className="working" role="status">
            <span className="spinner" aria-hidden="true" />
            {phase.label}
          </p>
        )}
        {phase.kind === 'error' && <ErrorBox title={phase.title} message={phase.message} />}
        {phase.kind !== 'working' && (
          <button type="button" className="primary" onClick={start}>
            {phase.kind === 'error' ? 'Try again' : 'Sign in with your wallet'}
          </button>
        )}
      </>
    )
  }

  return (
    <section aria-labelledby={`${ids}-h`} className="identity">
      <BackButton onClick={props.onBack}>Plans</BackButton>
      {body}
      <div className="sr-only" role="status" aria-live="polite">
        {announcement}
      </div>
    </section>
  )
}

function IdentityForm(props: {
  fields: [string, KycField][]
  shared: string[]
  initial: Record<string, string>
  serverError: { name: string; message: string } | null
  onSubmit: (values: Record<string, string>) => Promise<{ name: string; message: string } | string | null>
}) {
  const ids = useId()
  const names = props.fields.map(([n]) => n)
  const [values, setValues] = useState<Record<string, string>>(() =>
    Object.fromEntries(names.map((n) => [n, props.initial[n] ?? ''])),
  )
  const [errors, setErrors] = useState<Record<string, string>>(() =>
    props.serverError ? { [props.serverError.name]: props.serverError.message } : {},
  )
  const [formError, setFormError] = useState<string | null>(null)
  const [sending, setSending] = useState(false)
  const [announcement, setAnnouncement] = useState('')
  const formRef = useRef<HTMLFormElement>(null)
  const inputId = (n: string) => `${ids}-${n}`

  // Focus moves to the first field with an error once the form is enabled again.
  const focusNext = useRef<string | null>(null)
  useEffect(() => {
    if (!focusNext.current || sending) return
    formRef.current?.querySelector<HTMLElement>(`[name="${CSS.escape(focusNext.current)}"]`)?.focus()
    focusNext.current = null
  })

  async function submit(e: FormEvent) {
    e.preventDefault()
    const found: Record<string, string> = {}
    for (const [n, f] of props.fields) {
      const why = validateField(n, values[n] ?? '', f.choices)
      if (why) found[n] = why
    }
    setErrors(found)
    setFormError(null)
    const bad = names.filter((n) => found[n])
    if (bad.length) {
      setAnnouncement(`${bad.length} ${bad.length === 1 ? 'field needs' : 'fields need'} attention.`)
      focusNext.current = bad[0]
      return
    }
    setSending(true)
    setAnnouncement('Sending your details.')
    const result = await props.onSubmit(Object.fromEntries(names.map((n) => [n, values[n]])))
    setSending(false)
    if (typeof result === 'string') {
      setFormError(result)
      setAnnouncement(result)
    } else if (result) {
      setErrors({ [result.name]: result.message })
      setAnnouncement(result.message)
      focusNext.current = result.name
    }
  }

  return (
    <form ref={formRef} className="kyc-form" noValidate onSubmit={submit} aria-describedby={`${ids}-note`}>
      <p className="notice notice-warn" id={`${ids}-note`}>
        <AlertIcon />
        <span>
          <strong>Testnet demo.</strong> Enter test data only, never your real identity. Nothing here checks that the
          identity is real.
        </span>
      </p>
      {props.shared.length > 0 && (
        <p className="footnote">
          <CheckIcon />
          Your wallet shared your {listNames(props.shared)}. Add the rest below.
        </p>
      )}
      {props.fields.map(([n, f]) => {
        const meta = FIELD_META[n]
        const hint = meta?.hint ?? (meta ? undefined : f.description)
        const error = errors[n]
        const describedBy = [hint && `${inputId(n)}-hint`, error && `${inputId(n)}-error`].filter(Boolean).join(' ') || undefined
        return (
          <div key={n} className={`field ${error ? 'field-invalid' : ''} ${PAIRS[n] && names.includes(PAIRS[n]) ? 'field-half' : ''}`}>
            <label htmlFor={inputId(n)}>{fieldLabel(n, f.description)}</label>
            {hint && (
              <p className="field-hint" id={`${inputId(n)}-hint`}>
                {hint}
              </p>
            )}
            <KycInput
              id={inputId(n)}
              name={n}
              type={f.type}
              choices={f.choices}
              value={values[n] ?? ''}
              onValue={(v) => setValues((old) => ({ ...old, [n]: v }))}
              required
              aria-invalid={error ? true : undefined}
              aria-describedby={describedBy}
              disabled={sending}
            />
            {error && (
              <p className="field-error" id={`${inputId(n)}-error`}>
                <AlertIcon />
                {error}
              </p>
            )}
          </div>
        )
      })}
      {formError && <ErrorBox title="Your details weren’t saved" message={formError} />}
      <button type="submit" className="primary" disabled={sending} aria-busy={sending}>
        {sending ? 'Sending…' : 'Confirm identity'}
      </button>
      <p className="footnote center">Sent only to eSIM Pay’s identity service. This checkout keeps no copy.</p>
      <div className="sr-only" role="status" aria-live="polite">
        {announcement}
      </div>
    </form>
  )
}
