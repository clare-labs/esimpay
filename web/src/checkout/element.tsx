import { StrictMode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import tokens from '../shared/tokens.css?inline'
import { registerFont } from '../shared/font'
import type { DepositFunction, PayFunction, ShareKycFunction, SignChallengeFunction } from './api'
import { Checkout, type Theme } from './Checkout'
import styles from './checkout.css?inline'

export const TAG = 'esim-pay-checkout'

/**
 * `<esim-pay-checkout api-base="https://…" account="G…" theme="auto" accent="#0b6e66">`, plus the
 * `pay`, `deposit`, `signChallenge` and `shareKyc` properties.
 * Everything renders in a shadow root: host styles cannot reach in and ours cannot leak out.
 */
export class EsimPayCheckout extends HTMLElement {
  static observedAttributes = ['api-base', 'account', 'theme', 'accent']

  #root: Root | null = null
  #pay: PayFunction | undefined
  #deposit: DepositFunction | undefined
  #signChallenge: SignChallengeFunction | undefined
  #shareKyc: ShareKycFunction | undefined

  constructor() {
    super()
    // A property set before the element was defined lands on the instance and would shadow the setter.
    for (const name of ['pay', 'deposit', 'signChallenge', 'shareKyc'] as const) {
      if (Object.hasOwn(this, name)) {
        const value = (this as Record<string, unknown>)[name]
        delete (this as Record<string, unknown>)[name]
        const fn = typeof value === 'function' ? value : undefined
        if (name === 'pay') this.#pay = fn as PayFunction | undefined
        else if (name === 'deposit') this.#deposit = fn as DepositFunction | undefined
        else if (name === 'signChallenge') this.#signChallenge = fn as SignChallengeFunction | undefined
        else this.#shareKyc = fn as ShareKycFunction | undefined
      }
    }
  }

  get pay() {
    return this.#pay
  }
  set pay(fn: PayFunction | undefined) {
    this.#pay = typeof fn === 'function' ? fn : undefined
    this.#render()
  }

  get deposit() {
    return this.#deposit
  }
  set deposit(fn: DepositFunction | undefined) {
    this.#deposit = typeof fn === 'function' ? fn : undefined
    this.#render()
  }

  get signChallenge() {
    return this.#signChallenge
  }
  set signChallenge(fn: SignChallengeFunction | undefined) {
    this.#signChallenge = typeof fn === 'function' ? fn : undefined
    this.#render()
  }

  get shareKyc() {
    return this.#shareKyc
  }
  set shareKyc(fn: ShareKycFunction | undefined) {
    this.#shareKyc = typeof fn === 'function' ? fn : undefined
    this.#render()
  }

  get account() {
    return this.getAttribute('account') ?? ''
  }
  set account(value: string) {
    this.setAttribute('account', value)
  }

  get apiBase() {
    return this.getAttribute('api-base') ?? ''
  }
  set apiBase(value: string) {
    this.setAttribute('api-base', value)
  }

  get theme(): Theme {
    const t = this.getAttribute('theme')
    return t === 'light' || t === 'dark' ? t : 'auto'
  }
  set theme(value: Theme) {
    this.setAttribute('theme', value)
  }

  get accent() {
    return this.getAttribute('accent') ?? ''
  }
  set accent(value: string) {
    this.setAttribute('accent', value)
  }

  connectedCallback() {
    if (!this.shadowRoot) {
      registerFont()
      this.attachShadow({ mode: 'open' })
    }
    this.#render()
  }

  disconnectedCallback() {
    // Moving the element in the DOM disconnects and reconnects it; only unmount if it stays out.
    queueMicrotask(() => {
      if (!this.isConnected && this.#root) {
        this.#root.unmount()
        this.#root = null
        this.shadowRoot?.replaceChildren()
      }
    })
  }

  attributeChangedCallback() {
    this.#render()
  }

  #render() {
    // On upgrade, attribute callbacks run before connectedCallback has attached the shadow root.
    if (!this.isConnected || !this.shadowRoot) return
    if (!this.#root) {
      const style = document.createElement('style')
      style.textContent = tokens + styles
      const mount = document.createElement('div')
      this.shadowRoot.append(style, mount)
      this.#root = createRoot(mount)
    }
    this.#root.render(
      <StrictMode>
        <Checkout
          apiBase={this.apiBase}
          pay={this.#pay}
          deposit={this.#deposit}
          signChallenge={this.#signChallenge}
          shareKyc={this.#shareKyc}
          account={this.account || undefined}
          theme={this.theme}
          accent={this.accent || undefined}
        />
      </StrictMode>,
    )
  }
}

export function defineCheckout() {
  if (!customElements.get(TAG)) customElements.define(TAG, EsimPayCheckout)
}

declare global {
  interface HTMLElementTagNameMap {
    [TAG]: EsimPayCheckout
  }
}

declare module 'react' {
  // eslint-disable-next-line @typescript-eslint/no-namespace
  namespace JSX {
    interface IntrinsicElements {
      'esim-pay-checkout': DetailedHTMLProps<HTMLAttributes<EsimPayCheckout>, EsimPayCheckout> & {
        'api-base'?: string
        account?: string
        theme?: Theme
        accent?: string
        pay?: PayFunction
        deposit?: DepositFunction
        signChallenge?: SignChallengeFunction
        shareKyc?: ShareKycFunction
      }
    }
  }
}
