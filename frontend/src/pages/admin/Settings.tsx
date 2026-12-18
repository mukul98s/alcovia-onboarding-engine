import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { api, ApiError, type MessageTemplate, type SettingsConfig, type SettingsState } from '../../api'
import { humanize, ist } from '../../format'

// Automation settings (Stages 3, 4, 6) and message templates. Everything here
// is read by the next job that runs: no restart, no deploy.
export function Settings() {
  return (
    <section>
      <h2>Settings</h2>
      <p className="muted">
        Changes apply to the next message the system sends. Messages already scheduled keep their time, but are still
        held back until the sending window opens. The onboarding question tree is edited under{' '}
        <Link to="/admin/quiz">Onboarding quiz</Link>.
      </p>
      <AutomationSettings />
      <Templates />
    </section>
  )
}

const channelOrders: { label: string; value: string[] }[] = [
  { label: 'WhatsApp, then SMS if it fails', value: ['whatsapp', 'sms'] },
  { label: 'SMS, then WhatsApp if it fails', value: ['sms', 'whatsapp'] },
  { label: 'WhatsApp only', value: ['whatsapp'] },
  { label: 'SMS only', value: ['sms'] },
]

const timezones = ['Asia/Kolkata', 'Asia/Dubai', 'Asia/Singapore', 'Europe/London', 'America/New_York', 'UTC']

function hours(minutes: number) {
  if (minutes % 60 === 0) return `${minutes / 60} h`
  return minutes >= 60 ? `${Math.floor(minutes / 60)} h ${minutes % 60} min` : `${minutes} min`
}

// A plain-language reading of the current values, so an ops person can check
// the effect without doing the arithmetic.
function summary(c: SettingsConfig): string[] {
  const window = `between ${c.quiet_hours.start} and ${c.quiet_hours.end} (${c.quiet_hours.timezone})`
  const parent =
    c.parent_nudge_after_missed_days === 0
      ? 'the parent is never nudged'
      : `the parent is nudged ${hours(c.parent_nudge_delay_minutes)} later once ${c.parent_nudge_after_missed_days} day(s) in a row are missed`
  const cro =
    c.inactivity_escalate_after_days === 0
      ? 'the CRO is never alerted'
      : `the CRO is alerted at ${c.inactivity_escalate_after_days} missed days in a row`
  return [
    `Messages only go out ${window}; anything due outside it waits for the window to open.`,
    `If a parent or student does not act, they (and the CRO) get a reminder every ${hours(c.reminder_interval_minutes)}, up to ${c.max_reminders} times; then the CRO is asked to step in.`,
    `Onboarding form links work for ${c.onboarding_link_ttl_hours} h; a student with no progress for ${c.stuck_after_hours} h is listed under Needs attention.`,
    `Active students who have not logged study by ${c.study_nudge_at} get a nudge; ${parent}; ${cro}.`,
  ]
}

