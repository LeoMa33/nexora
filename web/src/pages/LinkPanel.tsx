import { Link } from '@tanstack/react-router'
import { type ReactNode, useState } from 'react'
import type { Service, View } from '../api/client'
import { useLive } from '../api/live'
import {
  bridged,
  entryLabel,
  exposed,
  groupNetworks,
  idleMembers,
  isKube,
  isNPM,
  isOwn,
  linkable,
  type Network,
  portLabel,
  sharedNetworks,
  sitesOf,
  spaceOf,
} from '../lib/infra'
import { fluxOf } from '../lib/traffic'
import { VISITORS } from '../map/layout'
import { Icon } from '../ui/Icon'
import { ServiceLogo } from '../ui/parts'
import { DropPassage } from './bridge'
import { LetIn } from './guard'
import { CutDialog, type Pair } from './manage'
import { DropDomain, daysLeft, npmFor, PublishDialog, useNPM } from './publish'
import { FluxFacts } from './traffic'

const linkId = (l: { from: string; to: string }) => `${l.from}>${l.to}`

function Frame({
  label,
  title,
  onClose,
  children,
}: {
  label: string
  title: ReactNode
  onClose: () => void
  children: ReactNode
}) {
  return (
    <aside className="panel" aria-label={label}>
      <header>
        <div>{title}</div>
        <button type="button" className="icon" aria-label="Fermer le détail" onClick={onClose}>
          <Icon name="close" />
        </button>
      </header>
      {children}
    </aside>
  )
}

type Props = {
  view: View
  /** « appelant>appelé », comme sur la carte. */
  id: string
  onClose: () => void
  onOpen: (service: string) => void
  onRepair: (pair: Pair) => void
}

