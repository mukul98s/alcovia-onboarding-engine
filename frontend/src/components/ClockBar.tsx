import { useEffect, useState } from 'react'
import { api, notifyDataChanged, type ClockState } from '../api'

// Demo control: shows simulated IST time and lets the reviewer fast-forward it.
// Advancing also runs every job that became due, so reminders appear at once.
export function ClockBar() {
  const [clock, setClock] = useState<ClockState | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    api.get<ClockState>('/admin/clock').then(setClock, (e) => setError(e.message))
  }, [])

  async function run(fn: () => Promise<ClockState>) {
    setBusy(true)
    try {
      setClock(await fn())
      setError(null)
      notifyDataChanged()
    } catch (e) {
      setError((e as Error).message)
    } finally {
      setBusy(false)
    }
  }

  const advance = (minutes: number) => run(() => api.post<ClockState>('/admin/clock/advance', { minutes }))

  function resetDemo() {
    if (confirm('Delete all students, messages and jobs, and reset the clock? Settings are kept.')) {
      run(() => api.post<ClockState>('/admin/dev/reset'))
    }
  }

  const offsetHours = clock ? clock.offset_seconds / 3600 : 0

  return (
    <div className="clockbar">
      <span>
        <strong>Simulated time:</strong> {clock ? clock.now_ist : '…'}
        {offsetHours > 0 && <span className="muted"> (+{offsetHours.toFixed(1)}h)</span>}
      </span>
      <button disabled={busy} onClick={() => advance(60)}>+1h</button>
      <button disabled={busy} onClick={() => advance(240)}>+4h</button>
      <button disabled={busy} onClick={() => advance(12 * 60)}>+12h</button>
      <button disabled={busy} onClick={() => advance(24 * 60)}>+1 day</button>
      {clock?.jobs_run !== undefined && <span className="muted">ran {clock.jobs_run} job(s)</span>}
      {error && <span className="error">{error}</span>}
      <span className="spacer" />
      <button disabled={busy} className="danger" onClick={resetDemo}>Reset demo data</button>
    </div>
  )
}
