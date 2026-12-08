import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { App } from './App'
import { defineCheckout } from './checkout/element'
import { registerFont } from './shared/font'
import './shared/tokens.css'
import './app.css'

registerFont()
// Defined before the first render so React sets `pay` as a property, not an attribute.
defineCheckout()

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <App />
  </StrictMode>,
)
