import { useEffect, useState } from 'react'
import { api, ApiError, type Condition, type Question, type QuizOption } from '../../api'

// Drafts carry a flag for items added in this session, so their ids/values are
// derived from the text as the admin types (and left alone afterwards, because
// existing answers and conditions refer to them).
type DraftOption = QuizOption & { isNew?: boolean }
type DraftQuestion = Omit<Question, 'options'> & { options: DraftOption[]; isNew?: boolean }

const kinds: Record<Question['kind'], string> = {
  single_choice: 'Pick one',
  multi_choice: 'Pick any',
  text: 'Free text',
}

function slug(s: string) {
  const v = s
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, '_')
    .replace(/^_+|_+$/g, '')
    .slice(0, 40)
  return /^[a-z]/.test(v) ? v : `q_${v}`
}

// The question tree editor (Stage 5). Saving validates the whole tree on the
// server; problems are listed in plain language and nothing is saved.
export function QuizEditor() {
  const [qs, setQs] = useState<DraftQuestion[] | null>(null)
  const [problems, setProblems] = useState<string[]>([])
  const [status, setStatus] = useState<{ ok: boolean; text: string } | null>(null)
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    api.get<Question[]>('/admin/questions').then(setQs, (e: Error) => setStatus({ ok: false, text: e.message }))
  }, [])

  if (!qs) return <p className="muted">{status?.text ?? 'Loading…'}</p>

  const update = (i: number, q: DraftQuestion) => {
    setQs(qs.map((x, j) => (j === i ? q : x)))
    setStatus(null)
  }
  const move = (i: number, d: number) => {
    const next = [...qs]
    ;[next[i], next[i + d]] = [next[i + d], next[i]]
    setQs(next)
  }

  async function save() {
    setBusy(true)
    setProblems([])
    setStatus(null)
    const clean: Question[] = qs!.map(({ isNew: _q, ...q }) => ({
      ...q,
      options: q.kind === 'text' ? [] : q.options.map(({ isNew: _o, ...o }) => o),
    }))
    try {
      setQs(await api.put<Question[]>('/admin/questions', clean))
      setStatus({ ok: true, text: 'Saved. Students see the new questions on their next step.' })
    } catch (e) {
      const err = e as ApiError
      setProblems(err.problems ?? [])
      setStatus({ ok: false, text: err.message })
    } finally {
      setBusy(false)
    }
  }

  return (
    <section>
      <h2>Onboarding quiz</h2>
      <p className="muted">
        Students answer these in order after their first login. A question or option with a condition is only shown when
        the student's earlier answers match it, so nobody sees something that contradicts what they said.
      </p>

      {qs.map((q, i) => (
        <QuestionCard
          key={i}
          index={i}
          q={q}
          earlier={qs.slice(0, i).filter((p) => p.kind !== 'text')}
          onChange={(nq) => update(i, nq)}
          onMove={(d) => move(i, d)}
          canMoveUp={i > 0}
          canMoveDown={i < qs.length - 1}
          onDelete={() => setQs(qs.filter((_, j) => j !== i))}
        />
      ))}

      <div className="row sticky-actions">
        <button
          onClick={() =>
            setQs([
              ...qs,
              {
                id: '',
                prompt: '',
                kind: 'single_choice',
                isNew: true,
                options: [
                  { value: '', label: '', isNew: true },
                  { value: '', label: '', isNew: true },
                ],
              },
            ])
          }
        >
          + Add question
        </button>
        <span className="spacer" />
        {status && <span className={status.ok ? 'ok' : 'error'}>{status.text}</span>}
        <button className="primary" disabled={busy} onClick={save}>
          Save quiz
        </button>
      </div>
      {problems.length > 0 && (
        <ul className="error">
          {problems.map((p) => (
            <li key={p}>{p}</li>
          ))}
        </ul>
      )}
    </section>
  )
}

