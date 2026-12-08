import { StrictMode } from 'react'
import { createRoot, type Root } from 'react-dom/client'
import tokens from '../shared/tokens.css?inline'
import { registerFont } from '../shared/font'
import type { PayFunction } from './api'
import { Checkout, type Theme } from './Checkout'
import styles from './checkout.css?inline'

export const TAG = 'esim-pay-checkout'

/**
 * `<esim-pay-checkout api-base="https://…" theme="auto" accent="#0b6e66">`, plus the `pay` property.
 * Everything renders in a shadow root: host styles cannot reach in and ours cannot leak out.
 */
export class EsimPayCheckout extends HTMLElement {
  static observedAttributes = ['api-base', 'theme', 'accent']

  #root: Root | null = null
  #pay: PayFunction | undefined

  constructor() {
    super()
    // A `pay` set before the element was defined lands on the instance and would shadow the setter.
    if (Object.hasOwn(this, 'pay')) {
      const value = (this as { pay?: PayFunction }).pay
      delete (this as { pay?: PayFunction }).pay
      this.#pay = value
    }
  }

  get pay() {
    return this.#pay
  }
  set pay(fn: PayFunction | undefined) {
    this.#pay = typeof fn === 'function' ? fn : undefined
    this.#render()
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
        <Checkout apiBase={this.apiBase} pay={this.#pay} theme={this.theme} accent={this.accent || undefined} />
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
        theme?: Theme
        accent?: string
        pay?: PayFunction
      }
    }
  }
}