/** Le détail d'un lien de la carte, avec de quoi le modifier ou le couper. */
export function LinkPanel({ view, id, onClose, onOpen, onRepair }: Props) {
  const [editing, setEditing] = useState<string>()
  const [dropping, setDropping] = useState<string>()
  const [publishing, setPublishing] = useState(false)
  const [cutting, setCutting] = useState(false)
  const [a, b] = id.split('>')
  const flux = fluxOf(
    useLive((s) => s.traffic),
    a ?? '',
    b ?? '',
  )
  const from = view.services.find((s) => s.id === a)
  const to = view.services.find((s) => s.id === b)
  const npm = from && isNPM(from) ? from : undefined
  const { state } = useNPM(npm)
  const link = view.links.find((l) => linkId(l) === id)
  const missed = link ? undefined : view.missed.find((l) => linkId(l) === id)
  const call = link ?? missed
  const passage = view.passages.find(
    (p) => p.to === b && a !== VISITORS && from && isKube(from) && p.space === spaceOf(from),
  )
  const [closing, setClosing] = useState(false)
  const outside = a === VISITORS

  const point = (s: Service) => (
    <button type="button" className="peer" onClick={() => onOpen(s.id)}>
      <ServiceLogo service={s} size={44} /> <b>{s.name}</b>
    </button>
  )
  if (!to || (!outside && (!from || (!call && !passage))))
    return (
      <Frame label="Lien" title={<h2>Lien</h2>} onClose={onClose}>
        <p className="mute">Ce lien n’existe plus.</p>
      </Frame>
    )
  const shared = from ? sharedNetworks(view, from, to) : []
  const cross = from !== undefined && bridged(from, to)
  const locked = !linkable(to) || (from !== undefined && !linkable(from))
  const publisher = npmFor(view, to)
  const entries = call?.entries ?? []
  const editable = (s: Service) => s.orchestrator === 'swarm' && !isOwn(s)

  return (
    <Frame label="Détail du lien" title={<h2>Lien</h2>} onClose={onClose}>
      <div className="route">
        {from ? point(from) : <b className="peer">Extérieur</b>}
        <span className={missed ? 'bad' : 'mute'}>
          {missed ? 'ne peut pas appeler' : outside || !call ? 'peut joindre' : 'appelle'}
        </span>
        {point(to)}
      </div>
      {missed && from && (
        <div className="failure soft">
          <b>Appel impossible</b>
          <p>
            {missed.why === 'filtre'
              ? `Vous avez limité les appels que ${to.shortName} accepte.`
              : cross
                ? 'Ce nom ou ce port n’existe pas dans le cluster Kubernetes.'
                : shared.length > 0
                  ? 'Le nom utilisé n’existe pas sur leur réseau commun.'
                  : 'Les deux services n’ont aucun réseau commun.'}
          </p>
          {missed.why === 'filtre' && <LetIn view={view} from={from} to={to} port={missed.port} />}
          {!locked && !cross && (
            <button
              type="button"
              className="btn small"
              onClick={() => onRepair({ from: from.id, to: to.id, host: missed.host, via: missed.via })}
            >
              Réparer
            </button>
          )}
        </div>
      )}
      <dl>
        {call && (
          <>
            <dt>Trouvé dans</dt>
            <dd>
              {call.via ? (
                <span className="mono">{call.via}</span>
              ) : call.measured && call.entries.length === 0 ? (
                'le trafic mesuré'
              ) : npm ? (
                'la configuration de NPM'
              ) : (
                'la configuration du proxy'
              )}
            </dd>
            {call.host && (
              <>
                <dt>Adresse appelée</dt>
                <dd className="mono">
                  {call.host}
                  {call.port > 0 && `:${call.port}`}
                </dd>
              </>
            )}
            {!cross && (
              <>
                <dt>{shared.length > 1 ? 'Réseaux communs' : 'Réseau commun'}</dt>
                <dd>{shared.map((n) => n.name).join(', ') || 'aucun'}</dd>
              </>
            )}
          </>
        )}
        {cross && (
          <>
            <dt>Chemin</dt>
            <dd>
              {passage
                ? 'un relais de Nexora sur ce serveur'
                : from && isKube(from)
                  ? 'le réseau de Kubernetes'
                  : 'l’adresse fixe du service'}
            </dd>
          </>
        )}
        {passage && (
          <>
            <dt>Nom dans Kubernetes</dt>
            <dd className="mono">{`${passage.name}:${passage.target}`}</dd>
          </>
        )}
        {outside && sitesOf(view, to).length > 0 && (
          <>
            <dt>Domaines de Kubernetes</dt>
            <dd>{sitesOf(view, to).join(', ')}</dd>
          </>
        )}
        {outside && exposed(to).length > 0 && (
          <>
            <dt>{exposed(to).length > 1 ? 'Ports ouverts' : 'Port ouvert'}</dt>
            <dd>{exposed(to).map(portLabel).join(', ')}</dd>
          </>
        )}
      </dl>
      {flux && (
        <section>
          <h3>Trafic</h3>
          <FluxFacts flux={flux} />
          {flux.requests > 0 && (
            <Link to="/requetes" search={{ service: to.id }} className="btn small">
              Voir les requêtes
            </Link>
          )}
        </section>
      )}
      {passage && passage.state !== 'ok' && <p className="failure">{passage.problem || 'Le relais démarre.'}</p>}
      {passage && !call && (
        <p className="mute">
          Aucune variable repérée n’appelle cette adresse. Écrivez-la dans les réglages de {from?.shortName}, ou retirez
          le passage.
        </p>
      )}
      {entries.length > 0 && (
        <section className="entries">
          <h3>Domaines</h3>
          {entries.map((e) => {
            const d = state.data?.domains.find((x) => x.names.includes(e))
            const c = state.data?.certificates.find((x) => x.id === d?.certificate)
            const web = !e.startsWith(':')
            return (
              <div key={e} className="entry">
                <span>
                  {web && !e.startsWith('*') ? (
                    <a href={`${d && !d.certificate ? 'http' : 'https'}://${e}`} target="_blank" rel="noreferrer">
                      {e}
                    </a>
                  ) : (
                    entryLabel(e)
                  )}
                  {d && (
                    <small className="mute">
                      {c ? `${c.label || c.names[0]}, expire dans ${daysLeft(c)} jours` : 'Sans certificat'}
                    </small>
                  )}
                </span>
                {web && npm && (
                  <span className="acts">
                    <button
                      type="button"
                      className="btn small"
                      aria-label={`Modifier ${e}`}
                      onClick={() => setEditing(e)}
                    >
                      Modifier
                    </button>
                    <button
                      type="button"
                      className="btn small alert"
                      aria-label={`Supprimer ${e}`}
                      onClick={() => setDropping(e)}
                    >
                      Supprimer
                    </button>
                  </span>
                )}
              </div>
            )
          })}
        </section>
      )}
      {outside && (
        <p className="mute">
          {isNPM(to)
            ? 'Les visiteurs de tous vos domaines entrent par ici.'
            : 'Ces ports se joignent directement, sans passer par un domaine.'}
        </p>
      )}
      <div className="acts">
        {npm && !locked && (
          <button type="button" className="btn small" onClick={() => setPublishing(true)}>
            Ajouter un domaine
          </button>
        )}
        {outside && publisher && !isNPM(to) && linkable(to) && (
          <button type="button" className="btn small" onClick={() => setPublishing(true)}>
            Publier sur un domaine
          </button>
        )}
        {outside && editable(to) && (
          <Link to="/service" search={{ id: to.id }} className="btn small">
            Modifier ou fermer un port
          </Link>
        )}
        {from && !npm && editable(from) && call?.via && (
          <Link to="/service" search={{ id: from.id }} className="btn small">
            Modifier la variable
          </Link>
        )}
        {passage && (
          <button type="button" className="btn small alert" onClick={() => setClosing(true)}>
            Retirer le passage
          </button>
        )}
        {from && !locked && !cross && shared.length > 0 && (
          <button type="button" className="btn small alert" onClick={() => setCutting(true)}>
            Couper le lien
          </button>
        )}
      </div>
      {publishing && publisher && (
        <PublishDialog view={view} npm={npm ?? publisher} service={to} onClose={() => setPublishing(false)} />
      )}
      {editing && npm && <PublishDialog view={view} npm={npm} name={editing} onClose={() => setEditing(undefined)} />}
      {dropping && npm && <DropDomain npm={npm} name={dropping} onClose={() => setDropping(undefined)} />}
      {closing && passage && <DropPassage passage={passage} onClose={() => setClosing(false)} />}
      {cutting && from && call && (
        <CutDialog view={view} from={from} to={to} via={call.via} entries={entries} onClose={() => setCutting(false)} />
      )}
    </Frame>
  )
}

