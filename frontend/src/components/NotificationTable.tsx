import { Link } from 'react-router-dom'
import type { Notification } from '../api'
import { humanize, ist } from '../format'

// Shared by the Outbox and the student detail page.
export function NotificationTable({ rows, showStudent }: { rows: Notification[]; showStudent?: boolean }) {
  if (rows.length === 0) return <p className="muted">No messages yet.</p>
  return (
    <table>
      <thead>
        <tr>
          <th>Time (IST)</th>
          {showStudent && <th>Student</th>}
          <th>To</th>
          <th>Channel</th>
          <th>Message</th>
          <th>Status</th>
        </tr>
      </thead>
      <tbody>
        {rows.map((n) => (
          <tr key={n.id}>
            <td className="nowrap">{ist(n.sent_at ?? n.created_at)}</td>
            {showStudent && (
              <td>{n.student_id ? <Link to={`/admin/students/${n.student_id}`}>{n.student_name}</Link> : '—'}</td>
            )}
            <td>
              <span className="role">{n.recipient_role}</span>
              <div className="muted small">{n.to_address}</div>
            </td>
            <td>{n.channel}</td>
            <td>
              <div className="muted small">{humanize(n.template_key)}</div>
              <div className="body">{linkify(n.body)}</div>
            </td>
            <td>
              <span className={`badge ${n.status}`}>{n.status}</span>
              {n.attempts > 1 && <div className="muted small">{n.attempts} attempts</div>}
              {n.error && (
                <div className="error small">
                  {n.permanent_failure ? 'permanent: ' : ''}
                  {n.error}
                </div>
              )}
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  )
}

// Make onboarding links in mock messages clickable so the demo can follow them.
function linkify(text: string) {
  const parts = text.split(/(https?:\/\/\S+)/g)
  return parts.map((p, i) =>
    p.startsWith('http') ? (
      <a key={i} href={p} target="_blank" rel="noreferrer">
        {p}
      </a>
    ) : (
      p
    ),
  )
}
