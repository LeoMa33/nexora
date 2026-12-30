import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { type ReactNode, useState } from 'react'
import { api, messageOf, unwrap, type View } from '../api/client'
import { useLive } from '../api/live'
import type { components } from '../api/schema'
import { bytes, dateTime, percent, plural } from '../lib/format'
import { isOwn, TOOLS } from '../lib/infra'
import { Icon } from '../ui/Icon'
import { Copy, Dialog, Failure, Page } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'
import { Engine } from './engine'
import { Kubernetes } from './kube'
import { Moves } from './moves'

type Node = View['nodes'][number]
type Swarm = components['schemas']['Swarm']
type Action = 'join-worker' | 'join-manager' | 'rotate-worker' | 'rotate-manager' | 'lock' | 'unlock' | 'key' | 'copy'

const turn = (action: Action) => unwrap(api.POST('/api/swarm/{action}', { params: { path: { action } } }))

export function Orchestrators() {
  const view = useLive((s) => s.view)
  const queries = useQueryClient()
  const [open, setOpen] = useState<'join' | 'tokens' | 'lock' | 'unlock' | 'key' | 'copy'>()
  const state = useQuery({ queryKey: ['swarm'], queryFn: () => unwrap(api.GET('/api/swarm')) })
  if (!view) return null
  const swarm = state.data
  const versionOf = (kind: string) => view.orchestrators.find((o) => o.kind === kind)?.version
  const of = (kind: string) => view.services.filter((s) => s.orchestrator === kind)
  const projects = new Set(of('compose').map((s) => s.stack)).size
  const close = () => {
    setOpen(undefined)
    queries.invalidateQueries({ queryKey: ['swarm'] })
  }
  return (
    <Page title="Orchestrateurs" intro="Ce qui lance vos services et les garde en marche.">
      <Failure>{state.isError && messageOf(state.error)}</Failure>
      <div className="cards wide">
        <div className="stacked">
          <section>
            <header>
              <h2>{TOOLS.swarm.name}</h2>
              <span className={view.online ? 'state good' : 'state bad'}>
                {view.online ? 'répond' : 'ne répond plus'}
              </span>
            </header>
            <dl>
              <dt>Version de Docker</dt>
              <dd>{versionOf('swarm')}</dd>
              <dt>Services</dt>
              <dd>
                <Link to="/services">{of('swarm').length}</Link>
              </dd>
              {swarm && (
                <>
                  <dt>Serveurs</dt>
                  <dd>
                    <Link to="/serveurs">{swarm.managers + swarm.workers}</Link>
                    {swarm.workers > 0 && `, dont ${plural(swarm.managers, 'manager')}`}
                  </dd>
                  <dt>Adresse du cluster</dt>
                  <dd className="mono">{swarm.address}</dd>
                  <dt>Verrouillé au redémarrage</dt>
                  <dd>{swarm.locked ? 'oui' : 'non'}</dd>
                </>
              )}
            </dl>
            {view.nodes.length === 1 && view.nodes[0] && <Engine view={view} node={view.nodes[0].id} />}
            {view.nodes.length > 1 && (
              <p className="mute">
                Docker se met à jour serveur par serveur, depuis <Link to="/serveurs">Serveurs</Link>.
              </p>
            )}
            {swarm && (
              <div className="acts">
                <button type="button" className="btn small" onClick={() => setOpen('join')}>
                  Ajouter un serveur
                </button>
                <button type="button" className="btn small" onClick={() => setOpen('tokens')}>
                  Renouveler les jetons
                </button>
                {swarm.locked && (
                  <button type="button" className="btn small" onClick={() => setOpen('key')}>
                    Voir la clé
                  </button>
                )}
                <button type="button" className="btn small" onClick={() => setOpen(swarm.locked ? 'unlock' : 'lock')}>
                  {swarm.locked ? 'Retirer le verrou' : 'Verrouiller au redémarrage'}
                </button>
              </div>
            )}
          </section>
          <Kubernetes view={view} />
          <Moves view={view} />
          {projects > 0 && (
            <section>
              <header>
                <h2>{TOOLS.compose.name}</h2>
              </header>
              <dl>
                <dt>Projets</dt>
                <dd>
                  <Link to="/stacks">{projects}</Link>
                </dd>
                <dt>Services</dt>
                <dd>{of('compose').length}</dd>
              </dl>
              <p className="mute">Chaque projet reste sur le serveur où vous l’avez lancé.</p>
            </section>
          )}
        </div>
        {swarm && (
          <section>
            <header>
              <h2>Copies de l’état de Swarm</h2>
            </header>
            <p className="mute">
              Services, réseaux, secrets et certificats du cluster, sans les données des volumes. Une copie est faite
              avec chaque sauvegarde de nuit, les 7 dernières sont gardées.
            </p>
            {swarm.copies.length === 0 && <p>Aucune copie pour l’instant.</p>}
            {swarm.copies.map((c) => (
              <p key={c.name} className="row">
                <span>{dateTime(c.at)}</span>
                <span className="mute">{bytes(c.size)}</span>
              </p>
            ))}
            {swarm.copies[0] && <Recovery swarm={swarm} name={swarm.copies[0].name} />}
            <div className="acts">
              <button type="button" className="btn small" onClick={() => setOpen('copy')}>
                Copier maintenant
              </button>
            </div>
          </section>
        )}
      </div>
      {open === 'join' && <JoinDialog onClose={close} />}
      {open === 'tokens' && <TokensDialog onClose={close} />}
      {open === 'lock' && (
        <SecretDialog
          title="Verrouiller au redémarrage"
          button="Verrouiller"
          action="lock"
          label="Clé de déverrouillage"
          after="Gardez cette clé hors du serveur. Après un redémarrage, lancez « docker swarm unlock » en SSH et collez-la."
          onClose={close}
        >
          <div className="note">
            <p>
              <b>Après chaque redémarrage de Docker ou du serveur, tout reste arrêté</b> jusqu’à ce que vous tapiez une
              clé en SSH. Vos services ne reviennent plus seuls, et Nexora non plus.
            </p>
          </div>
          <p>
            Le verrou protège les secrets de Swarm si quelqu’un copie le disque. Avec un seul serveur, il coûte souvent
            plus qu’il n’apporte.
          </p>
        </SecretDialog>
      )}
      {open === 'key' && (
        <SecretDialog
          title="Clé de déverrouillage"
          button="Afficher"
          action="key"
          label="Clé"
          after="À coller après « docker swarm unlock », en SSH."
          onClose={close}
        >
          <p>La clé s’affiche ici une fois votre identité confirmée.</p>
        </SecretDialog>
      )}
      {open === 'unlock' && (
        <ActDialog title="Retirer le verrou" button="Retirer" action={() => turn('unlock')} onClose={close}>
          <p>Vos services reviendront seuls après un redémarrage. L’ancienne clé ne servira plus.</p>
        </ActDialog>
      )}
      {open === 'copy' && (
        <ActDialog title="Copier l’état de Swarm" button="Copier" action={() => turn('copy')} onClose={close}>
          <p>
            La copie va dans <span className="mono">/var/lib/nexora/save/swarm</span>, lisible par root seulement car
            elle contient vos secrets. Rien n’est arrêté.
          </p>
        </ActDialog>
      )}
    </Page>
  )
}

