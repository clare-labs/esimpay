/** "5.1800000" -> "5.18", "12.5000001" -> "12.5000001". At least two decimals. */
export function formatAmount(amount: string) {
  const [whole, fraction = ''] = amount.split('.')
  return `${whole}.${fraction.replace(/0+$/, '').padEnd(2, '0')}`
}

export function formatData(mb: number) {
  return mb >= 1024 ? `${+(mb / 1024).toFixed(1)} GB` : `${mb} MB`
}

export function formatDays(days: number) {
  return days === 1 ? '1 day' : `${days} days`
}

export function formatCountdown(ms: number) {
  const total = Math.max(0, Math.ceil(ms / 1000))
  return `${Math.floor(total / 60)}:${String(total % 60).padStart(2, '0')}`
}

export function shortKey(key: string) {
  return key.length > 12 ? `${key.slice(0, 6)}…${key.slice(-6)}` : key
}

export function explorerTx(hash: string) {
  return `https://stellar.expert/explorer/testnet/tx/${encodeURIComponent(hash)}`
}

/** Splits an eSIM activation string `LPA:1$<SM-DP+ address>$<matching ID>`. */
export function parseLpa(lpa: string) {
  const [, address = '', code = ''] = lpa.split('$')
  return { address, code }
}
