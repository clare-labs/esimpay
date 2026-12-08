import fontUrl from '../fonts/instrument-sans-latin.woff2'

// Instrument Sans (SIL OFL, see ../fonts/OFL.txt), registered under our own family name so a host
// page's fonts and ours cannot collide. @font-face inside a shadow root is ignored by browsers,
// so the FontFace API is the one way the embedded module can bring its font.
let registered = false

export function registerFont() {
  if (registered || typeof FontFace === 'undefined') return
  registered = true
  const face = new FontFace('EsimPay Sans', `url(${fontUrl}) format('woff2')`, {
    weight: '400 700',
    stretch: '75% 100%',
    display: 'swap',
  })
  document.fonts.add(face)
  face.load().catch(() => {}) // the system fallback in --font takes over
}