function Recovery({ swarm, name }: { swarm: Swarm; name: string }) {
  const commands = [
    'sudo systemctl stop docker docker.socket',
    `sudo mv ${swarm.root}/swarm ${swarm.root}/swarm.casse`,
    `sudo tar -xzf /var/lib/nexora/save/swarm/${name} -C ${swarm.root}`,
    'sudo systemctl start docker',
    `sudo docker swarm init --force-new-cluster --advertise-addr ${swarm.address.replace(/:\d+$/, '')}`,
  ].join('\n')
  return (
    <div className="tips">
      <details className="advice">
        <summary>
          <b>Remettre une copie si Swarm ne démarre plus</b>
          <Icon name="chevron" />
        </summary>
        <p>À lancer en SSH sur le serveur. Swarm revient à l’état de la copie, puis relance vos services.</p>
        <pre className="code">{commands}</pre>
        <Copy text={commands} label="Copier les commandes" />
      </details>
    </div>
  )
}

function ActDialog({
  title,
  button,
  action,
  danger,
  children,
  onClose,
}: {
  title: string
  button: string
  action: () => Promise<unknown>
  danger?: boolean
  children: ReactNode
  onClose: () => void
}) {
  const run = useSensitive({ action, onDone: onClose })
  return (
    <Dialog
      title={title}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className={danger ? 'btn danger' : 'btn main'} disabled={run.pending}>
          {run.pending ? 'En cours' : button}
        </button>
      }
    >
      {children}
      {run.identity}
    </Dialog>
  )
}