/** Tout ce qui est joignable depuis Internet. */
export function OutsidePanel({
  view,
  onClose,
  onLink,
  onPublish,
}: {
  view: View
  onClose: () => void
  onLink: (id: string) => void
  onPublish: () => void
}) {
  const doors = view.services.filter((s) => exposed(s).length > 0)
  const reached = (l: { from: string; to: string }) => view.links.some((x) => x.from === l.from && x.to === l.to)
  const routes = [
    ...view.links.map((l) => ({ ...l, broken: false })),
    ...view.missed.filter((l) => !reached(l)).map((l) => ({ ...l, broken: true })),
  ].filter((l) => l.entries.length > 0)
  return (
    <Frame label="Extérieur" title={<h2>Extérieur</h2>} onClose={onClose}>
      {view.services.some(isNPM) && (
        <button type="button" className="btn main" onClick={onPublish}>
          Publier un service
        </button>
      )}
      <section>
        <h3>Ports ouverts</h3>
        {doors.map((s) => (
          <button key={s.id} type="button" className="peer" onClick={() => onLink(`${VISITORS}>${s.id}`)}>
            <ServiceLogo service={s} size={30} /> {s.name}
            <span className="mute push">{exposed(s).map(portLabel).join(', ')}</span>
          </button>
        ))}
      </section>
      <section>
        <h3>Domaines</h3>
        {routes.map((l) => {
          const s = view.services.find((x) => x.id === l.to)
          return (
            s && (
              <button key={linkId(l)} type="button" className="peer" onClick={() => onLink(linkId(l))}>
                <ServiceLogo service={s} size={30} />
                <span>
                  {l.entries.map(entryLabel).join(', ')}
                  <small className={l.broken ? 'bad' : 'mute'}>
                    {s.name}
                    {l.broken && ', appel impossible'}
                  </small>
                </span>
              </button>
            )
          )
        })}
        {view.sites
          .filter((x) => x.open)
          .map((x) => {
            const s = view.services.find((y) => y.id === x.service)
            return (
              s && (
                <button
                  key={x.host + x.service}
                  type="button"
                  className="peer"
                  onClick={() => onLink(`${VISITORS}>${s.id}`)}
                >
                  <ServiceLogo service={s} size={30} />
                  <span>
                    {x.host}
                    <small className="mute">{s.name}, par Kubernetes</small>
                  </span>
                </button>
              )
            )
          })}
        {routes.length === 0 && !view.sites.some((x) => x.open) && <p className="mute">Aucun domaine repéré.</p>}
      </section>
    </Frame>
  )
}

