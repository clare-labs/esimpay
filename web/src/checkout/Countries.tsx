import { useId, useMemo, useState, type Ref } from 'react'
import type { Plan } from './api'
import { Flag } from './Flag'
import { formatAmount } from './format'
import { NextIcon, SearchIcon } from './icons'
import { ErrorBox, Skeleton } from './parts'

interface Country {
  code: string
  name: string
  plans: number
  from: string
}

function countries(plans: Plan[]): Country[] {
  const byCode = new Map<string, Country>()
  // A pay-as-you-go plan's price is its deposit, not a price "from".
  for (const p of [...plans].sort((a, b) => Number(!!a.payg) - Number(!!b.payg))) {
    const c = byCode.get(p.country)
    if (!c) byCode.set(p.country, { code: p.country, name: p.country_name, plans: 1, from: p.price_usdc })
    else {
      c.plans++
      if (!p.payg && Number(p.price_usdc) < Number(c.from)) c.from = p.price_usdc
    }
  }
  return [...byCode.values()].sort((a, b) => a.name.localeCompare(b.name))
}

export function Countries({ headingRef, ...props }: {
  plans: Plan[] | null
  error: string | null
  onRetry: () => void
  onPick: (country: string) => void
  headingRef: Ref<HTMLHeadingElement>
}) {
  const [query, setQuery] = useState('')
  const all = useMemo(() => countries(props.plans ?? []), [props.plans])
  const q = query.trim().toLowerCase()
  const shown = all.filter((c) => !q || c.name.toLowerCase().includes(q) || c.code.toLowerCase() === q)
  const ids = useId()

  return (
    <section aria-labelledby={`${ids}-h`}>
      <h2 id={`${ids}-h`} ref={headingRef} tabIndex={-1}>
        Where are you travelling?
      </h2>
      <p className="lede">Mobile data that works when you land, paid in USDC from your wallet.</p>

      <div className="search">
        <label htmlFor={`${ids}-q`}>Search destinations</label>
        <div className="search-field">
          <SearchIcon />
          <input
            id={`${ids}-q`}
            type="search"
            autoComplete="off"
            spellCheck={false}
            placeholder="Country name"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            aria-describedby={`${ids}-count`}
          />
        </div>
      </div>

      {props.error ? (
        <ErrorBox title="Destinations didn’t load" message={props.error} onRetry={props.onRetry} />
      ) : !props.plans ? (
        <Skeleton rows={4} label="Loading destinations" />
      ) : (
        <>
          <p id={`${ids}-count`} className="sr-only" aria-live="polite">
            {shown.length === 1 ? '1 destination' : `${shown.length} destinations`}
          </p>
          {shown.length ? (
            <ul className="list" role="list">
              {shown.map((c) => (
                <li key={c.code}>
                  <button type="button" className="row" onClick={() => props.onPick(c.code)}>
                    <Flag country={c.code} />
                    <span className="row-main">
                      <span className="row-title">{c.name}</span>
                      <span className="row-sub">
                        {c.plans === 1 ? '1 plan' : `${c.plans} plans`}, from {formatAmount(c.from)} USDC
                      </span>
                    </span>
                    <NextIcon />
                  </button>
                </li>
              ))}
            </ul>
          ) : !all.length ? (
            <div className="empty">
              <p className="empty-title">No eSIM plans are on sale right now</p>
              <p>New destinations are added as suppliers come online. Check back later.</p>
            </div>
          ) : (
            <div className="empty">
              <p className="empty-title">No destination matches “{query.trim()}”</p>
              <p>
                eSIMs are available for {all.map((c) => c.name).join(', ')}.{' '}
                <button type="button" className="link" onClick={() => setQuery('')}>
                  Show all destinations
                </button>
              </p>
            </div>
          )}
        </>
      )}
    </section>
  )
}