/** Une action qui rend une valeur sensible, montrée une fois dans la fenêtre. */
function SecretDialog({
  title,
  button,
  action,
  label,
  after,
  children,
  onClose,
}: {
  title: string
  button: string
  action: Action
  label: string
  after: ReactNode
  children: ReactNode
  onClose: () => void
}) {
  const [secret, setSecret] = useState('')
  const run = useSensitive({ action: () => turn(action).then((r) => setSecret(r.secret)), onDone: () => {} })
  return (
    <Dialog
      title={title}
      onClose={onClose}
      onSubmit={secret ? onClose : run.submit}
      cancel={secret ? 'Fermer' : undefined}
      actions={
        !secret && (
          <button type="submit" className="btn main" disabled={run.pending}>
            {run.pending ? 'En cours' : button}
          </button>
        )
      }
    >
      {secret ? (
        <>
          <p>{label}</p>
          <pre className="code">{secret}</pre>
          <Copy text={secret} label="Copier" />
          <p className="mute">{after}</p>
        </>
      ) : (
        <>
          {children}
          {run.identity}
        </>
      )}
    </Dialog>
  )
}

function JoinDialog({ onClose }: { onClose: () => void }) {
  const [role, setRole] = useState<'worker' | 'manager'>('worker')
  return (
    <SecretDialog
      title="Ajouter un serveur"
      button="Afficher la commande"
      action={`join-${role}`}
      label="À lancer sur le nouveau serveur, où Docker est déjà installé :"
      after="Les deux serveurs doivent se joindre par les ports 2377 (TCP), 7946 (TCP et UDP) et 4789 (UDP). Vérifiez aussi le pare-feu de votre hébergeur et la page Accès. Cette commande donne accès au cluster : ne la partagez pas."
      onClose={onClose}
    >
      <fieldset className="checks ways whole">
        <legend>Rôle du nouveau serveur</legend>
        {(
          [
            ['worker', 'Exécuter des services', 'Le bon choix pour un deuxième serveur'],
            [
              'manager',
              'Diriger aussi le cluster',
              'Utile à partir de trois serveurs qui dirigent : avec deux, la perte d’un seul bloque les changements',
            ],
          ] as const
        ).map(([key, label, detail]) => (
          <label key={key} className="check">
            <input type="radio" name="role" checked={role === key} onChange={() => setRole(key)} />
            <span>
              {label}
              <small className="mute">{detail}</small>
            </span>
          </label>
        ))}
      </fieldset>
    </SecretDialog>
  )
}

const TokensDialog = ({ onClose }: { onClose: () => void }) => (
  <ActDialog
    title="Renouveler les jetons"
    button="Renouveler"
    action={async () => {
      await turn('rotate-worker')
      await turn('rotate-manager')
    }}
    onClose={onClose}
  >
    <p>
      Les anciennes commandes d’ajout ne marcheront plus. À faire si l’une d’elles a pu fuiter. Les serveurs déjà dans
      le cluster y restent.
    </p>
  </ActDialog>
)

type Move = { node: Node; kind: 'active' | 'pause' | 'drain' | 'manager' | 'worker' | 'drop' | 'clean' }

