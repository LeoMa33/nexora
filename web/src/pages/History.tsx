import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { api, messageOf, unwrap } from '../api/client'
import { useLive } from '../api/live'
import { dateTime } from '../lib/format'
import { Failure, Page, Table } from '../ui/parts'
import { EventTable, NodeTrend, type Span, SpanChoice } from './trends'

export function History() {
  const view = useLive((s) => s.view)
  const [span, setSpan] = useState<Span>('jour')
  const [chosen, setChosen] = useState('')
  const [search, setSearch] = useState('')
  const [all, setAll] = useState(false)
  const past = useQuery({
    queryKey: ['past'],
    queryFn: () => unwrap(api.GET('/api/history')),
    refetchInterval: 15_000,
  })
  if (!view) return null
  const node = view.nodes.find((n) => n.id === chosen) ?? view.nodes[0]
  const q = search.trim().toLowerCase()
  const actions = (past.data?.actions ?? []).filter((a) => `${a.action} ${a.detail}`.toLowerCase().includes(q))
  return (
    <Page
      title="Historique"
      intro="Ce qui s’est passé sur votre infrastructure, et ce que vous avez fait depuis Nexora."
    >
      <section className="stacked">
        <div className="bar">
          <SpanChoice value={span} onChange={setSpan} />
          {view.nodes.length > 1 && node && (
            <select aria-label="Serveur" value={node.id} onChange={(e) => setChosen(e.target.value)}>
              {view.nodes.map((n) => (
                <option key={n.id} value={n.id}>
                  {n.name}
                </option>
              ))}
            </select>
          )}
        </div>
        {node && <NodeTrend key={node.id} node={node} span={span} />}
        <p className="mute small">Nexora garde ses mesures 30 jours. Un trou veut dire qu’il ne tournait pas.</p>
      </section>
      <Failure>{past.isError && messageOf(past.error)}</Failure>
      {past.data && (
        <>
          <div className="bar">
            <input
              type="search"
              placeholder="Chercher un service, une action"
              aria-label="Chercher dans l’historique"
              value={search}
              onChange={(e) => setSearch(e.target.value)}
            />
          </div>
          <section>
            <h2>Événements</h2>
            <p className="mute">Arrêts, redémarrages, pannes et mises à jour des 90 derniers jours.</p>
            <EventTable events={past.data.events} search={search} />
          </section>
          <section>
            <h2>Vos actions</h2>
            <p className="mute">Gardées un an. Nexora ne permet pas d’en effacer.</p>
            <Table
              rows={all || q ? actions : actions.slice(0, 20)}
              id={(a) => String(a.id)}
              empty="Aucune action ne correspond."
              columns={[
                { label: 'Quand', width: '210px', cell: (a) => dateTime(a.at) },
                { label: 'Action', width: '30%', cell: (a) => a.action },
                {
                  label: 'Détail',
                  cell: (a) => <span className="mute">{a.detail.startsWith('Mozilla/') ? '' : a.detail}</span>,
                },
              ]}
            />
            {!all && !q && actions.length > 20 && (
              <button type="button" className="btn small" onClick={() => setAll(true)}>
                Voir les {actions.length} actions
              </button>
            )}
          </section>
        </>
      )}
    </Page>
  )
}
