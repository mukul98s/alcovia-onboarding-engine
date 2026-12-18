import { Link } from 'react-router-dom'
import { useLoad, type StudentRow } from '../../api'
import { EnrollForm } from '../../components/EnrollForm'
import { duration, ist, stageLabel } from '../../format'

export function Pipeline() {
  const { data, error } = useLoad<StudentRow[]>('/admin/students')

  return (
    <section>
      <h2>Pipeline</h2>
      <EnrollForm />
      {error && <p className="error">{error}</p>}
      {data && data.length === 0 && <p className="muted">No students yet. Simulate a payment or grant a trial above.</p>}
      {data && data.length > 0 && (
        <table>
          <thead>
            <tr>
              <th>Student</th>
              <th>Stage</th>
              <th>In stage for</th>
              <th>Next automated action</th>
              <th>CRO</th>
              <th>Source</th>
              <th>Flags</th>
            </tr>
          </thead>
          <tbody>
            {data.map((s) => (
              <tr key={s.id}>
                <td>
                  <Link to={`/admin/students/${s.id}`}>{s.name}</Link>
                  <div className="muted small">parent: {s.parent_name}</div>
                </td>
                <td>{stageLabel(s.stage)}</td>
                <td>{duration(s.time_in_stage_seconds)}</td>
                <td>{s.paused ? <span className="muted">held (paused)</span> : ist(s.next_action_at)}</td>
                <td>{s.cro_name || '—'}</td>
                <td>{s.source}</td>
                <td>
                  {s.escalated && <span className="badge failed">escalated</span>}
                  {s.paused && <span className="badge queued">paused</span>}
                  {s.failed_sends > 0 && <span className="badge warn">{s.failed_sends} failed sends</span>}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </section>
  )
}