export function Servers() {
  const view = useLive((s) => s.view)
  const metrics = useLive((s) => s.metrics)
  const [move, setMove] = useState<Move>()
  const [joining, setJoining] = useState(false)
  if (!view) return null
  const several = view.nodes.length > 1
  const meter = (label: string, used: number, total: number, text: string) => (
    <div className="meter">
      <span>{label}</span>
      <span>{text}</span>
      <i>
        <b
          className={total && used / total > 0.9 ? 'full' : undefined}
          style={{ width: `${total ? Math.min(100, (used / total) * 100) : 0}%` }}
        />
      </i>
    </div>
  )
  return (
    <Page
      title="Serveurs"
      intro={`${plural(view.nodes.length, 'serveur')} dans ce cluster Swarm.`}
      aside={
        <button type="button" className="btn main" onClick={() => setJoining(true)}>
          Ajouter un serveur
        </button>
      }
    >
      <div className="cards">
        {view.nodes.map((n) => {
          const u = metrics?.nodes[n.id]
          const act = (kind: Move['kind'], label: string, tone = '') => (
            <button type="button" className={`btn small${tone}`} onClick={() => setMove({ node: n, kind })}>
              {label}
            </button>
          )
          return (
            <section key={n.id}>
              <header>
                <h2>{n.name}</h2>
                <span className={n.ready ? 'state good' : 'state bad'}>{n.ready ? 'joignable' : 'injoignable'}</span>
              </header>
              <p className="mute">
                {n.role === 'manager' ? 'Dirige le cluster' : 'Exécute des services'}, Docker {n.engine},{' '}
                {plural(n.cpus, 'cœur')}
              </p>
              {n.availability !== 'active' && (
                <p className="state warn">
                  {n.availability === 'drain'
                    ? 'Vidé : aucun service n’y est placé'
                    : 'En pause : aucun nouveau service n’y est placé'}
                </p>
              )}
              {u ? (
                <>
                  {meter('Processeur', u.cpu, 100, percent(u.cpu))}
                  {meter('Mémoire', u.memoryUsed, u.memoryTotal, `${bytes(u.memoryUsed)} sur ${bytes(u.memoryTotal)}`)}
                  {meter('Disque', u.diskUsed, u.diskTotal, `${bytes(u.diskUsed)} sur ${bytes(u.diskTotal)}`)}
                </>
              ) : (
                <p className="mute">L’agent de ce serveur ne répond pas.</p>
              )}
              {u && <Engine view={view} node={n.id} system />}
              <div className="acts">
                {u && act('clean', 'Nettoyer le disque')}
                {n.availability !== 'active' && act('active', 'Remettre en service')}
                {n.availability === 'active' && act('pause', 'Mettre en pause')}
                {several && n.availability !== 'drain' && act('drain', 'Vider')}
                {several && (n.role === 'manager' ? act('worker', 'Ne plus diriger') : act('manager', 'Faire diriger'))}
                {several && act('drop', 'Retirer', ' alert')}
              </div>
            </section>
          )
        })}
      </div>
      {joining && <JoinDialog onClose={() => setJoining(false)} />}
      {move?.kind === 'clean' && <CleanDialog node={move.node} onClose={() => setMove(undefined)} />}
      {move && move.kind !== 'clean' && (
        <MoveDialog view={view} node={move.node} kind={move.kind} onClose={() => setMove(undefined)} />
      )}
    </Page>
  )
}

const MOVES = {
  active: ['Remettre en service', 'Remettre en service'],
  pause: ['Mettre en pause', 'Mettre en pause'],
  drain: ['Vider', 'Vider'],
  manager: ['Faire diriger', 'Confier ce rôle'],
  worker: ['Ne plus faire diriger', 'Retirer ce rôle'],
  drop: ['Retirer', 'Retirer'],
} as const

