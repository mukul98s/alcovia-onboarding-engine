import { useCallback, useEffect, useState } from 'react'
import { api, ApiError, appApi, type Question, type QuizState, type StudyLogView } from '../api'

type Session = { student_id: string; name: string; stage: string; first_login: boolean; token: string }

const SESSION_KEY = 'alcovia-app-session'

// Stand-in for the mobile app (the APK link points here). Logging in is the
// "installed / first login" signal; then the adaptive onboarding quiz runs.
export function StudentApp() {
  const [session, setSession] = useState<Session | null>(() => {
    const saved = localStorage.getItem(SESSION_KEY)
    return saved ? (JSON.parse(saved) as Session) : null
  })

  function onLogin(s: Session) {
    localStorage.setItem(SESSION_KEY, JSON.stringify(s))
    setSession(s)
  }

  const logout = useCallback(() => {
    localStorage.removeItem(SESSION_KEY)
    setSession(null)
  }, [])

  return (
    <div className="standalone phone">
      <p className="brand">Alcovia app (mock)</p>
      {session ? <Home session={session} onLogout={logout} /> : <Login onLogin={onLogin} />}
    </div>
  )
}

function Login({ onLogin }: { onLogin: (s: Session) => void }) {
  const [phone, setPhone] = useState('')
  const [otp, setOtp] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)

  async function submit(e: React.FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      onLogin(await api.post<Session>('/app/login', { phone, otp }))
    } catch (err) {
      setError((err as Error).message)
    } finally {
      setBusy(false)
    }
  }

  return (
    <form className="card stack" onSubmit={submit}>
      <h2>Log in</h2>
      <label>
        Mobile number
        <input value={phone} onChange={(e) => setPhone(e.target.value)} placeholder="Your registered number" />
      </label>
      <label>
        OTP
        <input value={otp} onChange={(e) => setOtp(e.target.value)} placeholder="123456" />
      </label>
      <p className="muted small">Mock OTP: 123456. Use the student's number, or the parent's if no student number was given.</p>
      {error && <p className="error">{error}</p>}
      <button className="primary" disabled={busy}>
        Log in
      </button>
    </form>
  )
}

function Home({ session, onLogout }: { session: Session; onLogout: () => void }) {
  const [state, setState] = useState<QuizState | null>(null)
  const [error, setError] = useState<string | null>(null)
  const client = appApi(session.token)

  // A 401 means the saved session is no longer valid (e.g. demo data was
  // reset): drop it and go back to the login screen.
  const fail = (e: unknown) => {
    if (e instanceof ApiError && e.status === 401) onLogout()
    else setError((e as Error).message)
  }

  useEffect(() => {
    appApi(session.token)
      .get<QuizState>('/app/quiz')
      .then(setState, (e: unknown) => {
        if (e instanceof ApiError && e.status === 401) onLogout()
        else setError((e as Error).message)
      })
  }, [session.token, onLogout])

  async function answer(questionId: string, value: string | string[]) {
    setError(null)
    try {
      setState(await client.post<QuizState>('/app/quiz/answer', { question_id: questionId, answer: value }))
    } catch (e) {
      fail(e)
    }
  }

  return (
    <div className="card stack">
      <div className="row">
        <h2>Hi {session.name}!</h2>
        <span className="spacer" />
        <button onClick={onLogout}>Log out</button>
      </div>
      {session.first_login && state?.answered === 0 && <p className="muted">First login recorded. Welcome to Alcovia.</p>}
      {error && <p className="error">{error}</p>}
      {!state && !error && <p className="muted">Loading…</p>}
      {state?.status === 'completed' && (
        <div>
          <p>
            <strong>You're all set.</strong>
          </p>
          <p>Your mentor will use your answers to plan your first session.</p>
        </div>
      )}
      {state?.status === 'completed' && <StudyLogCard token={session.token} onLogout={onLogout} />}
      {state?.status === 'in_progress' && state.question && (
        <QuestionView key={state.question.id} q={state.question} answered={state.answered} onAnswer={answer} />
      )}
    </div>
  )
}

