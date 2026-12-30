import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { api, messageOf, type Service, unwrap } from '../api/client'
import type { components } from '../api/schema'
import { ago, plural } from '../lib/format'
import { Dialog, Failure, Table } from '../ui/parts'

type Status = components['schemas']['Status']
type Scan = components['schemas']['Scan']

const SEVERITY = { critical: 'Critique', high: 'Élevée', medium: 'Moyenne', low: 'Faible' } as const
const busy = (x: Status) => x.state === 'waiting' || x.state === 'running'

export function useScans(enabled = true) {
  const queries = useQueryClient()
  const list = useQuery({
    queryKey: ['scans'],
    enabled,
    queryFn: () => unwrap(api.GET('/api/scans')),
    refetchInterval: (q) => (q.state.data?.some(busy) ? 3000 : false),
  })
  const ask = useMutation({
    mutationFn: (images: string[]) => unwrap(api.POST('/api/scans', { body: { images } })),
    onSettled: () => queries.invalidateQueries({ queryKey: ['scans'] }),
  })
  return { list, ask }
}

function Count({ scan: r }: { scan: Scan }) {
  if (!r.known) return <span className="mute">aucun logiciel reconnu dans l’image</span>
  const parts = [
    r.critical > 0 && plural(r.critical, 'critique'),
    r.high > 0 && plural(r.high, 'élevée'),
    r.medium > 0 && plural(r.medium, 'moyenne'),
    r.low > 0 && plural(r.low, 'faible'),
  ].filter(Boolean)
  if (parts.length === 0) return <span className="good">aucune faille connue</span>
  return <span className={r.critical ? 'bad' : r.high ? 'warn' : undefined}>{parts.join(', ')}</span>
}

const weight = (x: Status) => (x.result ? x.result.critical * 1e6 + x.result.high * 1e3 + x.result.medium : -1)

/** Les images en service et leurs failles connues. */
export function Flaws() {
  const { list, ask } = useScans()
  const [open, setOpen] = useState<string>()
  const rows = [...(list.data ?? [])].sort((a, b) => weight(b) - weight(a))
  const shown = rows.find((x) => x.image === open)
  const idle = rows.filter((x) => !busy(x))
  return (
    <section>
      <div className="heading">
        <h2>Failles connues des images en service</h2>
        <button
          type="button"
          className="btn small"
          disabled={ask.isPending || idle.length === 0}
          onClick={() => ask.mutate(idle.map((x) => x.image))}
        >
          {idle.length < rows.length ? `Recherche en cours, encore ${rows.length - idle.length}` : 'Tout vérifier'}
        </button>
      </div>
      <p className="mute">
        Nexora confie une copie de chaque image à Trivy, un outil libre, sans accès à Docker ni à vos services. Pendant
        la recherche, environ 2 Go de disque sont occupés.
      </p>
      <Failure>{(list.isError && messageOf(list.error)) || (ask.isError && messageOf(ask.error))}</Failure>
      <Table
        rows={rows}
        id={(x) => x.image}
        empty="Aucune image en service."
        columns={[
          { label: 'Image', cell: (x) => <b className="mono">{x.image.split('@')[0]}</b> },
          { label: 'Services', cell: (x) => x.services.join(', ') },
          { label: 'Failles', cell: (x) => <Outcome status={x} /> },
          {
            label: 'Actions',
            width: '190px',
            cell: (x) => (
              <span className="acts">
                <button type="button" className="btn small" disabled={busy(x)} onClick={() => ask.mutate([x.image])}>
                  Vérifier
                </button>
                {x.result && x.result.flaws.length > 0 && (
                  <button type="button" className="btn small" onClick={() => setOpen(x.image)}>
                    Détail
                  </button>
                )}
              </span>
            ),
          },
        ]}
      />
      {shown?.result && <Detail image={shown.image} scan={shown.result} onClose={() => setOpen(undefined)} />}
    </section>
  )
}

function Outcome({ status: x }: { status: Status }) {
  if (x.state === 'running') return <span>recherche en cours</span>
  if (x.state === 'waiting') return <span className="mute">en attente</span>
  return (
    <>
      {x.error && <span className="bad">{x.error} </span>}
      {x.result ? (
        <>
          <Count scan={x.result} />
          <small className="mute"> vérifiée {ago(x.result.at)}</small>
        </>
      ) : (
        !x.error && <span className="mute">jamais vérifiée</span>
      )}
    </>
  )
}

function Detail({ image, scan: r, onClose }: { image: string; scan: Scan; onClose: () => void }) {
  const total = r.critical + r.high + r.medium + r.low
  return (
    <Dialog
      title={`Failles de ${image.split('@')[0]}`}
      onClose={onClose}
      onSubmit={onClose}
      cancel="Fermer"
      actions={null}
    >
      <p>
        <Count scan={r} />
        {r.system && `, système ${r.system}`}
      </p>
      {r.ended && <p className="bad">Ce système n’est plus corrigé. Passez à une version plus récente de l’image.</p>}
      <p className="mute">
        {r.fixable > 0
          ? `${plural(r.fixable, 'faille')} critiques ou élevées ont déjà un correctif. Une version plus récente de l’image le contient souvent.`
          : 'Aucune faille critique ou élevée n’a encore de correctif publié.'}
      </p>
      <ul className="flaws">
        {r.flaws.map((f) => (
          <li key={`${f.id} ${f.package} ${f.installed}`}>
            <b className={f.severity === 'critical' ? 'bad' : f.severity === 'high' ? 'warn' : 'mute'}>
              {SEVERITY[f.severity]}
            </b>
            <span>
              <span className="mono">
                {f.package} {f.installed}
              </span>
              <small className="mute">{f.title || 'Sans description'}</small>
              <small>
                {f.link ? (
                  <a href={f.link} target="_blank" rel="noreferrer">
                    {f.id}
                  </a>
                ) : (
                  f.id
                )}
                {f.fixed ? `, corrigée dans ${f.fixed}` : ', pas encore corrigée'}
              </small>
            </span>
          </li>
        ))}
      </ul>
      {total > r.flaws.length && <p className="mute">Seules les {r.flaws.length} plus graves sont affichées.</p>}
    </Dialog>
  )
}

/** Dans la fiche d'un service, l'état de son image. */
export function ServiceFlaws({ service: s }: { service: Service }) {
  const { list, ask } = useScans()
  const [open, setOpen] = useState(false)
  const x = list.data?.find((i) => i.services.includes(s.name))
  if (!x) return null
  return (
    <>
      <h3>Failles connues</h3>
      <div className="entry">
        <span>
          <Outcome status={x} />
        </span>
        <span className="acts">
          {x.result && x.result.flaws.length > 0 && (
            <button type="button" className="btn small" onClick={() => setOpen(true)}>
              Détail
            </button>
          )}
          <button type="button" className="btn small" disabled={busy(x)} onClick={() => ask.mutate([x.image])}>
            Vérifier
          </button>
        </span>
      </div>
      <Failure>{ask.isError && messageOf(ask.error)}</Failure>
      {open && x.result && <Detail image={x.image} scan={x.result} onClose={() => setOpen(false)} />}
    </>
  )
}
