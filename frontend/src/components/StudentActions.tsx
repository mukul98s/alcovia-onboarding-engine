import { useState } from 'react'
import { api, notifyDataChanged, type ActionResult } from '../api'

type Props = {
  id: string
  paused: boolean
  canResend: boolean
  escalatedOrFlagged: boolean
  compact?: boolean
}

// Manual overrides for one student. Pause and "mark resolved" ask for an
// optional reason, which goes into the student's admin action log.
export function StudentActions({ id, paused, canResend, escalatedOrFlagged, compact }: Props) {
  const [asking, setAsking] = useState<'pause' | 'resolve' | null>(null)
  const [text, setText] = useState('')
  const [busy, setBusy] = useState(false)
  const [result, setResult] = useState<{ ok: boolean; text: string } | null>(null)

  async function run(action: string, body: object = {}) {
    setBusy(true)
    setResult(null)
    try {
      const r = await api.post<ActionResult>(`/admin/students/${id}/${action}`, body)
      setResult({ ok: true, text: r.message })
      setAsking(null)
      setText('')
      notifyDataChanged()
    } catch (e) {
      setResult({ ok: false, text: (e as Error).message })
    } finally {
      setBusy(false)
    }
  }

  if (asking) {
    return (
      <div className="row actions">
        <input
          autoFocus
          value={text}
          onChange={(e) => setText(e.target.value)}
          placeholder={asking === 'pause' ? 'Reason (optional), e.g. parent asked for a week' : 'Note (optional), e.g. called parent'}
        />
        <button
          className="primary"
          disabled={busy}
          onClick={() => run(asking, asking === 'pause' ? { reason: text } : { note: text })}
        >
          {asking === 'pause' ? 'Pause automation' : 'Mark resolved'}
        </button>
        <button disabled={busy} onClick={() => setAsking(null)}>
          Cancel
        </button>
      </div>
    )
  }

  return (
    <div className={`row actions ${compact ? 'compact' : ''}`}>
      {paused ? (
        <button disabled={busy} onClick={() => run('resume')}>
          Resume automation
        </button>
      ) : (
        <button disabled={busy} onClick={() => setAsking('pause')}>
          Pause automation
        </button>
      )}
      {canResend && (
        <button
          disabled={busy}
          title="Send the current step's link once more (a fresh form link, or the app link)"
          onClick={() => run('resend', { request_id: crypto.randomUUID() })}
        >
          Resend current step
        </button>
      )}
      {escalatedOrFlagged && (
        <button disabled={busy} onClick={() => setAsking('resolve')}>
          Mark resolved
        </button>
      )}
      {result && <span className={result.ok ? 'ok small' : 'error small'}>{result.text}</span>}
    </div>
  )
}
