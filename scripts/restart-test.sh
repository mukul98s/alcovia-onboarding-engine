#!/usr/bin/env bash
# Restart-safety test. Kills the backend at three points in a live onboarding
# flow and checks the two promises: no student is lost, and nobody gets a
# duplicate message. "Sent" is checked against what the (mock) provider
# actually accepted, not just our own outbox.
#
#   1. kill -9 while reminders are waiting, with simulated time passing during
#      the outage: the overdue reminder goes out once on restart.
#   2. Real crash mid-job, in the worst window: the provider has accepted a
#      message but our outbox does not know yet. The job is recovered and
#      finished without sending anything twice.
#   3. The same payment webhook redelivered after a restart: no second student.
#
# Needs: Postgres running (DATABASE_URL), Go, psql, curl. Port 8080 must be free.
# WARNING: wipes the demo data.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DB="${DATABASE_URL:-postgres://alcovia:alcovia@localhost:5432/alcovia?sslmode=disable}"
API="http://localhost:8080/api"
WORK="$(mktemp -d)"
LOG="$WORK/server.log"
PID=""
FAILS=0

q() { psql -qtAX "$DB" -c "$1"; }

start() { # start [ENV=VALUE ...]
  env "$@" "$ROOT/backend/bin/server" >>"$LOG" 2>&1 &
  PID=$!
  for _ in $(seq 1 50); do
    curl -sf "$API/health" >/dev/null 2>&1 && return 0
    kill -0 "$PID" 2>/dev/null || { echo "server exited during startup; see $LOG"; exit 1; }
    sleep 0.2
  done
  echo "server did not start; see $LOG"; exit 1
}

crash() { kill -9 "$PID" 2>/dev/null || true; wait "$PID" 2>/dev/null || true; PID=""; }

cleanup() { [ -n "$PID" ] && kill "$PID" 2>/dev/null || true; }
trap cleanup EXIT

check() { # check "what" actual expected
  if [ "$2" == "$3" ]; then echo "  PASS  $1"; else echo "  FAIL  $1: got '$2', want '$3'"; FAILS=$((FAILS + 1)); fi
}

# Move simulated time while the server is DOWN (the clock is read at startup).
shift_clock_minutes() { q "UPDATE app_clock SET offset_seconds = offset_seconds + $1 * 60"; }

sim_now() { q "SELECT to_char((now() + offset_seconds * interval '1 second') AT TIME ZONE 'Asia/Kolkata', 'DD Mon HH24:MI') FROM app_clock"; }

# Duplicate = one job delivering to the same address more than once.
duplicates() {
  q "SELECT count(*) FROM (SELECT n.job_id, m.to_address FROM mock_provider_messages m
       JOIN notifications n USING (idempotency_key) GROUP BY 1, 2 HAVING count(*) > 1) d"
}
# Everything the provider accepted must end up marked sent in the outbox.
unrecorded() {
  q "SELECT count(*) FROM mock_provider_messages m JOIN notifications n USING (idempotency_key) WHERE n.status <> 'sent'"
}

echo "Building backend..."
(cd "$ROOT/backend" && go build -o bin/server ./cmd/server)

start
curl -sf -XPOST "$API/admin/dev/reset" >/dev/null
crash
# Start every run at 10:00 IST tomorrow, so the 4h reminders land inside the
# 08:00-20:00 sending window whatever the real time is.
q "UPDATE app_clock SET offset_seconds = extract(epoch FROM
     ((date_trunc('day', now() AT TIME ZONE 'Asia/Kolkata') + interval '1 day 10 hours') AT TIME ZONE 'Asia/Kolkata') - now())::bigint"
start
echo "Simulated time: $(sim_now) IST"

NOTES='{"student_name":"Riya Restart","parent_name":"Meera","parent_phone":"9800077777","parent_email":"meera@example.com"}'
curl -sf -XPOST "$API/admin/dev/simulate-payment" -d "{\"payment_id\":\"pay_restart1\",\"notes\":$NOTES}" >/dev/null
SID=$(q "SELECT id FROM students WHERE source_ref = 'pay_restart1'")
sleep 3 # let the worker send the form link and the CRO notice

