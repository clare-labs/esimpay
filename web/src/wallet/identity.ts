import { KYC_FIELDS } from '../shared/kyc'

// A test identity kept next to the test key, in this browser only. Never real data.
const IDENTITY_KEY = 'esim-demo-wallet:identity'

export type Identity = Record<string, string>

function clean(value: unknown): Identity {
  const out: Identity = {}
  if (!value || typeof value !== 'object') return out
  for (const name of KYC_FIELDS) {
    const v = (value as Record<string, unknown>)[name]
    if (typeof v === 'string' && v.trim() !== '') out[name] = v
  }
  return out
}

export function loadIdentity(): Identity {
  try {
    return clean(JSON.parse(localStorage.getItem(IDENTITY_KEY) ?? 'null'))
  } catch {
    return {}
  }
}

/** Stores the non-empty known fields; an empty identity removes the entry. Returns what was stored. */
export function saveIdentity(identity: Identity): Identity {
  const stored = clean(identity)
  if (Object.keys(stored).length) localStorage.setItem(IDENTITY_KEY, JSON.stringify(stored))
  else localStorage.removeItem(IDENTITY_KEY)
  return stored
}

export function forgetIdentity() {
  localStorage.removeItem(IDENTITY_KEY)
}

/** The stored values for the requested fields only, or null when the wallet has none of them. */
export function pickShared(identity: Identity, requested: string[]): Identity | null {
  const picked = Object.fromEntries(requested.filter((n) => identity[n]).map((n) => [n, identity[n]]))
  return Object.keys(picked).length ? picked : null
}
