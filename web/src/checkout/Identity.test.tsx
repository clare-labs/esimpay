import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { FIELD_META, KYC_FIELDS, SAMPLE_IDENTITY } from '../shared/kyc'
import type { Order, Plan, ShareKycFunction, SignChallengeFunction } from './api'
import { Checkout } from './Checkout'

const API = '/api'
const ACCOUNT = 'GAIH3ULLFQ4DGSECF2AR555KZ4KNDGEKN4AFI4SU2M7B43MGK3QJZNSR'
const SIGNING_KEY = 'GBKCXX2PEZVBTROARZFZY4O7U4OAEIWQ2V7NJ4U3CWTVTCK7ZGJSBBRW'
const KYC = 'https://kyc.test/kyc'

const plans: Plan[] = [
  { id: 'jp-1gb-7d', country: 'JP', country_name: 'Japan', data_mb: 1024, validity_days: 7, price_usdc: '5.1800000', kyc_required: false },
  { id: 'jp-20gb-30d', country: 'JP', country_name: 'Japan', data_mb: 20480, validity_days: 30, price_usdc: '36.2300000', kyc_required: true },
]

const order = (planId: string): Order => ({
  id: 'ord-1',
  plan_id: planId,
  amount_usdc: '36.2300000',
  asset_code: 'USDC',
  asset_issuer: 'GBBD47IF6LWK7P7MDEVSCWR7DPUWV3NY3DTQEVFL4NAT4AQH3ZLLFLA5',
  pay_to: 'GB35QRA35C5GCI6BXP4XTISOQGCFYVEBVZGYGWKZLCW6SVI2IH367ETA',
  memo_type: 'text',
  memo: 'memo123',
  status: 'pending',
  created_at: new Date().toISOString(),
  expires_at: new Date(Date.now() + 15 * 60_000).toISOString(),
})

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status })

/** A fake eSIM Pay API with SEP-1, SEP-10 and SEP-12, holding the stored identity in `values`. */
function backend(options: { values?: Record<string, string>; putError?: string; expiredTokens?: string[] } = {}) {
  const state = { values: { ...options.values }, puts: [] as Record<string, string>[], tokens: 0, calls: [] as string[] }
  const fetchMock = vi.fn(async (url: string, init?: RequestInit) => {
    const method = init?.method ?? 'GET'
    state.calls.push(`${method} ${url}`)
    const auth = new Headers(init?.headers).get('Authorization') ?? ''
    const authorised = auth.startsWith('Bearer tok-') && !options.expiredTokens?.includes(auth.slice(7))
    if (url === `${API}/plans`) return json(plans)
    if (url === `${API}/.well-known/stellar.toml`) {
      return new Response(
        `NETWORK_PASSPHRASE="Test SDF Network ; September 2015"\nSIGNING_KEY="${SIGNING_KEY}"\nWEB_AUTH_ENDPOINT="https://kyc.test/auth"\nKYC_SERVER="${KYC}"\n`,
      )
    }
    if (url === `https://kyc.test/auth?account=${ACCOUNT}`) {
      return json({ transaction: 'challenge-xdr', network_passphrase: 'Test SDF Network ; September 2015' })
    }
    if (url === 'https://kyc.test/auth' && method === 'POST') return json({ token: `tok-${++state.tokens}` })
    if (url === `${KYC}/customer`) {
      if (!authorised) return json({ error: 'invalid token' }, 401)
      if (method === 'PUT') {
        const body = JSON.parse(String(init!.body))
        state.puts.push(body)
        if (options.putError) return json({ error: options.putError }, 400)
        Object.assign(state.values, body)
        return json({ id: 'c1' }, 202)
      }
      const missing = KYC_FIELDS.filter((n) => !state.values[n])
      return missing.length
        ? json({
            status: 'NEEDS_INFO',
            fields: Object.fromEntries(missing.map((n) => [n, { type: 'string', description: n, choices: FIELD_META[n].choices }])),
          })
        : json({ status: 'ACCEPTED' })
    }
    if (url === `${API}/orders` && method === 'POST') {
      const { plan_id } = JSON.parse(String(init!.body))
      return json(order(plan_id), 201)
    }
    throw new Error(`unexpected request ${method} ${url}`)
  })
  vi.stubGlobal('fetch', fetchMock)
  return { state, fetchMock }
}

function setup(props: { signChallenge?: SignChallengeFunction; shareKyc?: ShareKycFunction; account?: string } = {}) {
  const pay = vi.fn()
  render(<Checkout apiBase={API} pay={pay} account={ACCOUNT} {...props} />)
  return pay
}

async function pickIdPlan() {
  fireEvent.click(await screen.findByRole('button', { name: /^Japan/ }))
  fireEvent.click(screen.getByRole('button', { name: /^20 GB for 30 days/ }))
}

const formInputNames = () => [...document.querySelectorAll('.kyc-form [name]')].map((e) => e.getAttribute('name'))

