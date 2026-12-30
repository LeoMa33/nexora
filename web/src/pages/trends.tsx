import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useState } from 'react'
import { api, messageOf, type Node, type Service, unwrap } from '../api/client'
import { useLive } from '../api/live'
import type { components } from '../api/schema'
import { ago, bytes, dateTime, percent, plural } from '../lib/format'
import { everyone } from '../lib/infra'
import { Chart } from '../ui/Chart'
import { Failure, ServiceLogo, Table } from '../ui/parts'

type Trend = components['schemas']['Trend']
export type PastEvent = components['schemas']['Event']
export type Span = 'jour' | 'semaine' | 'mois'

const SPANS: [Span, string][] = [
  ['jour', '24 heures'],
  ['semaine', '7 jours'],
  ['mois', '30 jours'],
]
const BLUE = '#5CC3F2'
const YELLOW = '#F5BE3D'

export function SpanChoice({ value, onChange }: { value: Span; onChange: (s: Span) => void }) {
  return (
    <fieldset className="seg" aria-label="Durée affichée">
      {SPANS.map(([id, label]) => (
        <button key={id} type="button" aria-pressed={value === id} onClick={() => onChange(id)}>
          {label}
        </button>
      ))}
    </fieldset>
  )
}

const day = (t: number) => new Date(t).toLocaleDateString('fr-FR', { day: 'numeric', month: 'short' })
const hour = (t: number) => new Date(t).toLocaleTimeString('fr-FR', { hour: '2-digit', minute: '2-digit' })
const whenOf = (span: Span) => (t: number) =>
  span === 'jour'
    ? `${new Date(t).getDate() === new Date().getDate() ? '' : 'hier, '}${hour(t)}`
    : `${day(t)}, ${hour(t)}`

/** Le haut d'une échelle lisible, juste au-dessus de la plus grande valeur. */
export function topFor(max: number, floor: number): number {
  const v = Math.max(max * 1.1, floor)
  const unit = v >= 1024 ? 1024 ** Math.floor(Math.log(v) / Math.log(1024)) : 1
  const n = v / unit
  const size = 10 ** Math.floor(Math.log10(n))
  return ([1, 2, 5, 10].find((s) => s * size >= n) ?? 10) * size * unit
}
const most = (list: number[]) => list.reduce((a, b) => Math.max(a, b), 0)
const rate = (v: number) => `${bytes(v)}/s`

const shared = (trend: Trend, span: Span) => ({
  at: trend.points.map((p) => new Date(p.at).getTime()),
  from: new Date(trend.from).getTime(),
  to: new Date(trend.to).getTime(),
  step: trend.step * 1000,
  when: whenOf(span),
})

function Values({ trend, disk, net }: { trend: Trend; disk?: boolean; net?: boolean }) {
  if (trend.points.length === 0) return null
  return (
    <details className="findings">
      <summary>
        Valeurs
        <span>{trend.points.length}</span>
      </summary>
      <div className="values">
        <Table
          rows={trend.points.toReversed()}
          id={(p) => p.at}
          empty=""
          columns={[
            { label: 'Date', cell: (p) => dateTime(p.at) },
            { label: 'Processeur', cell: (p) => `${percent(p.cpu)}, pic ${percent(p.cpuMax)}` },
            { label: 'Mémoire', cell: (p) => `${bytes(p.memory)}, pic ${bytes(p.memoryMax)}` },
            ...(disk ? [{ label: 'Disque', cell: (p: Trend['points'][number]) => bytes(p.disk) }] : []),
            ...(net
              ? [
                  { label: 'Reçu', cell: (p: Trend['points'][number]) => rate(p.rx) },
                  { label: 'Envoyé', cell: (p: Trend['points'][number]) => rate(p.tx) },
                ]
              : []),
          ]}
        />
      </div>
    </details>
  )
}

export function NodeTrend({ node, span }: { node: Node; span: Span }) {
  const live = useLive((s) => s.metrics)?.nodes[node.id]
  const state = useQuery({
    queryKey: ['trend', 'node', node.id, span],
    queryFn: () => unwrap(api.GET('/api/nodes/{id}/trend', { params: { path: { id: node.id }, query: { span } } })),
    refetchInterval: 60_000,
    placeholderData: (old) => old,
  })
  if (!state.data) return <Failure>{state.isError && messageOf(state.error)}</Failure>
  const p = state.data.points
  const base = shared(state.data, span)
  const total = live?.memoryTotal || node.memoryBytes
  const disk = live?.diskTotal || most(p.map((x) => x.disk))
  return (
    <>
      <div className="charts" aria-busy={state.isPlaceholderData}>
        <Chart
          {...base}
          title="Processeur"
          now={live && percent(live.cpu)}
          peak={p.length ? `Pic ${percent(most(p.map((x) => x.cpuMax)))}` : undefined}
          top={100}
          format={percent}
          series={[{ name: 'Processeur', color: BLUE, values: p.map((x) => x.cpu), peaks: p.map((x) => x.cpuMax) }]}
        />
        <Chart
          {...base}
          title="Mémoire"
          now={live && `${bytes(live.memoryUsed)} sur ${bytes(total)}`}
          peak={p.length ? `Pic ${bytes(most(p.map((x) => x.memoryMax)))}` : undefined}
          top={total}
          format={bytes}
          series={[{ name: 'Mémoire', color: BLUE, values: p.map((x) => x.memory), peaks: p.map((x) => x.memoryMax) }]}
        />
        <Chart
          {...base}
          title="Disque"
          now={live && `${bytes(live.diskUsed)} sur ${bytes(disk)}`}
          top={disk || 1}
          format={bytes}
          series={[{ name: 'Disque', color: BLUE, values: p.map((x) => x.disk) }]}
        />
      </div>
      <Values trend={state.data} disk />
    </>
  )
}

