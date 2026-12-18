import { Link } from 'react-router-dom'
import { useLoad, type AttentionRow } from '../../api'
import { StudentActions } from '../../components/StudentActions'
import { duration, ist, stageLabel } from '../../format'

const kindLabels: Record<string, string> = {
  escalated: 'Escalated',
  invalid_contact: 'Bad contact',
  failed_step: 'Failed step',
  stuck: 'Stuck',
  paused: 'Paused',
}

// Everything an ops person should act on, most severe first: escalations,
// invalid numbers and bounced emails, steps that failed after every retry,
// students stuck in a stage, and paused students (for awareness).
export function Attention() {
  const { data, error } = useLoad<AttentionRow[]>('/admin/attention')

  return (
    <section>
      <h2>Needs attention</h2>
      <p className="muted">
        "Mark resolved" clears the escalation flag and hides these issues; anything new that goes wrong shows up again.
        Stuck means no progress for longer than the threshold in Settings.
      </p>
      {error && <p className="error">{error}</p>}
      {data && data.length === 0 && <p className="ok">Nothing needs attention right now.</p>}
      {data && data.length > 0 && (
        <table>
          <thead>
            <tr>
              <th>Student</th>
              <th>Stage</th>
              <th>Issues</th>
              <th>Actions</th>
            </tr>
          </thead>
          <tbody>
            {data.map((a) => (
              <tr key={a.id}>
                <td>
                  <Link to={`/admin/students/${a.id}`}>{a.name}</Link>
                  <div className="muted small">parent: {a.parent_name}</div>
                  <div className="muted small">CRO: {a.cro_name || '—'}</div>
                </td>
                <td>
                  {stageLabel(a.stage)}
                  <div className="muted small">for {duration(a.time_in_stage_seconds)}</div>
                </td>
                <td>
                  <ul className="issues">
                    {a.issues.map((i) => (
                      <li key={i.kind + i.text}>
                        <span className={`badge sev-${i.severity}`}>{kindLabels[i.kind] ?? i.kind}</span>
                        {i.text} <span className="muted small nowrap">· {ist(i.at)}</span>
                      </li>
                    ))}
                  </ul>
                </td>
                <td>
                  <StudentActions
                    id={a.id}
                    paused={a.paused}
                    canResend={a.can_resend}
                    escalatedOrFlagged={a.issues.some((i) => i.kind !== 'paused')}
                    compact
                  />
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </section>
  )
}
