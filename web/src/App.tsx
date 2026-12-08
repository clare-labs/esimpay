import { useEffect, useState } from 'react'

export function App() {
  const [status, setStatus] = useState('Checking backend…')

  useEffect(() => {
    fetch('/api/healthz', { signal: AbortSignal.timeout(5000) })
      .then((res) => setStatus(res.ok ? 'Backend is reachable' : 'Backend is unreachable'))
      .catch(() => setStatus('Backend is unreachable'))
  }, [])

  return (
    <main>
      <h1>eSIM Pay</h1>
      <p role="status">{status}</p>
    </main>
  )
}