export function ServiceTrend({ service: s }: { service: Service }) {
  const [span, setSpan] = useState<Span>('jour')
  const state = useQuery({
    queryKey: ['trend', 'service', s.id, span],
    queryFn: () => unwrap(api.GET('/api/services/{id}/trend', { params: { path: { id: s.id }, query: { span } } })),
    refetchInterval: 60_000,
    placeholderData: (old) => old,
  })
  const p = state.data?.points ?? []
  const base = state.data && shared(state.data, span)
  const net = most(p.flatMap((x) => [x.rx, x.tx]))
  return (
    <>
      <SpanChoice value={span} onChange={setSpan} />
      <Failure>{state.isError && messageOf(state.error)}</Failure>
      {state.data && base && (
        <>
          <div className="charts one" aria-busy={state.isPlaceholderData}>
            <Chart
              {...base}
              title="Processeur"
              peak={p.length ? `Pic ${percent(most(p.map((x) => x.cpuMax)))}` : undefined}
              top={Math.min(100, topFor(most(p.map((x) => x.cpu)), 5))}
              format={percent}
              series={[{ name: 'Processeur', color: BLUE, values: p.map((x) => x.cpu), peaks: p.map((x) => x.cpuMax) }]}
            />
            <Chart
              {...base}
              title="Mémoire"
              peak={p.length ? `Pic ${bytes(most(p.map((x) => x.memoryMax)))}` : undefined}
              top={s.limits.memoryBytes || topFor(most(p.map((x) => x.memory)), 1024 * 1024)}
              format={bytes}
              series={[
                { name: 'Mémoire', color: BLUE, values: p.map((x) => x.memory), peaks: p.map((x) => x.memoryMax) },
              ]}
            />
            {net > 0 && (
              <Chart
                {...base}
                title="Réseau"
                top={topFor(net, 1024)}
                format={rate}
                series={[
                  { name: 'reçu', color: BLUE, values: p.map((x) => x.rx) },
                  { name: 'envoyé', color: YELLOW, values: p.map((x) => x.tx) },
                ]}
              />
            )}
          </div>
          <Values trend={state.data} net={net > 0} />
        </>
      )}
    </>
  )
}

const kindOf = (e: PastEvent) => (
  <span className={`state ${e.tone}`}>
    {e.text}
    {e.count > 1 && `, ${plural(e.count, 'fois', 'fois')}`}
  </span>
)
const stamp = (e: PastEvent) => (
  <>
    {dateTime(e.lastAt)}
    {e.count > 1 && <small className="mute under">depuis {dateTime(e.at)}</small>}
  </>
)

export function EventTable({ events, search }: { events: PastEvent[]; search: string }) {
  const view = useLive((s) => s.view)
  const q = search.trim().toLowerCase()
  const byName = new Map((view ? everyone(view) : []).map((s) => [s.name, s]))
  return (
    <Table
      rows={events.filter((e) => `${e.name} ${e.text}`.toLowerCase().includes(q))}
      id={(e) => String(e.id)}
      empty={
        q
          ? 'Aucun événement ne correspond.'
          : 'Rien à signaler depuis que Nexora garde l’historique. Les arrêts, redémarrages et mises à jour apparaîtront ici.'
      }
      columns={[
        { label: 'Quand', width: '210px', cell: stamp },
        {
          label: 'Où',
          width: '30%',
          cell: (e) => {
            const s = byName.get(e.name)
            return s ? (
              <Link to="/" search={{ service: s.id }} className="peer">
                <ServiceLogo service={s} size={26} /> {s.name}
              </Link>
            ) : (
              e.name
            )
          },
        },
        { label: 'Quoi', cell: kindOf },
      ]}
    />
  )
}

/** Les derniers événements d'un service, dans sa fiche. */
export function ServiceEvents({ service: s }: { service: Service }) {
  const state = useQuery({
    queryKey: ['events', s.id],
    queryFn: () => unwrap(api.GET('/api/services/{id}/events', { params: { path: { id: s.id } } })),
    refetchInterval: 20_000,
  })
  if (!state.data) return <Failure>{state.isError && messageOf(state.error)}</Failure>
  if (state.data.length === 0)
    return <p className="mute">Rien à signaler depuis que Nexora garde l’historique de ce service.</p>
  return (
    <ul className="plain happened">
      {state.data.slice(0, 20).map((e) => (
        <li key={e.id}>
          <time dateTime={e.lastAt} title={dateTime(e.lastAt)} className="mute">
            {ago(e.lastAt)}
          </time>
          {kindOf(e)}
        </li>
      ))}
    </ul>
  )
}