function AutomationSettings() {
  const [state, setState] = useState<SettingsState | null>(null)
  const [draft, setDraft] = useState<SettingsConfig | null>(null)
  const [problems, setProblems] = useState<string[]>([])
  const [status, setStatus] = useState<{ ok: boolean; text: string } | null>(null)
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    api.get<SettingsState>('/admin/settings').then(
      (s) => {
        setState(s)
        setDraft(s.config)
      },
      (e: Error) => setStatus({ ok: false, text: e.message }),
    )
  }, [])

  if (!draft || !state) return <p className="muted">{status?.text ?? 'Loading…'}</p>

  const set = (patch: Partial<SettingsConfig>) => {
    setDraft({ ...draft, ...patch })
    setStatus(null)
  }
  const num = (key: keyof SettingsConfig) => ({
    type: 'number',
    value: draft[key] as number,
    onChange: (e: React.ChangeEvent<HTMLInputElement>) => set({ [key]: Number(e.target.value) }),
  })
  const changed = JSON.stringify(draft) !== JSON.stringify(state.config)

  async function save() {
    setBusy(true)
    setProblems([])
    setStatus(null)
    try {
      const s = await api.put<SettingsState>('/admin/settings', draft)
      setState(s)
      setDraft(s.config)
      setStatus({ ok: true, text: 'Saved. The next message the system sends uses these values.' })
    } catch (e) {
      const err = e as ApiError
      setProblems(err.problems ?? [])
      setStatus({ ok: false, text: err.message })
    } finally {
      setBusy(false)
    }
  }

  const order = channelOrders.findIndex((o) => o.value.join() === draft.phone_channels.join())

  return (
    <>
      <div className="card">
        <h3>Sending window</h3>
        <p className="muted small">Quiet hours: no SMS, WhatsApp or email goes out outside this window.</p>
        <div className="form-grid">
          <label>
            Send from
            <input type="time" value={draft.quiet_hours.start} onChange={(e) => set({ quiet_hours: { ...draft.quiet_hours, start: e.target.value } })} />
          </label>
          <label>
            Send until
            <input type="time" value={draft.quiet_hours.end} onChange={(e) => set({ quiet_hours: { ...draft.quiet_hours, end: e.target.value } })} />
          </label>
          <label>
            Timezone
            <select value={draft.quiet_hours.timezone} onChange={(e) => set({ quiet_hours: { ...draft.quiet_hours, timezone: e.target.value } })}>
              {timezones.map((tz) => (
                <option key={tz}>{tz}</option>
              ))}
            </select>
          </label>
        </div>
      </div>

      <div className="card">
        <h3>Onboarding reminders and escalation (Stages 3 and 4)</h3>
        <div className="form-grid">
          <label>
            Remind every (minutes)
            <input {...num('reminder_interval_minutes')} min={15} max={1440} />
            <span className="muted small">= {hours(draft.reminder_interval_minutes)}</span>
          </label>
          <label>
            Reminders before CRO escalation
            <input {...num('max_reminders')} min={1} max={20} />
          </label>
          <label>
            Flag as stuck after (hours)
            <input {...num('stuck_after_hours')} min={1} max={720} />
            <span className="muted small">Shown under Needs attention</span>
          </label>
          <label>
            Form link valid for (hours)
            <input {...num('onboarding_link_ttl_hours')} min={1} max={720} />
          </label>
          <label>
            Phone channel order
            <select
              value={order}
              onChange={(e) => set({ phone_channels: channelOrders[Number(e.target.value)].value })}
            >
              {order === -1 && <option value={-1}>{draft.phone_channels.join(', ')}</option>}
              {channelOrders.map((o, i) => (
                <option key={o.label} value={i}>
                  {o.label}
                </option>
              ))}
            </select>
            <span className="muted small">Parents also always get an email when one is on file.</span>
          </label>
        </div>
      </div>

      <div className="card">
        <h3>Daily study log nudges (Stage 6)</h3>
        <div className="form-grid">
          <label>
            Nudge the student at
            <input type="time" value={draft.study_nudge_at} onChange={(e) => set({ study_nudge_at: e.target.value })} />
          </label>
          <label>
            Then nudge the parent after (minutes)
            <input {...num('parent_nudge_delay_minutes')} min={1} max={720} />
          </label>
          <label>
            …once this many days in a row are missed
            <input {...num('parent_nudge_after_missed_days')} min={0} max={30} />
            <span className="muted small">0 = never nudge the parent</span>
          </label>
          <label>
            Alert the CRO after missed days
            <input {...num('inactivity_escalate_after_days')} min={0} max={60} />
            <span className="muted small">0 = never; repeats every this many days</span>
          </label>
        </div>
      </div>

      <div className="card">
        <h3>What this means</h3>
        <ul className="small">
          {summary(draft).map((l) => (
            <li key={l}>{l}</li>
          ))}
        </ul>
        {state.warnings.length > 0 && !changed && (
          <ul className="small warn-list">
            {state.warnings.map((w) => (
              <li key={w}>⚠ {w}</li>
            ))}
          </ul>
        )}
      </div>

      <div className="row sticky-actions">
        <button className="primary" disabled={busy || !changed} onClick={save}>
          Save settings
        </button>
        <button disabled={busy || !changed} onClick={() => (setDraft(state.config), setProblems([]), setStatus(null))}>
          Discard changes
        </button>
        {status && <span className={status.ok ? 'ok' : 'error'}>{status.text}</span>}
        <span className="spacer" />
        <span className="muted small">Last changed {ist(state.updated_at)}</span>
      </div>
      {problems.length > 0 && (
        <ul className="error">
          {problems.map((p) => (
            <li key={p}>{p}</li>
          ))}
        </ul>
      )}
    </>
  )
}

