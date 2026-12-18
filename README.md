# Alcovia: Zero-Touch Student Onboarding & Engagement Engine

Go API + job worker, React admin panel, Postgres. SMS, WhatsApp, email and payments are
mocked; the Outbox page shows every message that would have gone out.

## Run

Needs Go 1.27+, Node 20+, Postgres 14+ (`DATABASE_URL`, default
`postgres://alcovia:alcovia@localhost:5432/alcovia`; `make db` starts one in Docker).

```bash
make backend        # :8080, applies migrations on start
make frontend       # http://localhost:5173/admin
make test           # unit tests
make restart-test   # crashes the server mid-flow, checks no lost student / duplicate message (wipes demo data)
```

Demo: simulate a payment on Pipeline, then fast-forward with the time bar. It stops at
every due job, so a reminder pushed by quiet hours goes out at 08:00. Form links appear in
the Outbox; the mock app is `/app` (OTP `123456`).

## Assumptions

- Student and parent details arrive in the Razorpay payment `notes`. A paid event
  without them is kept and flagged, never dropped.
- Parents get WhatsApp (SMS fallback) **and** email; students get phone only; CROs get
  phone, then email.
- Reminders every 4h, at most 4, CRO copied. After that, automated chasing stops and the
  CRO is asked to call. A parent unreachable on every channel goes to the CRO at once.
- Quiet hours apply to every message, including the CRO's and manual resends.
- "Installed" means the first login in the app: Android gives a server no reliable
  install signal.
- The onboarding quiz is rule-based. An LLM would only summarise free-text answers for
  the mentor, never choose what a student sees.
- Stage 6 example is the daily study log: student nudged at 17:00, the parent after 2
  missed days in a row, the CRO after 3.
- All numbers above are defaults, editable in Settings.
- No admin login in v1; one worker process (the queue already allows several).