function MoveDialog({
  view,
  node,
  kind,
  onClose,
}: {
  view: View
  node: Node
  kind: keyof typeof MOVES
  onClose: () => void
}) {
  const path = { path: { node: node.id } }
  const here = view.services.filter((s) => s.tasks.some((t) => t.nodeId === node.id && t.state === 'running'))
  const moving = here.filter((s) => s.orchestrator === 'swarm' && s.mode !== 'global' && !isOwn(s))
  const bound = moving.filter((s) => s.mounts.some((m) => m.type === 'volume' || m.type === 'bind'))
  const compose = here.filter((s) => s.orchestrator === 'compose')
  const names = (x: typeof here) => x.map((s) => s.name).join(', ')
  const managers = view.nodes.filter((n) => n.role === 'manager').length
  const [title, button] = MOVES[kind]
  const joined = kind === 'drop' && node.ready
  return (
    <ActDialog
      title={`${title} ${node.name}`}
      button={button}
      danger={kind === 'drain' || kind === 'drop'}
      action={() =>
        kind === 'drop'
          ? unwrap(api.DELETE('/api/nodes/{node}', { params: path }))
          : unwrap(
              api.POST('/api/nodes/{node}', {
                params: path,
                body: kind === 'manager' || kind === 'worker' ? { role: kind } : { availability: kind },
              }),
            )
      }
      onClose={onClose}
    >
      {kind === 'active' && <p>Swarm peut de nouveau y placer des services. Il n’y ramène pas ceux déjà déplacés.</p>}
      {kind === 'pause' && (
        <>
          <p>Les services en marche y restent, mais Swarm n’y lance plus rien.</p>
          {view.nodes.filter((n) => n.availability === 'active' && n.ready).length < 2 && (
            <div className="note">
              <p>
                <b>C’est votre seul serveur disponible.</b> Tant qu’il est en pause, un service qui s’arrête ne
                redémarre pas, et aucune mise à jour n’aboutit, celles de Nexora comprises.
              </p>
            </div>
          )}
        </>
      )}
      {kind === 'drain' && (
        <>
          <p>
            {moving.length
              ? `Swarm arrête ici ${names(moving)}, puis les relance sur un autre serveur.`
              : 'Aucun service Swarm à déplacer.'}
          </p>
          {bound.length > 0 && (
            <div className="note">
              <p>
                <b>Les volumes ne suivent pas.</b> {names(bound)} repartiraient sans leurs données sur l’autre serveur.
              </p>
            </div>
          )}
          {compose.length > 0 && <p>Les projets Compose restent ici : {names(compose)}.</p>}
        </>
      )}
      {kind === 'manager' && (
        <p>
          {node.name} gardera une copie de l’état du cluster, secrets compris.
          {managers === 1 &&
            ' Avec deux serveurs qui dirigent, la perte d’un seul bloque les changements : visez trois.'}
        </p>
      )}
      {kind === 'worker' && <p>{node.name} continue d’exécuter des services, mais ne garde plus l’état du cluster.</p>}
      {kind === 'drop' && (
        <>
          <p>Le serveur disparaît du cluster. Les données de ses volumes restent sur son disque.</p>
          {joined && (
            <>
              <p>Il est encore relié. Videz-le, puis lancez dessus :</p>
              <pre className="code">docker swarm leave</pre>
              <p className="mute">Revenez ici quand il apparaît injoignable.</p>
            </>
          )}
        </>
      )}
    </ActDialog>
  )
}

type Waste = components['schemas']['Waste']

function CleanDialog({ node, onClose }: { node: Node; onClose: () => void }) {
  const path = { path: { node: node.id } }
  const state = useQuery({
    queryKey: ['waste', node.id],
    gcTime: 0,
    refetchOnMount: 'always',
    queryFn: () => unwrap(api.GET('/api/nodes/{node}/waste', { params: path })),
  })
  return state.data ? (
    <Cleaning node={node} waste={state.data} onClose={onClose} />
  ) : (
    <Dialog title={`Nettoyer ${node.name}`} onClose={onClose} onSubmit={() => {}} actions={null}>
      {state.isError ? <Failure>{messageOf(state.error)}</Failure> : <p>Recherche de ce qui ne sert plus.</p>}
    </Dialog>
  )
}

const sum = (list: { size: number }[]) => list.reduce((n, x) => n + x.size, 0)