/** Un réseau : ses services, les appels qui y passent, et de quoi le modifier. */
export function NetworkPanel({
  view,
  network,
  onClose,
  onLink,
  onOpen,
  onEdit,
}: {
  view: View
  network: Network
  onClose: () => void
  onLink: (id: string) => void
  onOpen: (service: string) => void
  onEdit: (without?: string) => void
}) {
  const group = groupNetworks(view).groups.find((g) => g.name === network.name)
  const members = group?.members ?? []
  const idle = new Set((group ? idleMembers(view, group) : []).map((s) => s.id))
  const inside = new Set(members.map((s) => s.id))
  const calls = view.links.filter((l) => inside.has(l.from) && inside.has(l.to))
  const nameOf = (id: string) => view.services.find((s) => s.id === id)?.shortName
  const own = isOwn(network)
  return (
    <Frame label={`Réseau ${network.name}`} title={<h2>{network.name}</h2>} onClose={onClose}>
      <p className="mute">
        {network.scope === 'swarm' ? 'Réseau Swarm, commun à tous les serveurs' : 'Réseau d’un seul serveur'}
        {network.internal && ', sans accès à Internet'}. Ses services peuvent se joindre entre eux.
      </p>
      {!own && (
        <div className="acts">
          <button type="button" className="btn small" onClick={() => onEdit()}>
            Modifier le réseau
          </button>
        </div>
      )}
      <section>
        <h3>Services reliés</h3>
        {members.map((s) => (
          <div key={s.id} className="entry">
            <button type="button" className="peer" onClick={() => onOpen(s.id)}>
              <ServiceLogo service={s} size={30} />
              <span>
                {s.name}
                {idle.has(s.id) && <small className="warn">aucun usage repéré</small>}
              </span>
            </button>
            {!own && !isOwn(s) && (
              <button
                type="button"
                className="btn small alert"
                aria-label={`Retirer ${s.name} de ${network.name}`}
                onClick={() => onEdit(s.id)}
              >
                Retirer
              </button>
            )}
          </div>
        ))}
      </section>
      <section>
        <h3>Appels repérés</h3>
        {calls.map((l) => (
          <button key={linkId(l)} type="button" className="peer" onClick={() => onLink(linkId(l))}>
            {nameOf(l.from)} vers {nameOf(l.to)}
          </button>
        ))}
        {calls.length === 0 && <p className="mute">Aucun, ni dans les variables ni dans NPM.</p>}
      </section>
    </Frame>
  )
}
