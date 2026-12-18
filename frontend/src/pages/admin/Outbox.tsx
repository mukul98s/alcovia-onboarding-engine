import { api, notifyDataChanged, useLoad, type Notification } from '../../api'
import { NotificationTable } from '../../components/NotificationTable'

type Failing = Record<'whatsapp' | 'sms' | 'email', boolean>

export function Outbox() {
  const { data, error } = useLoad<Notification[]>('/admin/outbox')
  const providers = useLoad<Failing>('/admin/providers')

  async function toggle(channel: keyof Failing, failing: boolean) {
    await api.post(`/admin/providers/${channel}/failing`, { failing })
    notifyDataChanged()
  }

  return (
    <section>
      <h2>Outbox</h2>
      <p className="muted">Everything the system sent or tried to send. Providers are mocked; nothing leaves this machine.</p>

      <div className="card row">
        <strong>Mock providers:</strong>
        {providers.data &&
          (Object.keys(providers.data) as (keyof Failing)[]).sort().map((ch) => (
            <label key={ch} className="toggle">
              <input type="checkbox" checked={!providers.data![ch]} onChange={(e) => toggle(ch, !e.target.checked)} />
              {ch} {providers.data![ch] ? <span className="error">down</span> : <span className="ok">up</span>}
            </label>
          ))}
      </div>

      {error && <p className="error">{error}</p>}
      {data && <NotificationTable rows={data} showStudent />}
    </section>
  )
}
