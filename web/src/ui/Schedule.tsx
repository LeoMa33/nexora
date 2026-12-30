import { useId, useState } from 'react'
import { DAYS, type Every, type Rhythm, readSchedule, writeSchedule } from '../lib/schedule'
import { Field } from './parts'

const EVERY: [Every, string][] = [
  ['demand', 'À la demande'],
  ['minutes', 'Toutes les quelques minutes'],
  ['hours', 'Toutes les heures'],
  ['day', 'Chaque jour'],
  ['week', 'Chaque semaine'],
  ['month', 'Chaque mois'],
  ['cron', 'Horaire écrit en cron'],
]

/** Choisir quand un travail part, sans avoir à connaître cron. */
export function SchedulePicker({
  value,
  onChange,
  demand,
}: {
  value: string
  onChange: (cron: string) => void
  demand?: boolean
}) {
  const id = useId()
  const [r, setR] = useState(() => readSchedule(value))
  const set = (part: Partial<Rhythm>) => {
    const next = { ...r, ...part }
    if (part.every === 'cron' && !next.cron) next.cron = writeSchedule(r)
    setR(next)
    onChange(writeSchedule(next))
  }
  return (
    <div className="two">
      <div className="field">
        <label htmlFor={id}>Quand</label>
        <select id={id} value={r.every} onChange={(e) => set({ every: e.target.value as Every })}>
          {EVERY.filter(([k]) => demand || k !== 'demand').map(([k, text]) => (
            <option key={k} value={k}>
              {text}
            </option>
          ))}
        </select>
      </div>
      {r.every === 'minutes' && (
        <div className="field">
          <label htmlFor={`${id}n`}>Intervalle</label>
          <select id={`${id}n`} value={r.step} onChange={(e) => set({ step: Number(e.target.value) })}>
            {[1, 2, 5, 10, 15, 20, 30].map((n) => (
              <option key={n} value={n}>
                {n} min
              </option>
            ))}
          </select>
        </div>
      )}
      {r.every === 'week' && (
        <div className="field">
          <label htmlFor={`${id}j`}>Jour</label>
          <select id={`${id}j`} value={r.day} onChange={(e) => set({ day: Number(e.target.value) })}>
            {[1, 2, 3, 4, 5, 6, 0].map((n) => (
              <option key={n} value={n}>
                {DAYS[n]}
              </option>
            ))}
          </select>
        </div>
      )}
      {r.every === 'month' && (
        <Field
          label="Jour du mois"
          type="number"
          min={1}
          max={31}
          required
          value={r.date}
          onChange={(e) => set({ date: Number(e.target.value) })}
          hint={r.date > 28 ? 'Les mois plus courts seront sautés' : undefined}
        />
      )}
      {['day', 'week', 'month'].includes(r.every) && (
        <Field
          label="Heure"
          type="time"
          required
          value={r.time}
          onChange={(e) => e.target.value && set({ time: e.target.value })}
        />
      )}
      {r.every === 'cron' && (
        <Field
          label="Horaire cron"
          required
          spellCheck={false}
          value={r.cron}
          onChange={(e) => set({ cron: e.target.value })}
          hint="Minute, heure, jour du mois, mois, jour de la semaine"
        />
      )}
    </div>
  )
}