echo
echo "1. kill -9 while reminders wait; 4h05m pass during the outage"
check "first messages sent before the crash" "$(q "SELECT count(*) FROM notifications WHERE student_id='$SID' AND status='sent'")" "3"
crash
shift_clock_minutes 245
start
sleep 3
echo "  restarted at $(sim_now) IST"
check "student still there, same stage" "$(q "SELECT stage FROM students WHERE id='$SID'")" "awaiting_parent_form"
check "overdue reminder #1 sent once (parent x2 channels + CRO)" \
  "$(q "SELECT count(*) FROM notifications WHERE student_id='$SID' AND template_key IN ('parent_form_reminder','cro_form_reminder') AND status='sent'")" "3"
check "reminder #2 scheduled exactly once" \
  "$(q "SELECT count(*) FROM jobs WHERE student_id='$SID' AND kind='parent_form_reminder' AND payload->>'n'='2' AND status='pending'")" "1"

echo
echo "2. crash mid-job: provider accepts a message, process dies before the outbox is updated"
crash
shift_clock_minutes 245 # reminder #2 is now due
# The worker picks the due reminder up at boot and the process kills itself
# right after the provider accepts the 2nd message.
set +e
MOCK_CRASH_AFTER_SENDS=2 "$ROOT/backend/bin/server" >>"$LOG" 2>&1 &
CRASHER=$!
(sleep 20; kill "$CRASHER" 2>/dev/null) & # watchdog, in case it never crashes
wait "$CRASHER"
CODE=$?
set -e
check "process died from the injected crash" "$CODE" "3"
JOB=$(q "SELECT id FROM jobs WHERE student_id='$SID' AND kind='parent_form_reminder' AND payload->>'n'='2'")
check "process crashed inside the job" "$(q "SELECT status FROM jobs WHERE id=$JOB")" "running"
check "provider accepted 2 messages for the job" \
  "$(q "SELECT count(*) FROM mock_provider_messages m JOIN notifications n USING (idempotency_key) WHERE n.job_id=$JOB")" "2"
check "outbox missed the 2nd one (the dangerous window)" \
  "$(q "SELECT count(*) FROM notifications WHERE job_id=$JOB AND status='queued'")" "1"
# A real deployment waits 5 minutes before deciding a 'running' job's worker
# is dead; the test shortens that to 2 seconds.
start WORKER_STALE_AFTER_SECONDS=2
for _ in $(seq 1 40); do
  [ "$(q "SELECT status FROM jobs WHERE id=$JOB")" == "done" ] && break
  sleep 0.5
done
check "recovered job finished" "$(q "SELECT status FROM jobs WHERE id=$JOB")" "done"
check "all 3 messages of the job sent, each once" \
  "$(q "SELECT count(*) FROM mock_provider_messages m JOIN notifications n USING (idempotency_key) WHERE n.job_id=$JOB")" "3"
check "outbox matches the provider" "$(unrecorded)" "0"
check "reminder #3 scheduled exactly once" \
  "$(q "SELECT count(*) FROM jobs WHERE student_id='$SID' AND kind='parent_form_reminder' AND payload->>'n'='3'")" "1"

echo
echo "3. the same payment webhook redelivered after a restart"
crash
start
RESP=$(curl -sf -XPOST "$API/admin/dev/simulate-payment" -d "{\"payment_id\":\"pay_restart1\",\"notes\":$NOTES}")
check "replay ignored" "$(echo "$RESP" | grep -o '"status":"[a-z_]*"' | head -1)" '"status":"duplicate_ignored"'
check "still one student for the payment" "$(q "SELECT count(*) FROM students WHERE source_ref='pay_restart1'")" "1"

echo
echo "Across the whole run"
check "no one got a duplicate message" "$(duplicates)" "0"
check "provider accepted = outbox sent" \
  "$(q "SELECT count(*) FROM mock_provider_messages")" "$(q "SELECT count(*) FROM notifications WHERE status='sent'")"

echo
if [ "$FAILS" -eq 0 ]; then echo "ALL PASSED (server log: $LOG)"; else echo "$FAILS CHECK(S) FAILED (server log: $LOG)"; exit 1; fi
