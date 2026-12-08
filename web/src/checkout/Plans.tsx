import { useId, type Ref } from 'react'
import type { Plan } from './api'
import { Flag } from './Flag'
import { formatAmount, formatData, formatDays } from './format'
import { IdIcon, MeterIcon, NextIcon } from './icons'
import { BackButton } from './parts'

export function Plans({ headingRef, ...props }: {
  country: string
  plans: Plan[]
  /** The host can sign in and so do identity checks; otherwise those plans are blocked. */
  kycReady: boolean
  /** The host can deposit into the balance contract; otherwise pay-as-you-go plans are blocked. */
  paygReady: boolean
  onBack: () => void
  onPick: (plan: Plan) => void
  headingRef: Ref<HTMLHeadingElement>
}) {
  const ids = useId()
  const plans = props.plans
    .filter((p) => p.country === props.country)
    .sort((a, b) => Number(!!a.payg) - Number(!!b.payg) || a.data_mb - b.data_mb)
  const name = plans[0]?.country_name ?? props.country
  const anyKyc = plans.some((p) => p.kyc_required)
  const anyPayg = plans.some((p) => p.payg)
  const blocked = (p: Plan) => (p.kyc_required && !props.kycReady) || (!!p.payg && !props.paygReady)

  return (
    <section aria-labelledby={`${ids}-h`}>
      <BackButton onClick={props.onBack}>Destinations</BackButton>
      <h2 id={`${ids}-h`} ref={headingRef} tabIndex={-1} className="country-heading">
        <Flag country={props.country} size="lg" />
        {name}
      </h2>
      <p className="lede">Choose how much data you need. Prices include all fees.</p>

      <ul className="list plans" role="list">
        {plans.map((p) => {
          const price = formatAmount(p.price_usdc)
          if (p.payg) {
            return (
              <li key={p.id}>
                <button
                  type="button"
                  className="row plan plan-payg"
                  onClick={() => props.onPick(p)}
                  disabled={blocked(p)}
                  aria-describedby={`${ids}-payg`}
                  data-plan={p.id}
                >
                  <span className="row-main">
                    <span className="payg-tag">Pay as you go</span>{' '}
                    <span className="row-title">
                      {formatAmount(p.price_per_mb_usdc ?? '0')} USDC per MB<span className="sr-only">,</span>
                    </span>{' '}
                    <span className="row-sub">
                      Up to {formatDays(p.validity_days)}. Unused balance returns<span className="sr-only">,</span>
                    </span>
                  </span>{' '}
                  <span className="plan-price">
                    {formatAmount(p.deposit_usdc ?? p.price_usdc)} <span className="plan-unit">USDC deposit</span>
                  </span>
                  {!blocked(p) && <NextIcon />}
                </button>
              </li>
            )
          }
          return (
            <li key={p.id}>
              <button
                type="button"
                className="row plan"
                onClick={() => props.onPick(p)}
                disabled={blocked(p)}
                aria-describedby={p.kyc_required ? `${ids}-kyc` : undefined}
                data-plan={p.id}
              >
                <span className="plan-data">{formatData(p.data_mb)}</span>
                {' '}
                <span className="sr-only">for</span>{' '}
                <span className="row-main">
                  <span className="row-title">{formatDays(p.validity_days)}</span>
                  {p.kyc_required && (
                    <span className="kyc">
                      <IdIcon />
                      <span className="sr-only">,</span> ID check required
                    </span>
                  )}
                </span>
                <span className="sr-only">,</span>{' '}
                <span className="plan-price">
                  {price} <span className="plan-unit">USDC</span>
                </span>
                {!blocked(p) && <NextIcon />}
              </button>
            </li>
          )
        })}
      </ul>
      {anyPayg && (
        <p id={`${ids}-payg`} className="footnote">
          <MeterIcon />
          {props.paygReady
            ? 'Pay as you go holds a deposit in a Stellar contract and charges only the data you use. When the plan ends, the rest goes back to your wallet.'
            : 'Pay-as-you-go plans need a wallet that can make contract deposits, which this wallet can’t do yet, so they can’t be bought here.'}
        </p>
      )}
      {anyKyc && (
        <p id={`${ids}-kyc`} className="footnote">
          <IdIcon />
          {props.kycReady
            ? 'Plans marked “ID check required” ask you to sign in with your wallet and confirm your identity before you pay.'
            : 'Plans marked “ID check required” need identity verification, which this wallet can’t do yet, so they can’t be bought here.'}
        </p>
      )}
    </section>
  )
}
