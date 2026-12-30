import { type KeyboardEvent, type PointerEvent, useState } from 'react'

export type Series = { name: string; color: string; values: number[]; peaks?: number[] }

const HEIGHT = 120

/** Une courbe dans le temps. Un trou veut dire qu'aucune mesure n'existe. */
export function Chart({
  title,
  now,
  peak,
  series,
  at,
  from,
  to,
  step,
  top,
  format,
  when,
}: {
  title: string
  now?: string
  peak?: string
  series: Series[]
  /** L'heure de chaque mesure, en millisecondes. */
  at: number[]
  from: number
  to: number
  step: number
  /** Le haut de l'échelle. */
  top: number
  format: (v: number) => string
  when: (t: number) => string
}) {
  const [cursor, setCursor] = useState<number>()
  const x = (t: number) => Math.min(100, Math.max(0, ((t - from) / (to - from)) * 100))
  const y = (v: number) => HEIGHT - Math.min(1, v / top) * (HEIGHT - 4)
  const last = at.length - 1
  // Chaque suite sans trou forme sa propre courbe.
  const runs: [number, number][] = []
  at.forEach((t, i) => {
    const run = runs.at(-1)
    if (run && t - (at[i - 1] ?? 0) <= step * 1.5) run[1] = i
    else runs.push([i, i])
  })
  const line = (values: number[], [a, b]: [number, number]) => {
    const pts = at.slice(a, b + 1).map((t, i) => `${x(t).toFixed(2)} ${y(values[a + i] ?? 0).toFixed(1)}`)
    // Une mesure isolée reste visible sous la forme d'un court trait.
    return pts.length > 1 ? `M${pts.join('L')}` : `M${pts[0]}h.4`
  }
  const nearest = (t: number) =>
    at.reduce((best, v, i) => (Math.abs(v - t) < Math.abs((at[best] ?? 0) - t) ? i : best), 0)
  const move = (e: PointerEvent<HTMLDivElement>) => {
    const box = e.currentTarget.getBoundingClientRect()
    setCursor(nearest(from + ((e.clientX - box.left) / box.width) * (to - from)))
  }
  const key = (e: KeyboardEvent) => {
    const shift = { ArrowLeft: -1, ArrowRight: 1 }[e.key]
    if (!shift) return
    e.preventDefault()
    setCursor((c) => Math.min(last, Math.max(0, (c ?? last) + shift)))
  }
  const point = cursor === undefined ? undefined : at[cursor]
  return (
    <figure className="chart">
      <figcaption>
        <span>{title}</span>
        {now && <strong>{now}</strong>}
        {peak && <small className="mute">{peak}</small>}
        {series.length > 1 && (
          <span className="keys">
            {series.map((s) => (
              <span key={s.name}>
                <i style={{ background: s.color }} /> {s.name}
              </span>
            ))}
          </span>
        )}
      </figcaption>
      {at.length === 0 ? (
        <p className="mute small">Aucune mesure sur cette durée.</p>
      ) : (
        <div className="plot">
          <div className="scale" aria-hidden="true">
            <span>{format(top)}</span>
            <span>{format(top / 2)}</span>
            <span>0</span>
          </div>
          <div
            className="area"
            role="slider"
            tabIndex={0}
            aria-label={`${title}. Flèches pour lire les valeurs.`}
            aria-valuemin={0}
            aria-valuemax={last}
            aria-valuenow={cursor ?? last}
            aria-valuetext={`${when(at[cursor ?? last] ?? to)} : ${series.map((s) => `${series.length > 1 ? `${s.name} ` : ''}${format(s.values[cursor ?? last] ?? 0)}`).join(', ')}`}
            onPointerMove={move}
            onPointerLeave={() => setCursor(undefined)}
            onBlur={() => setCursor(undefined)}
            onKeyDown={key}
          >
            <svg viewBox={`0 0 100 ${HEIGHT}`} preserveAspectRatio="none" aria-hidden="true">
              {[4, HEIGHT / 2 + 2, HEIGHT].map((v) => (
                <path key={v} className="rule" d={`M0 ${v}H100`} />
              ))}
              {series.map((s) =>
                runs.map((r) => (
                  <g key={`${s.name}${r[0]}`}>
                    {series.length === 1 && r[1] > r[0] && (
                      <path
                        d={`${line(s.values, r)}L${x(at[r[1]] ?? 0).toFixed(2)} ${HEIGHT}L${x(at[r[0]] ?? 0).toFixed(2)} ${HEIGHT}Z`}
                        fill={s.color}
                        fillOpacity=".1"
                      />
                    )}
                    <path className="curve" d={line(s.values, r)} stroke={s.color} />
                  </g>
                )),
              )}
            </svg>
            {cursor !== undefined && point !== undefined && (
              <>
                <i className="hair" style={{ left: `${x(point)}%` }} />
                {series.map((s) => (
                  <i
                    key={s.name}
                    className="spot"
                    style={{ left: `${x(point)}%`, top: y(s.values[cursor] ?? 0), background: s.color }}
                  />
                ))}
                <div className={x(point) > 60 ? 'readout left' : 'readout'} style={{ left: `${x(point)}%` }}>
                  <span className="mute">{when(point)}</span>
                  {series.map((s) => (
                    <span key={s.name}>
                      <i style={{ background: s.color }} />
                      <b>{format(s.values[cursor] ?? 0)}</b>
                      {series.length > 1 && ` ${s.name}`}
                      {s.peaks && <small className="mute"> pic {format(s.peaks[cursor] ?? 0)}</small>}
                    </span>
                  ))}
                </div>
              </>
            )}
          </div>
          <div className="times" aria-hidden="true">
            <span>{when(from)}</span>
            <span>{when((from + to) / 2)}</span>
            <span>maintenant</span>
          </div>
        </div>
      )}
    </figure>
  )
}
