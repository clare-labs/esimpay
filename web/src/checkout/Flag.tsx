import type { ReactNode } from 'react'

// Bar layouts for the Korean trigrams: true = solid bar, false = broken bar.
function trigram(x: number, y: number, angle: number, bars: boolean[]) {
  return (
    <g transform={`translate(${x} ${y}) rotate(${angle})`} fill="#000">
      {bars.map((solid, i) =>
        solid ? (
          <rect key={i} x={-3} y={-2.6 + i * 1.8} width={6} height={1.1} />
        ) : (
          <g key={i}>
            <rect x={-3} y={-2.6 + i * 1.8} width={2.6} height={1.1} />
            <rect x={0.4} y={-2.6 + i * 1.8} width={2.6} height={1.1} />
          </g>
        ),
      )}
    </g>
  )
}

// shortcut: hand-drawn flags for the catalogue's countries only; others get a code badge. Add a flag set once the catalogue grows.
const flags: Record<string, ReactNode> = {
  JP: (
    <>
      <rect width="36" height="24" fill="#fff" />
      <circle cx="18" cy="12" r="7.2" fill="#bc002d" />
    </>
  ),
  KR: (
    <>
      <rect width="36" height="24" fill="#fff" />
      <g transform="rotate(33.69 18 12)">
        <path d="M12 12a6 6 0 0 1 12 0a3 3 0 0 1-6 0a3 3 0 0 0-6 0z" fill="#cd2e3a" />
        <path d="M24 12a6 6 0 0 1-12 0a3 3 0 0 1 6 0a3 3 0 0 0 6 0z" fill="#0047a0" />
      </g>
      {trigram(7.6, 5.1, -56.31, [true, true, true])}
      {trigram(28.4, 18.9, -56.31, [false, false, false])}
      {trigram(28.4, 5.1, 56.31, [false, true, false])}
      {trigram(7.6, 18.9, 56.31, [true, false, true])}
    </>
  ),
  VN: (
    <>
      <rect width="36" height="24" fill="#da251d" />
      <polygon
        points="18,5 19.57,9.84 24.66,9.84 20.54,12.83 22.11,17.66 18,14.67 13.89,17.66 15.46,12.83 11.34,9.84 16.43,9.84"
        fill="#ffcd00"
      />
    </>
  ),
  TH: (
    <>
      <rect width="36" height="24" fill="#a51931" />
      <rect y="4" width="36" height="16" fill="#f4f5f8" />
      <rect y="8" width="36" height="8" fill="#2d2a4a" />
    </>
  ),
}

/** Decorative: the country name is always shown next to it. */
export function Flag({ country, size = 'md' }: { country: string; size?: 'md' | 'lg' }) {
  const art = flags[country.toUpperCase()]
  if (!art) {
    return (
      <span className={`flag flag-${size} flag-code`} aria-hidden="true">
        {country.toUpperCase()}
      </span>
    )
  }
  return (
    <svg className={`flag flag-${size}`} viewBox="0 0 36 24" aria-hidden="true" focusable="false">
      {art}
    </svg>
  )
}