const signs = () => vi.fn<SignChallengeFunction>().mockResolvedValue('signed-challenge')

beforeEach(() => {
  localStorage.clear()
  sessionStorage.clear()
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

it('already accepted: signs in, skips sharing and goes straight to review, then orders with the token', async () => {
  const { state, fetchMock } = backend({ values: SAMPLE_IDENTITY })
  const signChallenge = signs()
  const shareKyc = vi.fn<ShareKycFunction>()
  setup({ signChallenge, shareKyc })
  await pickIdPlan()

  expect(await screen.findByRole('heading', { name: 'Review your eSIM' })).toBeTruthy()
  expect(signChallenge).toHaveBeenCalledWith({
    transaction: 'challenge-xdr',
    networkPassphrase: 'Test SDF Network ; September 2015',
    serverSigningKey: SIGNING_KEY,
    homeDomain: 'kyc.test',
  })
  expect(shareKyc).not.toHaveBeenCalled()
  expect(within(screen.getByRole('list', { name: 'Checkout steps' })).getByText('Payment').getAttribute('aria-current')).toBe('step')

  fireEvent.click(screen.getByRole('button', { name: 'Pay 36.23 USDC' }))
  await waitFor(() => expect(state.calls).toContain('POST /api/orders'))
  const [, init] = fetchMock.mock.calls.find(([url]) => url === '/api/orders')!
  expect(new Headers(init!.headers).get('Authorization')).toBe('Bearer tok-1')
  // The token is held in memory only.
  expect(JSON.stringify({ ...localStorage }) + JSON.stringify({ ...sessionStorage })).not.toContain('tok-1')
})

it('wallet shares all: sends only the requested fields and names them, not their values', async () => {
  const { state } = backend()
  const shareKyc = vi.fn<ShareKycFunction>().mockResolvedValue({ ...SAMPLE_IDENTITY, photo_id_front: 'x' })
  setup({ signChallenge: signs(), shareKyc })
  await pickIdPlan()

  expect(await screen.findByRole('heading', { name: 'Your wallet shared your details' })).toBeTruthy()
  expect(shareKyc).toHaveBeenCalledWith({
    requested: KYC_FIELDS.map((name) => ({ name, description: name })),
    recipient: KYC,
  })
  expect(state.puts).toEqual([SAMPLE_IDENTITY])
  const list = screen.getByRole('list', { name: 'Details shared by your wallet' })
  expect(within(list).getAllByRole('listitem').map((li) => li.textContent)).toEqual(KYC_FIELDS.map((n) => FIELD_META[n].label))
  expect(list.textContent).not.toContain('Traveller')

  fireEvent.click(screen.getByRole('button', { name: 'Continue to payment' }))
  expect(await screen.findByRole('heading', { name: 'Review your eSIM' })).toBeTruthy()
})

it('wallet shares some: sends those, then the form asks for exactly the rest', async () => {
  const partial = { first_name: 'Test', last_name: 'Traveller', email_address: 'test.traveller@example.com' }
  const { state } = backend()
  setup({ signChallenge: signs(), shareKyc: vi.fn<ShareKycFunction>().mockResolvedValue(partial) })
  await pickIdPlan()

  expect(await screen.findByRole('heading', { name: 'Add the missing details' })).toBeTruthy()
  expect(state.puts).toEqual([partial])
  expect(formInputNames()).toEqual(['birth_date', 'address_country_code', 'id_type', 'id_number'])
  expect(screen.getByText(/Your wallet shared your first name, last name and email/)).toBeTruthy()

  fireEvent.change(screen.getByLabelText('Date of birth'), { target: { value: '1990-04-23' } })
  fireEvent.change(screen.getByLabelText('Country of residence'), { target: { value: 'vnm' } })
  fireEvent.change(screen.getByLabelText('ID type'), { target: { value: 'passport' } })
  fireEvent.change(screen.getByLabelText('ID number'), { target: { value: 'TEST-0001' } })
  fireEvent.click(screen.getByRole('button', { name: 'Confirm identity' }))

  expect(await screen.findByRole('heading', { name: 'Review your eSIM' })).toBeTruthy()
  expect(state.puts[1]).toEqual({ birth_date: '1990-04-23', address_country_code: 'VNM', id_type: 'passport', id_number: 'TEST-0001' })
})

it('wallet declines: the form asks for all seven fields, with the testnet note', async () => {
  const { state } = backend()
  setup({ signChallenge: signs(), shareKyc: vi.fn<ShareKycFunction>().mockResolvedValue(null) })
  await pickIdPlan()

  expect(await screen.findByRole('heading', { name: 'Confirm your identity' })).toBeTruthy()
  expect(formInputNames()).toEqual([...KYC_FIELDS])
  expect(screen.getByText('Testnet demo.')).toBeTruthy()
  expect(state.puts).toEqual([])
  expect((screen.getByLabelText('Email') as HTMLInputElement).type).toBe('email')
  expect((screen.getByLabelText('Date of birth') as HTMLInputElement).type).toBe('date')
  expect(screen.getByLabelText('ID type').tagName).toBe('SELECT')

  // Client-side checks mirror the server's: nothing is sent while a field is wrong.
  fireEvent.click(screen.getByRole('button', { name: 'Confirm identity' }))
  expect(await screen.findByText('Enter your first name.')).toBeTruthy()
  expect(screen.getByLabelText('First name').getAttribute('aria-invalid')).toBe('true')
  expect(state.puts).toEqual([])
})

it('with signChallenge but no shareKyc, the module always uses its own form', async () => {
  backend()
  setup({ signChallenge: signs() })
  await pickIdPlan()
  expect(await screen.findByRole('heading', { name: 'Confirm your identity' })).toBeTruthy()
  expect(formInputNames()).toEqual([...KYC_FIELDS])
})

it('without host functions (or without signChallenge) the ID-check plan stays blocked', async () => {
  for (const props of [{}, { shareKyc: vi.fn<ShareKycFunction>() }, { signChallenge: signs(), account: '' }]) {
    const { state } = backend()
    setup(props)
    fireEvent.click(await screen.findByRole('button', { name: /^Japan/ }))
    const plan = screen.getByRole('button', { name: /^20 GB for 30 days/ }) as HTMLButtonElement
    expect(plan.disabled).toBe(true)
    expect(screen.getByText(/which this wallet can’t do yet/)).toBeTruthy()
    expect(state.calls.filter((c) => !c.endsWith('/api/plans'))).toEqual([])
    cleanup()
  }
})

it('shows a server validation error on the field it names', async () => {
  const { state } = backend({ putError: 'email_address must be a plain address like name@example.com' })
  setup({ signChallenge: signs(), shareKyc: vi.fn<ShareKycFunction>().mockResolvedValue(null) })
  await pickIdPlan()
  await screen.findByRole('heading', { name: 'Confirm your identity' })

  for (const n of KYC_FIELDS) fireEvent.change(document.querySelector(`.kyc-form [name="${n}"]`)!, { target: { value: SAMPLE_IDENTITY[n] } })
  fireEvent.click(screen.getByRole('button', { name: 'Confirm identity' }))

  const message = await screen.findByText('Email must be a plain address like name@example.com.', { selector: '.field-error' })
  const email = screen.getByLabelText('Email')
  expect(email.getAttribute('aria-invalid')).toBe('true')
  expect(email.getAttribute('aria-describedby')).toContain(message.id)
  await waitFor(() => expect(document.activeElement).toBe(email))
  expect(state.puts).toHaveLength(1)
  expect(screen.queryByRole('heading', { name: 'Review your eSIM' })).toBeNull()
})

it('when the person cancels signing, says so and offers to try again', async () => {
  const { state } = backend({ values: SAMPLE_IDENTITY })
  const signChallenge = vi.fn<SignChallengeFunction>().mockRejectedValueOnce(new Error('You cancelled the sign-in.'))
  signChallenge.mockResolvedValue('signed-challenge')
  setup({ signChallenge })
  await pickIdPlan()

  const alert = await screen.findByRole('alert')
  expect(alert.textContent).toContain('You’re not signed in')
  expect(alert.textContent).toContain('You cancelled the sign-in.')
  expect(state.calls.filter((c) => c.includes('/kyc/'))).toEqual([])

  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  expect(await screen.findByRole('heading', { name: 'Review your eSIM' })).toBeTruthy()
})

it('signs in again once, quietly, when the token expired mid-flow', async () => {
  backend({ values: SAMPLE_IDENTITY, expiredTokens: ['tok-1'] })
  const signChallenge = signs()
  setup({ signChallenge })
  await pickIdPlan()
  expect(await screen.findByRole('heading', { name: 'Review your eSIM' })).toBeTruthy()
  expect(signChallenge).toHaveBeenCalledTimes(2)
  expect(screen.queryByRole('alert')).toBeNull()
})

it('a plan without the ID-check mark triggers no sign-in', async () => {
  const { state } = backend()
  const signChallenge = signs()
  const shareKyc = vi.fn<ShareKycFunction>()
  const pay = setup({ signChallenge, shareKyc })
  pay.mockResolvedValue('a'.repeat(64))
  fireEvent.click(await screen.findByRole('button', { name: /^Japan/ }))
  fireEvent.click(screen.getByRole('button', { name: /^1 GB for 7 days/ }))
  fireEvent.click(await screen.findByRole('button', { name: /^Pay/ }))
  await waitFor(() => expect(pay).toHaveBeenCalled())

  expect(signChallenge).not.toHaveBeenCalled()
  expect(shareKyc).not.toHaveBeenCalled()
  expect(state.calls).toEqual(['GET /api/plans', 'POST /api/orders'])
})
