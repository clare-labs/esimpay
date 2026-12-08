// SEP-9 identity fields eSIM Pay asks for, with labels and client-side checks that mirror the
// backend's rules (backend/internal/kyc/kyc.go). The server stays the authority: its errors win.

export const KYC_FIELDS = [
  'first_name',
  'last_name',
  'birth_date',
  'email_address',
  'address_country_code',
  'id_type',
  'id_number',
] as const

export interface FieldMeta {
  label: string
  input: 'text' | 'email' | 'date' | 'select'
  max: number
  hint?: string
  autoComplete?: string
  choices?: string[]
}

export const FIELD_META: Record<string, FieldMeta> = {
  first_name: { label: 'First name', input: 'text', max: 100, autoComplete: 'given-name' },
  last_name: { label: 'Last name', input: 'text', max: 100, autoComplete: 'family-name' },
  birth_date: { label: 'Date of birth', input: 'date', max: 10, autoComplete: 'bday', hint: 'You must be 18 or older.' },
  email_address: { label: 'Email', input: 'email', max: 254, autoComplete: 'email' },
  address_country_code: {
    label: 'Country of residence',
    input: 'text',
    max: 3,
    hint: 'Three-letter code, like VNM or JPN.',
  },
  id_type: { label: 'ID type', input: 'select', max: 20, choices: ['passport', 'drivers_license', 'id_card'] },
  id_number: { label: 'ID number', input: 'text', max: 64, hint: 'Letters, digits, spaces and hyphens.' },
}

export const CHOICE_LABELS: Record<string, string> = {
  passport: 'Passport',
  drivers_license: 'Driver’s licence',
  id_card: 'National ID card',
}

export const fieldLabel = (name: string, description?: string) => FIELD_META[name]?.label ?? description ?? name

/** Orders field names like the form shows them; unknown names go last. */
export function sortFields(names: string[]) {
  const rank = (n: string) => {
    const i = (KYC_FIELDS as readonly string[]).indexOf(n)
    return i < 0 ? KYC_FIELDS.length : i
  }
  return [...names].sort((a, b) => rank(a) - rank(b) || a.localeCompare(b))
}

function isIsoDate(value: string) {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(value)) return false
  const d = new Date(`${value}T00:00:00Z`)
  return !Number.isNaN(d.getTime()) && d.toISOString().slice(0, 10) === value
}

/** Why `value` would be refused for field `name`, as a sentence, or null when it is fine. */
export function validateField(name: string, value: string, choices = FIELD_META[name]?.choices, now = new Date()): string | null {
  const label = fieldLabel(name)
  if (value.trim() === '') return `Enter your ${label.toLowerCase()}.`
  const max = FIELD_META[name]?.max
  if (max && [...value].length > max) return `${label} must be at most ${max} characters.`
  // eslint-disable-next-line no-control-regex
  if (/[\u0000-\u001f\u007f-\u009f]/.test(value)) return `${label} must not contain control characters.`
  switch (name) {
    case 'birth_date': {
      if (!isIsoDate(value)) return 'Enter a date like 1990-04-23.'
      const today = Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate())
      const born = Date.parse(`${value}T00:00:00Z`)
      if (born > today) return 'Date of birth can’t be in the future.'
      const adult = Date.UTC(now.getUTCFullYear() - 18, now.getUTCMonth(), now.getUTCDate())
      if (born > adult) return 'You must be at least 18 years old.'
      break
    }
    case 'email_address':
      if (!/^[^\s@<>()[\]\\,;:"]+@[^\s@<>()[\]\\,;:"]+\.[^\s@<>()[\]\\,;:".]+$/.test(value)) {
        return 'Enter an email address like name@example.com.'
      }
      break
    case 'address_country_code':
      if (!/^[A-Z]{3}$/.test(value)) return 'Enter a three-letter country code in capitals, like VNM.'
      break
    case 'id_number':
      if (!/^[A-Za-z0-9 -]+$/.test(value)) return 'Use only letters, digits, spaces and hyphens.'
      break
  }
  if (choices?.length && !choices.includes(value)) return `Choose one of: ${choices.map((c) => CHOICE_LABELS[c] ?? c).join(', ')}.`
  return null
}

/**
 * Maps a KYC server error like "birth_date must be at least 18 years ago" to its field, with the
 * field name swapped for its label. Returns null when the error names none of `names`.
 */
export function fieldError(error: string, names: string[]): { name: string; message: string } | null {
  for (const name of [...names].sort((a, b) => b.length - a.length)) {
    if (error.startsWith(`${name} `) || error.includes(`"${name}"`)) {
      const text = error.replace(name, fieldLabel(name)).replace(/"([^"]+)"/, '$1')
      return { name, message: `${text.charAt(0).toUpperCase()}${text.slice(1)}${/[.!?]$/.test(text) ? '' : '.'}` }
    }
  }
  return null
}

/** A made-up test person; never real data. Same as backend/cmd/testnet-kyc. */
export const SAMPLE_IDENTITY: Record<string, string> = {
  first_name: 'Test',
  last_name: 'Traveller',
  birth_date: '1990-04-23',
  email_address: 'test.traveller@example.com',
  address_country_code: 'VNM',
  id_type: 'passport',
  id_number: 'TEST-0001',
}
