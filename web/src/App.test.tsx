import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'
import { App } from './App'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

it.each([
  [200, 'Backend is reachable'],
  [502, 'Backend is unreachable'],
])('shows the result of a %i health check', async (code, text) => {
  const fetchMock = vi.fn().mockResolvedValue(new Response(null, { status: code }))
  vi.stubGlobal('fetch', fetchMock)

  render(<App />)

  expect(await screen.findByText(text)).toBeTruthy()
  expect(fetchMock).toHaveBeenCalledWith('/api/healthz', expect.anything())
})
