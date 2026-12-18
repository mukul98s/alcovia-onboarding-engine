// Thin fetch wrapper for the Go backend. Vite proxies /api to :8080 in dev.
import { useCallback, useEffect, useState } from 'react'

export class ApiError extends Error {
  status: number
  problems?: string[]
  constructor(status: number, message: string) {
    super(message)
    this.status = status
  }
}

async function request<T>(method: string, path: string, body?: unknown, token?: string): Promise<T> {
  const headers: Record<string, string> = {}
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  if (token) headers['Authorization'] = `Bearer ${token}`
  const res = await fetch(`/api${path}`, {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  const data = await res.json().catch(() => ({}))
  if (!res.ok) {
    const err = new ApiError(res.status, data.error ?? res.statusText)
    Object.assign(err, { problems: data.problems })
    throw err
  }
  return data as T
}

export const api = {
  get: <T>(path: string) => request<T>('GET', path),
  post: <T>(path: string, body?: unknown) => request<T>('POST', path, body ?? {}),
  put: <T>(path: string, body: unknown) => request<T>('PUT', path, body),
}

// Calls made by the mock student app, with its session token.
export const appApi = (token: string) => ({
  get: <T>(path: string) => request<T>('GET', path, undefined, token),
  post: <T>(path: string, body: unknown) => request<T>('POST', path, body, token),
})

// Fired after anything that changes server state (clock moved, student added),
// so every page on screen reloads its data.
export const DATA_CHANGED = 'alcovia:data-changed'
export function notifyDataChanged() {
  window.dispatchEvent(new Event(DATA_CHANGED))
}

// useLoad fetches a GET endpoint and reloads it whenever data changes.
export function useLoad<T>(path: string) {
  const [data, setData] = useState<T | null>(null)
  const [error, setError] = useState<string | null>(null)

  const reload = useCallback(() => {
    api.get<T>(path).then(
      (d) => {
        setData(d)
        setError(null)
      },
      (e: Error) => setError(e.message),
    )
  }, [path])

  useEffect(() => {
    reload()
    window.addEventListener(DATA_CHANGED, reload)
    return () => window.removeEventListener(DATA_CHANGED, reload)
  }, [reload])

  return { data, error, reload }
}

export type ClockState = {
  now: string
  now_ist: string
  offset_seconds: number
  jobs_run?: number
}

export type StudentRow = {
  id: string
  name: string
  parent_name: string
  stage: string
  stage_entered_at: string
  time_in_stage_seconds: number
  paused: boolean
  escalated: boolean
  source: 'payment' | 'trial'
  cro_name: string
  failed_sends: number
  next_action_at: string | null
  created_at: string
}

export type Notification = {
  id: number
  student_id: string | null
  student_name: string
  recipient_role: 'parent' | 'student' | 'cro'
  channel: 'whatsapp' | 'sms' | 'email'
  to_address: string
  template_key: string
  body: string
  status: 'queued' | 'sent' | 'delivered' | 'failed'
  error: string | null
  permanent_failure: boolean
  attempts: number
  created_at: string
  sent_at: string | null
}

export type StageEvent = {
  from_stage: string | null
  to_stage: string
  reason: string
  actor: string
  created_at: string
}

export type Job = {
  id: number
  kind: string
  status: 'pending' | 'running' | 'done' | 'failed' | 'cancelled'
  run_at: string
  attempts: number
  last_error: string | null
  idempotency_key: string
}

export type StudentDetail = {
  student: StudentRow & {
    phone: string | null
    parent_phone: string | null
    parent_email: string | null
    source_ref: string
    paused_at: string | null
    paused_reason: string | null
  }
  stage_events: StageEvent[]
  jobs: Job[]
  notifications: Notification[]
  quiz_answers: AnsweredQuestion[]
  study_logs: StudyLogView
  admin_actions: AdminAction[]
}

export type AdminAction = { action: string; detail: string; actor: string; created_at: string }

export type ActionResult = { changed: boolean; message: string; send_at?: string }

export type Issue = {
  kind: 'escalated' | 'invalid_contact' | 'failed_step' | 'stuck' | 'paused'
  severity: 'high' | 'medium' | 'info'
  text: string
  at: string
}

export type AttentionRow = {
  id: string
  name: string
  parent_name: string
  stage: string
  time_in_stage_seconds: number
  cro_name: string
  paused: boolean
  escalated: boolean
  can_resend: boolean
  issues: Issue[]
}

export type StudyLog = { date: string; minutes: number; note: string }

export type StudyLogView = {
  today: string
  logged_today: boolean
  streak: number
  logs: StudyLog[]
}

export type Condition = Record<string, string[]>

export type QuizOption = { value: string; label: string; show_if?: Condition }

export type Question = {
  id: string
  prompt: string
  kind: 'single_choice' | 'multi_choice' | 'text'
  options: QuizOption[]
  show_if?: Condition
}

export type QuizState = { status: 'in_progress' | 'completed'; question?: Question; answered: number }

export type AnsweredQuestion = { question_id: string; prompt: string; answer: string[] }

export type SettingsConfig = {
  reminder_interval_minutes: number
  max_reminders: number
  onboarding_link_ttl_hours: number
  phone_channels: string[]
  quiet_hours: { start: string; end: string; timezone: string }
  study_nudge_at: string
  parent_nudge_delay_minutes: number
  parent_nudge_after_missed_days: number
  inactivity_escalate_after_days: number
  stuck_after_hours: number
}

export type SettingsState = { config: SettingsConfig; warnings: string[]; updated_at: string | null }

export type MessageTemplate = {
  key: string
  body: string
  audience: string
  when: string
  vars: string[]
  updated_at: string
}
