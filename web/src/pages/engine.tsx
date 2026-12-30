import { type QueryClient, useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useState } from 'react'
import { api, messageOf, unwrap, type View } from '../api/client'
import type { components } from '../api/schema'
import { ago, plural } from '../lib/format'
import { Copy, Dialog, Failure } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'

type Site = components['schemas']['EngineSite']

const COMMAND = 'sudo apt update && sudo apt upgrade'
const key = (node: string) => ['engine', node]
const read = (node: string, fresh: boolean) =>
  unwrap(api.GET('/api/nodes/{node}/docker', { params: { path: { node }, query: { fresh } } }))

/** La partie lisible d'une version de paquet, sauf si elle ne suffit pas à distinguer l'autre. */
const brief = (v: string, other: string) => {
  const short = (x: string) => x.replace(/^\d+:/, '').replace(/-.*$/, '')
  return short(v) === short(other) ? v.replace(/^\d+:/, '').replace(/~.*$/, '') : short(v)
}

/** Vrai pendant que Docker se met à jour, selon la dernière réponse reçue. */
export const upgrading = (queries: QueryClient) =>
  queries.getQueriesData<Site>({ queryKey: ['engine'] }).some(([, s]) => s?.last?.state === 'running')

/** La version de Docker d'un serveur, donc de Swarm, et sa mise à jour. */
export function Engine({ view, node, system }: { view: View; node: string; system?: boolean }) {
  const queries = useQueryClient()
  const [open, setOpen] = useState(false)
  const [asking, setAsking] = useState(false)
  const [problem, setProblem] = useState<string>()
  const site = useQuery({
    queryKey: key(node),
    queryFn: () => read(node, false),
    staleTime: 10 * 60_000,
    // Pendant la mise à jour, Nexora s'arrête puis revient : redemander jusqu'au résultat.
    refetchInterval: (q) =>
      q.state.data?.last?.state === 'running' || q.state.data?.last?.missing.length ? 5000 : false,
    retry: 2,
  })
  const s = site.data
  const look = async () => {
    setAsking(true)
    setProblem(undefined)
    try {
      queries.setQueryData(key(node), await read(node, true))
    } catch (e) {
      setProblem(messageOf(e))
    }
    setAsking(false)
  }
  if (!s)
    return (
      <p className="mute">
        {site.isError ? `Version de Docker : ${messageOf(site.error)}` : 'Recherche d’une nouvelle version de Docker.'}
      </p>
    )
  const running = s.last?.state === 'running'
  return (
    <>
      <Outcome site={s} />
      {!running && (
        <p className="mute">
          {s.packages.length > 0 ? (
            <>
              {s.offer
                ? `Docker ${s.offer} est disponible, vous avez la version ${s.installed}. `
                : `${plural(s.packages.length, 'composant')} de Docker à mettre à jour. `}
              <button type="button" className="link" onClick={() => setOpen(true)}>
                Mettre à jour
              </button>
            </>
          ) : (
            <>
              {s.blocks[0] ?? `Docker ${s.installed} est à jour, vérifié ${ago(s.checked)}. `}
              {s.blocks.length === 0 && (
                <button type="button" className="link" disabled={asking} onClick={look}>
                  {asking ? 'Lecture des dépôts' : 'Vérifier maintenant'}
                </button>
              )}
            </>
          )}
        </p>
      )}
      <Failure>{problem}</Failure>
      {system && (s.updates > 0 || s.reboot) && (
        <div className="mute">
          {s.updates > 0 && (
            <>
              <p>
                {plural(s.updates, 'mise à jour', 'mises à jour')} du système
                {s.security > 0 && `, dont ${s.security} de sécurité`}. À lancer sur le serveur :
              </p>
              <p>
                <span className="mono">{COMMAND}</span> <Copy text={COMMAND} label="Copier" />
              </p>
            </>
          )}
          {s.reboot && <p className="warn">Le système demande un redémarrage du serveur.</p>}
        </div>
      )}
      {open && (
        <UpgradeDialog
          view={view}
          node={node}
          site={s}
          onClose={() => {
            setOpen(false)
            queries.invalidateQueries({ queryKey: key(node) })
          }}
        />
      )}
    </>
  )
}

