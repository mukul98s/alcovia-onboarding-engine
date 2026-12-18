import { useEffect, useState } from 'react'
import { useParams } from 'react-router-dom'
import { api } from '../api'
import { ist } from '../format'

type FormView = {
  status: 'pending' | 'completed'
  student_name: string
  parent_name?: string
  student_phone?: string
  expires_at?: string
}

type Result = { already_completed: boolean; app_link_scheduled_at?: string; student_phone_given: boolean }

// Parent-facing page reached from the onboarding link. The token in the URL is
// the only credential; the API returns only this student's name and pre-fill.
export function ParentForm() {
  const { token } = useParams()
  const [view, setView] = useState<FormView | null>(null)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [form, setForm] = useState({ student_phone: '', grade: '', school: '', city: '', goals: '', consent: false })
  const [result, setResult] = useState<Result | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    api.get<FormView>(`/onboard/${token}`).then(
      (v) => {
        setView(v)
        setForm((f) => ({ ...f, student_phone: v.student_phone ?? '' }))
      },
      (e: Error) => setLoadError(e.message),
    )
  }, [token])

  async function submit(e: React.FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      setResult(await api.post<Result>(`/onboard/${token}`, form))
    } catch (err) {
      setError((err as Error).message)
    } finally {
      setBusy(false)
    }
  }

  const field = (k: 'student_phone' | 'school' | 'city' | 'goals') => ({
    value: form[k],
    onChange: (e: React.ChangeEvent<HTMLInputElement | HTMLTextAreaElement>) => setForm({ ...form, [k]: e.target.value }),
  })

  let content
  if (loadError) {
    content = <p className="error">{loadError}</p>
  } else if (!view) {
    content = <p className="muted">Loading…</p>
  } else if (result || view.status === 'completed') {
    content = (
      <div className="card">
        <h2>Thank you!</h2>
        <p>{view.student_name}'s onboarding form is complete.</p>
        {result && !result.already_completed && (
          <p>
            We're sending the Alcovia app download link to your number
            {result.student_phone_given ? ` and ${view.student_name}'s` : ''}
            {result.app_link_scheduled_at ? ` (${ist(result.app_link_scheduled_at)} IST)` : ''}.
          </p>
        )}
      </div>
    )
  } else {
    content = (
      <form className="card stack" onSubmit={submit}>
        <h2>{view.student_name}'s onboarding</h2>
        <p className="muted">
          Hi {view.parent_name}, a few details to set up {view.student_name}'s Alcovia account.
          {view.expires_at && ` This link is valid until ${ist(view.expires_at)} IST.`}
        </p>
        <label>
          {view.student_name}'s mobile number (optional, we'll send the app link there too)
          <input {...field('student_phone')} placeholder="98765 43210" />
        </label>
        <label>
          Class / grade
          <select required value={form.grade} onChange={(e) => setForm({ ...form, grade: e.target.value })}>
            <option value="">Select…</option>
            {['8', '9', '10', '11', '12'].map((g) => (
              <option key={g} value={g}>
                Class {g}
              </option>
            ))}
          </select>
        </label>
        <label>
          School
          <input {...field('school')} />
        </label>
        <label>
          City
          <input {...field('city')} />
        </label>
        <label>
          What would you like Alcovia to help with?
          <textarea rows={3} {...field('goals')} />
        </label>
        <label className="inline">
          <input type="checkbox" checked={form.consent} onChange={(e) => setForm({ ...form, consent: e.target.checked })} />I
          consent to {view.student_name} joining the Alcovia program.
        </label>
        {error && <p className="error">{error}</p>}
        <button className="primary" disabled={busy || !form.consent || !form.grade}>
          Submit
        </button>
      </form>
    )
  }

  return (
    <div className="standalone">
      <p className="brand">Alcovia</p>
      {content}
    </div>
  )
}
