// All times are shown in IST, whatever the browser's timezone.
const istFormat = new Intl.DateTimeFormat('en-IN', {
  timeZone: 'Asia/Kolkata',
  day: '2-digit',
  month: 'short',
  hour: '2-digit',
  minute: '2-digit',
  hour12: false,
})

export function ist(iso: string | null | undefined): string {
  return iso ? istFormat.format(new Date(iso)) : '—'
}

export function duration(seconds: number): string {
  if (seconds < 60) return 'just now'
  const m = Math.floor(seconds / 60)
  const h = Math.floor(m / 60)
  const d = Math.floor(h / 24)
  if (d > 0) return `${d}d ${h % 24}h`
  if (h > 0) return `${h}h ${m % 60}m`
  return `${m}m`
}

const stageLabels: Record<string, string> = {
  awaiting_parent_form: 'Awaiting parent form',
  awaiting_first_login: 'Awaiting first login',
  onboarding_quiz: 'Onboarding quiz',
  active: 'Active',
}

export function stageLabel(stage: string): string {
  return stageLabels[stage] ?? stage
}

export function humanize(s: string): string {
  return s.replaceAll('_', ' ')
}