function QuestionView({
  q,
  answered,
  onAnswer,
}: {
  q: Question
  answered: number
  onAnswer: (id: string, v: string | string[]) => Promise<void>
}) {
  const [picked, setPicked] = useState<string[]>([])
  const [text, setText] = useState('')
  const [busy, setBusy] = useState(false)

  async function send(v: string | string[]) {
    setBusy(true)
    await onAnswer(q.id, v)
    setBusy(false)
  }

  return (
    <div className="stack">
      <p className="muted small">Getting to know you · question {answered + 1}</p>
      <h3 className="question">{q.prompt}</h3>

      {q.kind === 'single_choice' &&
        q.options.map((o) => (
          <button key={o.value} className="choice" disabled={busy} onClick={() => send(o.value)}>
            {o.label}
          </button>
        ))}

      {q.kind === 'multi_choice' && (
        <>
          {q.options.map((o) => (
            <label key={o.value} className={`choice ${picked.includes(o.value) ? 'selected' : ''}`}>
              <input
                type="checkbox"
                checked={picked.includes(o.value)}
                onChange={(e) =>
                  setPicked(e.target.checked ? [...picked, o.value] : picked.filter((v) => v !== o.value))
                }
              />
              {o.label}
            </label>
          ))}
          <button className="primary" disabled={busy || picked.length === 0} onClick={() => send(picked)}>
            Next
          </button>
        </>
      )}

      {q.kind === 'text' && (
        <>
          <textarea rows={4} value={text} onChange={(e) => setText(e.target.value)} />
          <button className="primary" disabled={busy || text.trim() === ''} onClick={() => send(text)}>
            Next
          </button>
        </>
      )}
    </div>
  )
}

// Stage 6: the daily study log. Missing it starts the nudge ladder
// (student, then parent, then CRO), so logging is the engagement signal.
function StudyLogCard({ token, onLogout }: { token: string; onLogout: () => void }) {
  const [view, setView] = useState<StudyLogView | null>(null)
  const [minutes, setMinutes] = useState('')
  const [note, setNote] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)

  const fail = useCallback(
    (e: unknown) => {
      if (e instanceof ApiError && e.status === 401) onLogout()
      else setError((e as Error).message)
    },
    [onLogout],
  )

  useEffect(() => {
    appApi(token).get<StudyLogView>('/app/study-logs').then(setView, fail)
  }, [token, fail])

  async function submit(e: React.FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      setView(await appApi(token).post<StudyLogView>('/app/study-logs', { minutes: Number(minutes), note }))
      setMinutes('')
      setNote('')
    } catch (err) {
      fail(err)
    } finally {
      setBusy(false)
    }
  }

  if (!view) return error ? <p className="error">{error}</p> : null
  const today = view.logs.find((l) => l.date === view.today)

  return (
    <form className="stack" onSubmit={submit}>
      <div className="row">
        <h3>Today's study log</h3>
        <span className="spacer" />
        <span className="muted small">
          {view.streak > 0 ? `${view.streak}-day streak` : 'No streak yet'}
        </span>
      </div>
      {today ? (
        <p>
          Logged <strong>{today.minutes} min</strong> today{today.note ? `: ${today.note}` : ''}. You can update it below.
        </p>
      ) : (
        <p className="muted">Nothing logged today yet.</p>
      )}
      <label>
        Minutes studied
        <input type="number" min={1} max={1440} value={minutes} onChange={(e) => setMinutes(e.target.value)} />
      </label>
      <label>
        What did you study? (optional)
        <input value={note} onChange={(e) => setNote(e.target.value)} placeholder="e.g. Algebra chapter 4" />
      </label>
      {error && <p className="error">{error}</p>}
      <button className="primary" disabled={busy || !minutes}>
        {today ? 'Update log' : 'Log study'}
      </button>
    </form>
  )
}