/** Où en est la dernière mise à jour, pendant une semaine. */
function Outcome({ site }: { site: Site }) {
  const r = site.last
  if (!r) return null
  if (r.state === 'running')
    return (
      <p className="warn" role="status">
        Passage de Docker {r.from} à {r.to} en cours. Nexora va s’arrêter puis revenir seul.
      </p>
    )
  if (Date.now() - new Date(r.at).getTime() > 7 * 86_400_000) return null
  const back =
    r.missing.length === 0 ? (
      <p>Les services qui marchaient avant sont tous revenus.</p>
    ) : (
      <p className="warn">
        {r.missing.length > 1 ? 'Pas encore revenus' : 'Pas encore revenu'} : {r.missing.join(', ')}.{' '}
        <Link to="/services">Voir les services</Link>
      </p>
    )
  if (r.state === 'done')
    return (
      <div role="status">
        <p className="good">
          Docker est passé de {r.from} à {r.to}, {ago(r.at)}.
        </p>
        {back}
      </div>
    )
  return (
    <div className="failure" role="status">
      <b>
        {r.state === 'reverted'
          ? `Docker ${r.to} n’a pas pu s’installer. La version ${r.from} est revenue.`
          : 'La mise à jour de Docker a échoué'}
      </b>
      {r.problem && <p className="mono">{r.problem}</p>}
      <p>
        Le détail est dans <span className="mono">/var/lib/nexora/save/docker/journal.txt</span>, sur le serveur.
      </p>
      {back}
    </div>
  )
}

function UpgradeDialog({
  view,
  node,
  site: s,
  onClose,
}: {
  view: View
  node: string
  site: Site
  onClose: () => void
}) {
  const run = useSensitive({
    action: () =>
      unwrap(
        api.POST('/api/nodes/{node}/docker', {
          params: { path: { node } },
          body: { packages: s.packages, before: [] },
        }),
      ),
    onDone: onClose,
  })
  const cut = view.services.filter(
    (x) => x.orchestrator !== 'kubernetes' && x.tasks.some((t) => t.nodeId === node && t.state === 'running'),
  )
  const name = view.nodes.find((n) => n.id === node)?.name
  return (
    <Dialog
      title={view.nodes.length > 1 ? `Mettre Docker à jour sur ${name}` : 'Mettre Docker à jour'}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending || s.blocks.length > 0}>
          {run.pending ? 'Téléchargement' : 'Mettre à jour maintenant'}
        </button>
      }
    >
      {s.blocks.map((b) => (
        <Failure key={b}>{b}</Failure>
      ))}
      <div>
        {s.packages.map((p) => (
          <p key={p.name} className="row" title={`${p.from} remplacé par ${p.to}`}>
            <span className="mono">{p.name}</span>
            <span className="mute">
              {brief(p.from, p.to)} remplacé par {brief(p.to, p.from)}
            </span>
          </p>
        ))}
      </div>
      <p className="warn">
        Tout ce que Docker fait tourner sur ce serveur s’arrête puis redémarre, Nexora compris. Comptez une minute ou
        deux de coupure.
      </p>
      <details>
        <summary>{plural(cut.length, 'service coupé', 'services coupés')}</summary>
        <p>{cut.map((x) => x.name).join(', ')}</p>
      </details>
      {s.alone.length > 0 && (
        <p>Docker ne relance pas seul {s.alone.join(', ')}. Nexora s’en charge à la fin de la mise à jour.</p>
      )}
      <p className="mute">
        L’état de Swarm est copié avant et tout est téléchargé avant la coupure. La mise à jour continue pendant que
        Nexora est arrêté.{' '}
        {s.returnable
          ? 'Si la nouvelle version ne démarre pas, l’ancienne revient.'
          : 'Votre système ne distribue plus l’ancienne version : un retour en arrière automatique est impossible.'}
      </p>
      {run.identity}
    </Dialog>
  )
}