const sample: Record<string, string> = {
  student_name: 'Aarav Shah',
  parent_name: 'Neha Shah',
  parent_phone: '+919876500000',
  parent_email: 'neha@example.com',
  stage: 'awaiting_parent_form',
  link: 'https://alcovia.app/onboard/abc123',
  n: '2',
  reason: 'Parent has not completed the onboarding form after 4 reminders.',
  missed_days: '3',
  last_log: '14 Dec',
}

function preview(body: string) {
  return body.replace(/\{\{\s*([^{}]*?)\s*\}\}/g, (m, k: string) => sample[k] ?? m)
}

function Templates() {
  const [rows, setRows] = useState<MessageTemplate[] | null>(null)
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    api.get<MessageTemplate[]>('/admin/templates').then(setRows, (e: Error) => setError(e.message))
  }, [])

  if (!rows) return <p className="muted">{error ?? 'Loading…'}</p>
  return (
    <>
      <h3 className="section-title">Message templates</h3>
      <p className="muted">
        Use <code>{'{{variable}}'}</code> to insert details. Only the variables listed under each message are filled in,
        so saving one with an unknown variable is refused.
      </p>
      {rows.map((t) => (
        <TemplateCard key={t.key} t={t} onSaved={(n) => setRows(rows.map((r) => (r.key === n.key ? n : r)))} />
      ))}
    </>
  )
}

function TemplateCard({ t, onSaved }: { t: MessageTemplate; onSaved: (t: MessageTemplate) => void }) {
  const [body, setBody] = useState(t.body)
  const [problems, setProblems] = useState<string[]>([])
  const [status, setStatus] = useState<{ ok: boolean; text: string } | null>(null)
  const [busy, setBusy] = useState(false)
  const changed = body !== t.body

  async function save() {
    setBusy(true)
    setProblems([])
    setStatus(null)
    try {
      const saved = await api.put<MessageTemplate>(`/admin/templates/${t.key}`, { body })
      onSaved(saved)
      setStatus({ ok: true, text: 'Saved' })
    } catch (e) {
      const err = e as ApiError
      setProblems(err.problems ?? [])
      setStatus({ ok: false, text: err.message })
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="card template">
      <div className="row">
        <strong>{humanize(t.key)}</strong>
        <span className="role">to {t.audience}</span>
        <span className="spacer" />
        <span className="muted small">Edited {ist(t.updated_at)}</span>
      </div>
      <p className="muted small">{t.when}</p>
      <textarea
        rows={2}
        value={body}
        onChange={(e) => {
          setBody(e.target.value)
          setStatus(null)
        }}
      />
      <div className="chips">
        {t.vars.map((v) => (
          <button key={v} className="chip" title="Add to the end of the message" onClick={() => setBody(`${body}{{${v}}}`)}>
            {`{{${v}}}`}
          </button>
        ))}
      </div>
      {changed && <p className="small preview">Preview: {preview(body)}</p>}
      {problems.length > 0 && (
        <ul className="error small">
          {problems.map((p) => (
            <li key={p}>{p}</li>
          ))}
        </ul>
      )}
      <div className="row">
        <button className="primary" disabled={busy || !changed} onClick={save}>
          Save
        </button>
        {changed && (
          <button disabled={busy} onClick={() => (setBody(t.body), setProblems([]), setStatus(null))}>
            Discard
          </button>
        )}
        {status && <span className={status.ok ? 'ok small' : 'error small'}>{status.text}</span>}
      </div>
    </div>
  )
}