function Cleaning({ node, waste, onClose }: { node: Node; waste: Waste; onClose: () => void }) {
  // Une image sans registre et un conteneur peuvent contenir ce que rien d'autre n'a : à cocher soi-même.
  const [images, setImages] = useState(
    () => new Set(waste.images.filter((i) => !i.local || !i.tags.length).map((i) => i.id)),
  )
  const [containers, setContainers] = useState(new Set<string>())
  const [cache, setCache] = useState(waste.cache > 0)
  const [done, setDone] = useState<components['schemas']['Cleaned']>()
  const run = useSensitive({
    action: () =>
      unwrap(
        api.POST('/api/nodes/{node}/waste', {
          params: { path: { node: node.id } },
          body: { images: [...images], containers: [...containers], cache },
        }),
      ).then(setDone),
    onDone: () => {},
  })
  const flip = (set: Set<string>, id: string) => {
    const next = new Set(set)
    if (!next.delete(id)) next.add(id)
    return next
  }
  const nothing = images.size + containers.size === 0 && !cache
  const total =
    sum(waste.images.filter((i) => images.has(i.id))) +
    sum(waste.containers.filter((c) => containers.has(c.id))) +
    (cache ? waste.cache : 0)
  if (done)
    return (
      <Dialog title={`Nettoyer ${node.name}`} onClose={onClose} onSubmit={onClose} cancel="Fermer" actions={null}>
        <p>
          <b>{bytes(done.freed)} libérés.</b>
        </p>
        {done.failed.length > 0 && <Failure>Non supprimé : {done.failed.join(' ; ')}</Failure>}
      </Dialog>
    )
  const empty = waste.images.length + waste.containers.length === 0 && waste.cache === 0
  return (
    <Dialog
      title={`Nettoyer ${node.name}`}
      onClose={onClose}
      onSubmit={run.submit}
      cancel={empty ? 'Fermer' : undefined}
      actions={
        !empty && (
          <button type="submit" className="btn danger" disabled={run.pending || nothing}>
            {run.pending ? 'Nettoyage' : 'Supprimer'}
          </button>
        )
      }
    >
      {empty ? (
        <p>Rien à supprimer : tout ce qui est sur ce serveur sert à un service.</p>
      ) : (
        <p>
          Aucun service ne se sert de ce qui suit. Vos volumes ne sont pas concernés. La sélection libère au moins{' '}
          <b>{bytes(total)}</b>.
        </p>
      )}
      {waste.images.length > 0 && (
        <fieldset className="checks ways">
          <legend>Images</legend>
          {waste.images.map((i) => (
            <label key={i.id} className="check">
              <input type="checkbox" checked={images.has(i.id)} onChange={() => setImages(flip(images, i.id))} />
              <span>
                <span className="mono">{i.tags.join(', ') || `sans nom, ${i.id.slice(7, 19)}`}</span>
                <small className="mute">
                  {bytes(i.size)}
                  {i.local
                    ? i.tags.length
                      ? ', construite ici : aucun registre ne permet de la reprendre'
                      : ', reste d’une construction'
                    : ', se télécharge de nouveau au besoin'}
                </small>
              </span>
            </label>
          ))}
        </fieldset>
      )}
      {waste.containers.length > 0 && (
        <fieldset className="checks ways">
          <legend>Conteneurs arrêtés, hors Swarm et Compose</legend>
          {waste.containers.map((c) => (
            <label key={c.id} className="check">
              <input
                type="checkbox"
                checked={containers.has(c.id)}
                onChange={() => setContainers(flip(containers, c.id))}
              />
              <span>
                <span className="mono">{c.name}</span>
                <small className="mute">
                  {c.image}, {bytes(c.size)}. Ce qui est écrit dans le conteneur, hors volume, est perdu
                </small>
              </span>
            </label>
          ))}
        </fieldset>
      )}
      {waste.cache > 0 && (
        <label className="check">
          <input type="checkbox" checked={cache} onChange={(e) => setCache(e.target.checked)} />
          <span>
            Cache de construction, {bytes(waste.cache)}
            <small className="mute">La prochaine construction d’image sera plus lente</small>
          </span>
        </label>
      )}
      {run.identity}
    </Dialog>
  )
}
