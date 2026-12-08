type Rgb = [number, number, number]

const DARK_SURFACE: Rgb = [0x18, 0x21, 0x2d]
const LIGHT_SURFACE: Rgb = [0xff, 0xff, 0xff]
const DARK_INK = '#0f1620'

function parseHex(value: string): Rgb | null {
  const m = /^#?([0-9a-f]{3}|[0-9a-f]{6})$/i.exec(value.trim())
  if (!m) return null
  const hex = m[1].length === 3 ? [...m[1]].map((c) => c + c).join('') : m[1]
  return [0, 2, 4].map((i) => parseInt(hex.slice(i, i + 2), 16)) as Rgb
}

function toHex(rgb: Rgb) {
  return '#' + rgb.map((c) => Math.round(c).toString(16).padStart(2, '0')).join('')
}

function luminance(rgb: Rgb) {
  const [r, g, b] = rgb.map((c) => {
    const v = c / 255
    return v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4
  })
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}

export function contrast(a: Rgb, b: Rgb) {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x)
  return (hi + 0.05) / (lo + 0.05)
}

function mix(a: Rgb, b: Rgb, t: number): Rgb {
  return [0, 1, 2].map((i) => a[i] + (b[i] - a[i]) * t) as Rgb
}

/** Moves `rgb` toward `target` until it reaches `ratio` against `surface`. */
function reach(rgb: Rgb, target: Rgb, surface: Rgb, ratio: number) {
  for (let t = 0; t <= 1; t += 0.05) {
    const c = mix(rgb, target, t)
    if (contrast(c, surface) >= ratio) return c
  }
  return target
}

const onColor = (bg: Rgb) => (contrast([255, 255, 255], bg) >= 4.5 ? '#ffffff' : DARK_INK)

/**
 * Turns a host's brand colour into the four accent tokens. The colour is darkened (light theme) or
 * lightened (dark theme) just enough to keep AA contrast for links and button text.
 * Returns null for anything that is not a hex colour.
 */
export function accentTokens(accent: string): Record<string, string> | null {
  const rgb = parseHex(accent)
  if (!rgb) return null
  const light = reach(rgb, [0, 0, 0], LIGHT_SURFACE, 4.5)
  const dark = reach(rgb, [255, 255, 255], DARK_SURFACE, 4.5)
  return {
    '--accent-light': toHex(light),
    '--accent-dark': toHex(dark),
    '--on-accent-light': onColor(light),
    '--on-accent-dark': onColor(dark),
  }
}

