import type { InputHTMLAttributes } from 'react'
import { CHOICE_LABELS, FIELD_META } from './kyc'

/** The input for one SEP-9 field: a select for choices, otherwise a text, email or date input. */
export function KycInput({ name, type, choices, value, onValue, ...rest }: {
  name: string
  type?: string // the SEP-12 type the server gave, for fields without metadata here
  choices?: string[]
  value: string
  onValue: (value: string) => void
} & Omit<InputHTMLAttributes<HTMLInputElement & HTMLSelectElement>, 'type' | 'value' | 'onChange'>) {
  const meta = FIELD_META[name]
  const options = choices ?? meta?.choices
  if (options) {
    return (
      <select name={name} value={value} onChange={(e) => onValue(e.target.value)} {...rest}>
        <option value="">Choose…</option>
        {options.map((c) => (
          <option key={c} value={c}>
            {CHOICE_LABELS[c] ?? c}
          </option>
        ))}
      </select>
    )
  }
  const upper = name === 'address_country_code'
  return (
    <input
      name={name}
      type={meta?.input === 'email' || meta?.input === 'date' ? meta.input : type === 'date' ? 'date' : 'text'}
      autoComplete={meta?.autoComplete ?? 'off'}
      maxLength={meta?.max}
      spellCheck={false}
      autoCapitalize={upper ? 'characters' : undefined}
      value={value}
      onChange={(e) => onValue(upper ? e.target.value.toUpperCase() : e.target.value)}
      {...rest}
    />
  )
}
