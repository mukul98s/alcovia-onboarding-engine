import { useState } from 'react'
import { api, notifyDataChanged } from '../api'

type Fields = {
  student_name: string
  student_phone: string
  parent_name: string
  parent_phone: string
  parent_email: string
}

const sample: Fields = {
  student_name: 'Aarav Shah',
  student_phone: '98765 43210',
  parent_name: 'Neha Shah',
  parent_phone: '98765 00000',
  parent_email: 'neha@example.com',
}

type SimResult = { payment_id: string; webhook_status: number; webhook_response: { status: string; error?: string } }

// Both Stage 1 triggers: "Simulate payment" goes through the signed Razorpay
// webhook; "Grant trial" is the admin path. Both end up in the same Enroll().
export function EnrollForm() {
  const [mode, setMode] = useState<'payment' | 'trial'>('payment')
  const [f, setF] = useState<Fields>(sample)
  // One request id per form fill: double-clicking "Grant trial" enrolls once.
  const [requestId, setRequestId] = useState(() => crypto.randomUUID())
  const [lastPayment, setLastPayment] = useState<string | null>(null)
  const [msg, setMsg] = useState<{ ok: boolean; text: string } | null>(null)
  const [busy, setBusy] = useState(false)

  const set = (k: keyof Fields) => (e: React.ChangeEvent<HTMLInputElement>) => setF({ ...f, [k]: e.target.value })

  async function submit(replayPaymentId?: string) {
    setBusy(true)
    setMsg(null)
    try {
      if (mode === 'trial') {
        const r = await api.post<{ created: boolean }>('/admin/students/trial', { request_id: requestId, ...f })
        setMsg({ ok: true, text: r.created ? 'Trial granted. Student enrolled.' : 'Already enrolled (same request). Nothing sent twice.' })
        if (r.created) setRequestId(crypto.randomUUID())
      } else {
        const r = await api.post<SimResult>('/admin/dev/simulate-payment', {
          payment_id: replayPaymentId,
          notes: f,
        })
        setLastPayment(r.payment_id)
        const st = r.webhook_response.status
        const text =
          st === 'enrolled'
            ? `Webhook for ${r.payment_id}: student enrolled.`
            : st === 'duplicate_ignored'
              ? `Webhook for ${r.payment_id} replayed: duplicate ignored, nothing sent twice.`
              : `Webhook for ${r.payment_id}: ${st}${r.webhook_response.error ? ` (${r.webhook_response.error})` : ''}`
        setMsg({ ok: st !== 'needs_attention', text })
      }
      notifyDataChanged()
    } catch (e) {
      setMsg({ ok: false, text: (e as Error).message })
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="card">
      <div className="tabs">
        <button className={mode === 'payment' ? 'active' : ''} onClick={() => setMode('payment')}>
          Simulate Razorpay payment
        </button>
        <button className={mode === 'trial' ? 'active' : ''} onClick={() => setMode('trial')}>
          Grant trial
        </button>
      </div>
      <div className="form-grid">
        <label>Student name<input value={f.student_name} onChange={set('student_name')} /></label>
        <label>Student phone (optional)<input value={f.student_phone} onChange={set('student_phone')} /></label>
        <label>Parent name<input value={f.parent_name} onChange={set('parent_name')} /></label>
        <label>Parent phone<input value={f.parent_phone} onChange={set('parent_phone')} /></label>
        <label>Parent email<input value={f.parent_email} onChange={set('parent_email')} /></label>
      </div>
      <p className="muted small">
        Demo tips: a malformed phone (e.g. 12345) is an invalid number; an email starting with "bounce" bounces.
      </p>
      <div className="row">
        <button className="primary" disabled={busy} onClick={() => submit()}>
          {mode === 'trial' ? 'Grant trial' : 'Send payment.captured webhook'}
        </button>
        {mode === 'payment' && lastPayment && (
          <button disabled={busy} onClick={() => submit(lastPayment)}>
            Replay last webhook ({lastPayment})
          </button>
        )}
      </div>
      {msg && <p className={msg.ok ? 'ok' : 'error'}>{msg.text}</p>}
    </div>
  )
}