function QuestionCard(props: {
  index: number
  q: DraftQuestion
  earlier: DraftQuestion[]
  onChange: (q: DraftQuestion) => void
  onMove: (d: number) => void
  canMoveUp: boolean
  canMoveDown: boolean
  onDelete: () => void
}) {
  const { index, q, earlier, onChange } = props
  const setOption = (j: number, o: DraftOption) => onChange({ ...q, options: q.options.map((x, k) => (k === j ? o : x)) })

  return (
    <div className="card question-card">
      <div className="row">
        <strong>Q{index + 1}</strong>
        <code className="muted small">{q.id || 'new'}</code>
        <span className="spacer" />
        <button disabled={!props.canMoveUp} onClick={() => props.onMove(-1)} title="Move up">↑</button>
        <button disabled={!props.canMoveDown} onClick={() => props.onMove(1)} title="Move down">↓</button>
        <button className="danger" onClick={props.onDelete}>Remove</button>
      </div>

      <div className="question-fields">
        <label>
          Question
          <input
            value={q.prompt}
            onChange={(e) =>
              onChange({ ...q, prompt: e.target.value, id: q.isNew ? slug(e.target.value) : q.id })
            }
          />
        </label>
        <label>
          Answer type
          <select value={q.kind} onChange={(e) => onChange({ ...q, kind: e.target.value as Question['kind'] })}>
            {Object.entries(kinds).map(([k, label]) => (
              <option key={k} value={k}>
                {label}
              </option>
            ))}
          </select>
        </label>
      </div>

      <div className="condition-block">
        <span className="small"><strong>Ask this question</strong></span>
        <ConditionEditor value={q.show_if} earlier={earlier} onChange={(c) => onChange({ ...q, show_if: c })} />
      </div>

      {q.kind !== 'text' && (
        <div className="options">
          <span className="small"><strong>Options</strong></span>
          {q.options.map((o, j) => (
            <div key={j} className="option-row">
              <input
                value={o.label}
                placeholder="Option label"
                onChange={(e) => setOption(j, { ...o, label: e.target.value, value: o.isNew ? slug(e.target.value) : o.value })}
              />
              <ConditionEditor
                compact
                value={o.show_if}
                earlier={earlier}
                onChange={(c) => setOption(j, { ...o, show_if: c })}
              />
              <button className="danger" onClick={() => onChange({ ...q, options: q.options.filter((_, k) => k !== j) })}>
                ×
              </button>
            </div>
          ))}
          <button onClick={() => onChange({ ...q, options: [...q.options, { value: '', label: '', isNew: true }] })}>
            + Add option
          </button>
        </div>
      )}
    </div>
  )
}

// Edits a condition: a list of "earlier question is one of [answers]" clauses,
// all of which must hold.
function ConditionEditor({
  value,
  earlier,
  onChange,
  compact,
}: {
  value?: Condition
  earlier: DraftQuestion[]
  onChange: (c: Condition | undefined) => void
  compact?: boolean
}) {
  const clauses = Object.entries(value ?? {})
  const set = (c: Condition) => onChange(Object.keys(c).length ? c : undefined)
  const unused = earlier.filter((q) => !(q.id in (value ?? {})))

  return (
    <div className={compact ? 'condition compact' : 'condition'}>
      {clauses.length === 0 && <span className="muted small">{compact ? 'always shown' : 'Always'}</span>}
      {clauses.map(([qid, vals]) => {
        const ref = earlier.find((q) => q.id === qid)
        return (
          <div key={qid} className="clause small">
            only if <em>{ref?.prompt ?? qid}</em> is
            {ref ? (
              ref.options.map((o) => (
                <label key={o.value} className="inline-check">
                  <input
                    type="checkbox"
                    checked={vals.includes(o.value)}
                    onChange={(e) =>
                      set({
                        ...value,
                        [qid]: e.target.checked ? [...vals, o.value] : vals.filter((v) => v !== o.value),
                      })
                    }
                  />
                  {o.label || o.value}
                </label>
              ))
            ) : (
              <span className="error"> (question {qid} must come earlier)</span>
            )}
            <button
              className="link"
              onClick={() => {
                const next = { ...value }
                delete next[qid]
                set(next)
              }}
            >
              remove
            </button>
          </div>
        )
      })}
      {unused.length > 0 && (
        <select
          className="small"
          value=""
          onChange={(e) => e.target.value && set({ ...value, [e.target.value]: [] })}
        >
          <option value="">+ condition…</option>
          {unused.map((q) => (
            <option key={q.id} value={q.id}>
              {q.prompt || q.id}
            </option>
          ))}
        </select>
      )}
    </div>
  )
}
