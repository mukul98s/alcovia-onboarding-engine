import { Link, useParams } from 'react-router-dom'
import { useLoad, type StudentDetail as Detail } from '../../api'
import { NotificationTable } from '../../components/NotificationTable'
import { StudentActions } from '../../components/StudentActions'
import { duration, humanize, ist, stageLabel } from '../../format'

export function StudentDetail() {
  const { id } = useParams()
  const { data, error } = useLoad<Detail>(`/admin/students/${id}`)

  if (error) return <p className="error">{error}</p>
  if (!data) return <p className="muted">Loading…</p>
  const s = data.student

  return (
    <section>
      <p>
        <Link to="/admin">← Pipeline</Link>
      </p>
      <h2>
        {s.name}
        {s.escalated && <span className="badge failed">escalated</span>}
        {s.paused && <span className="badge queued">paused</span>}
      </h2>
      <StudentActions
        id={s.id}
        paused={s.paused}
        canResend={s.stage === 'awaiting_parent_form' || s.stage === 'awaiting_first_login'}
        escalatedOrFlagged={s.escalated || s.failed_sends > 0}
      />
      {s.paused && (
        <p className="banner">
          Automation paused {ist(s.paused_at)}
          {s.paused_reason ? `: ${s.paused_reason}` : ''}. Scheduled steps below are held and run when you resume.
        </p>
      )}

      <div className="cards">
        <div className="card">
          <h3>Stage</h3>
          <p>
            <strong>{stageLabel(s.stage)}</strong> for {duration(s.time_in_stage_seconds)}
          </p>
          <p className="muted small">
            Enrolled via {s.source} ({s.source_ref}) on {ist(s.created_at)}
          </p>
        </div>
        <div className="card">
          <h3>Contacts</h3>
          <p>
            Parent: {s.parent_name}
            <br />
            {s.parent_phone ?? 'no phone'} · {s.parent_email ?? 'no email'}
          </p>
          <p>Student phone: {s.phone ?? '—'}</p>
          <p>CRO: {s.cro_name || '—'}</p>
        </div>
      </div>

      <h3>Onboarding quiz answers</h3>
      {data.quiz_answers.length === 0 ? (
        <p className="muted">{s.stage === 'onboarding_quiz' ? 'Quiz started, no answers yet.' : 'Not answered yet.'}</p>
      ) : (
        <table>
          <tbody>
            {data.quiz_answers.map((a) => (
              <tr key={a.question_id}>
                <td>{a.prompt}</td>
                <td>
                  <strong>{a.answer.join(', ')}</strong>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}

      {s.stage === 'active' && (
        <>
          <h3>Daily study log</h3>
          <p className="muted small">
            {data.study_logs.logged_today ? 'Logged today' : 'Not logged today'} ·{' '}
            {data.study_logs.streak}-day streak
          </p>
          {data.study_logs.logs.length === 0 ? (
            <p className="muted">No study logged yet.</p>
          ) : (
            <table>
              <thead>
                <tr>
                  <th>Day</th>
                  <th>Minutes</th>
                  <th>Note</th>
                </tr>
              </thead>
              <tbody>
                {data.study_logs.logs.map((l) => (
                  <tr key={l.date}>
                    <td>{l.date}</td>
                    <td>{l.minutes}</td>
                    <td>{l.note || '—'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </>
      )}

      <h3>Notification history</h3>
      <NotificationTable rows={data.notifications} />

      <h3>Scheduled and past jobs</h3>
      <table>
        <thead>
          <tr>
            <th>Run at (IST)</th>
            <th>Job</th>
            <th>Status</th>
            <th>Attempts</th>
            <th>Last error</th>
          </tr>
        </thead>
        <tbody>
          {data.jobs.map((j) => (
            <tr key={j.id}>
              <td className="nowrap">{ist(j.run_at)}</td>
              <td>
                {humanize(j.kind)}
                {j.kind === 'parent_form_reminder' && <span className="muted"> #{j.idempotency_key.split(':').pop()}</span>}
              </td>
              <td>
                {s.paused && j.status === 'pending' && j.kind !== 'manual_resend' ? (
                  <span className="badge queued">held (paused)</span>
                ) : (
                  <span className={`badge ${j.status}`}>{j.status}</span>
                )}
              </td>
              <td>{j.attempts}</td>
              <td className="error small">{j.last_error}</td>
            </tr>
          ))}
        </tbody>
      </table>

      <h3>Admin actions</h3>
      {data.admin_actions.length === 0 ? (
        <p className="muted">No manual actions. Everything so far was automatic.</p>
      ) : (
        <ul>
          {data.admin_actions.map((a, i) => (
            <li key={i}>
              {ist(a.created_at)}: <strong>{a.action}</strong>
              {a.detail ? ` (${a.detail})` : ''} by {a.actor}
            </li>
          ))}
        </ul>
      )}

      <h3>Stage history</h3>
      <ul>
        {data.stage_events.map((e, i) => (
          <li key={i}>
            {ist(e.created_at)}: {e.from_stage ? `${stageLabel(e.from_stage)} → ` : ''}
            <strong>{stageLabel(e.to_stage)}</strong> <span className="muted">({e.reason}, by {e.actor})</span>
          </li>
        ))}
      </ul>
    </section>
  )
}
