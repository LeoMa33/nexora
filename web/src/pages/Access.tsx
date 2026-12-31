import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { createPortal } from 'react-dom'
import { ApiError, api, messageOf, type Service, unwrap, type View } from '../api/client'
import { useLive } from '../api/live'
import {
  type Door,
  doors,
  type Firewall,
  isClusterPort,
  type Local,
  localPort,
  localsOf,
  type PortRef,
  refKey,
  tunnel,
  useSSH,
} from '../lib/access'
import { ago, plural } from '../lib/format'
import { exposed, isKube, isNPM, isOwn, linkable, portsOf } from '../lib/infra'
import { Combo } from '../ui/Combo'
import { Copy, Dialog, Failure, Field, Page, Table } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'
import { DropPassage, type Passage } from './bridge'
import { ToInternet } from './guard'
import { Users } from './lists'
import { RelaunchNote } from './manage'

export function Access() {
  const view = useLive((s) => s.view)
  const [opening, setOpening] = useState(false)
  if (!view) return null
  return (
    <Page
      title="Accès"
      intro="Ce qui est joignable depuis Internet, ce que vous seul ouvrez depuis votre PC, et ce que vos services appellent dehors."
      aside={
        <button type="button" className="btn main" onClick={() => setOpening(true)}>
          Ouvrir un service sur mon PC
        </button>
      }
    >
      <Locals view={view} />
      {view.passages.length > 0 && <Passages view={view} />}
      {view.nodes.map((n) => (
        <Doors key={n.id} view={view} node={n} />
      ))}
      <ToInternet view={view} />
      {opening && <LocalDialog view={view} onClose={() => setOpening(false)} />}
    </Page>
  )
}

function Locals({ view }: { view: View }) {
  const [closing, setClosing] = useState<Local>()
  return (
    <section>
      <h2>Ouverts sur votre PC</h2>
      <Table
        rows={view.locals}
        id={(l) => String(l.port)}
        empty="Aucun. Un service ouvert ici n’est joignable que par vous, à travers SSH."
        columns={[
          {
            label: 'Service',
            width: '30%',
            cell: (l) => {
              const s = view.services.filter((x) => localsOf(view, x).includes(l))
              return s.length ? <Users services={s} /> : l.service
            },
          },
          { label: 'Port du service', width: '14%', cell: (l) => <span className="mono">{l.target}</span> },
          { label: 'Sur votre PC', width: '20%', cell: (l) => <LocalLink local={l} /> },
          { label: 'État', cell: (l) => <LocalState local={l} /> },
          {
            label: 'Actions',
            width: '110px',
            cell: (l) => (
              <button
                type="button"
                className="btn small alert"
                aria-label={`Fermer l’accès à ${l.service}`}
                onClick={() => setClosing(l)}
              >
                Fermer
              </button>
            ),
          },
        ]}
      />
      {view.nodes.map((n) => {
        const ports = view.locals.filter((l) => l.nodeId === n.id).map((l) => l.port)
        return ports.length > 0 && <Tunnel key={n.id} node={n.id} name={n.name} ports={ports} />
      })}
      {closing && <CloseLocal local={closing} onClose={() => setClosing(undefined)} />}
    </section>
  )
}

/** Les services de Docker qui ont un nom dans Kubernetes. */
function Passages({ view }: { view: View }) {
  const [closing, setClosing] = useState<Passage>()
  return (
    <section>
      <h2>Ouverts à Kubernetes</h2>
      <Table
        rows={view.passages}
        id={(p) => p.id}
        empty=""
        columns={[
          {
            label: 'Service',
            width: '30%',
            cell: (p) => {
              const s = view.services.filter((x) => x.id === p.to)
              return s.length ? <Users services={s} /> : p.service
            },
          },
          { label: 'Espace', width: '14%', cell: (p) => p.space },
          { label: 'Adresse', width: '20%', cell: (p) => <span className="mono">{`${p.name}:${p.target}`}</span> },
          { label: 'État', cell: (p) => <LocalState local={p} /> },
          {
            label: 'Actions',
            width: '110px',
            cell: (p) => (
              <button
                type="button"
                className="btn small alert"
                aria-label={`Retirer le passage ${p.id}`}
                onClick={() => setClosing(p)}
              >
                Retirer
              </button>
            ),
          },
        ]}
      />
      {closing && <DropPassage passage={closing} onClose={() => setClosing(undefined)} />}
    </section>
  )
}

const LocalLink = ({ local }: { local: Local }) => (
  <a className="mono" href={`http://localhost:${local.port}`} target="_blank" rel="noreferrer">
    localhost:{local.port}
  </a>
)

const LocalState = ({ local }: { local: Pick<Local, 'state' | 'problem'> }) =>
  local.state === 'ok' ? (
    <span className="state good">Prêt</span>
  ) : local.state === 'starting' ? (
    <span className="state idle">Démarrage</span>
  ) : (
    <span className="state bad">{local.problem || 'En panne'}</span>
  )

/** La commande à lancer sur le PC, avec l'adresse SSH retenue par ce navigateur. */
function Tunnel({ node, name, ports }: { node: string; name?: string; ports: number[] }) {
  const { by, set } = useSSH()
  const command = tunnel(ports, by[node])
  return (
    <div className="tunnel">
      <Field
        label={name ? `Votre accès SSH à ${name}` : 'Votre accès SSH'}
        placeholder="utilisateur@serveur"
        autoComplete="off"
        spellCheck={false}
        value={by[node] ?? ''}
        onChange={(e) => set(node, e.target.value)}
        onKeyDown={(e) => e.key === 'Enter' && e.preventDefault()}
        hint="Retenu par ce navigateur seulement"
      />
      <div>
        <p>Lancez cette commande sur votre PC et laissez la fenêtre ouverte :</p>
        <pre className="code">{command}</pre>
        <Copy text={command} label="Copier la commande" />
      </div>
    </div>
  )
}

/** Dans la fiche d'un service : l'ouvrir depuis son PC. */
export function LocalPart({ view, service }: { view: View; service: Service }) {
  const [opening, setOpening] = useState(false)
  const [closing, setClosing] = useState<Local>()
  const locals = localsOf(view, service)
  const node = locals[0]?.nodeId
  if (isOwn(service) || isKube(service)) return null
  return (
    <>
      <h3>Depuis votre PC</h3>
      {locals.length === 0 && <p className="mute">Vous seul y accédez, par SSH, sans l’exposer à Internet.</p>}
      {locals.map((l) => (
        <div key={l.port} className="entry">
          <span>
            <LocalLink local={l} />
            <small className="mute">
              vers le port {l.target}, <LocalState local={l} />
            </small>
          </span>
          <button type="button" className="btn small alert" onClick={() => setClosing(l)}>
            Fermer
          </button>
        </div>
      ))}
      {node && <Tunnel node={node} ports={locals.map((l) => l.port)} />}
      <button type="button" className="btn small" onClick={() => setOpening(true)}>
        {locals.length ? 'Ouvrir un autre port' : 'Ouvrir sur mon PC'}
      </button>
      {/* Hors du formulaire de la fiche, qui ne peut pas en contenir un autre. */}
      {opening &&
        createPortal(<LocalDialog view={view} service={service} onClose={() => setOpening(false)} />, document.body)}
      {closing && createPortal(<CloseLocal local={closing} onClose={() => setClosing(undefined)} />, document.body)}
    </>
  )
}

function LocalDialog({ view, service, onClose }: { view: View; service?: Service; onClose: () => void }) {
  const choices = view.services.filter((s) => linkable(s) && !isKube(s))
  const [name, setName] = useState(service?.name ?? '')
  const [target, setTarget] = useState(String(portsOf(service)[0] ?? ''))
  const [port, setPort] = useState('')
  const [private_, setPrivate] = useState(false)
  const found = service ?? choices.find((s) => s.name === name)
  const chosen = Number(target)
  const free = chosen ? localPort(view, chosen) : undefined
  const open = found ? exposed(found).filter((p) => p.target === chosen && p.protocol === 'tcp') : []
  const pull = open.length > 0 && found?.orchestrator === 'swarm' && !isNPM(found)
  const run = useSensitive({
    action: () => {
      if (!found) throw new ApiError(0, 'Choisissez un service de la liste.')
      return unwrap(
        api.POST('/api/locals', {
          body: { service: found.id, target: chosen, port: Number(port) || (free ?? 0), private: pull && private_ },
        }),
      )
    },
    onDone: onClose,
  })
  return (
    <Dialog
      title={service ? `Ouvrir ${service.name} sur mon PC` : 'Ouvrir un service sur mon PC'}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending}>
          {run.pending ? 'Ouverture' : 'Ouvrir'}
        </button>
      }
    >
      {!service && (
        <Combo
          label="Service"
          required
          value={name}
          options={choices.map((s) => s.name)}
          onChange={(v) => {
            setName(v)
            setTarget(String(portsOf(choices.find((s) => s.name === v))[0] ?? ''))
          }}
        />
      )}
      <Combo
        label="Port du service"
        inputMode="numeric"
        pattern="[0-9]+"
        required
        value={target}
        options={portsOf(found).map(String)}
        onChange={setTarget}
        hint="Celui sur lequel l’application écoute, à l’intérieur du conteneur"
      />
      <Field
        label="Port sur votre PC"
        type="number"
        min={1024}
        max={65535}
        placeholder={free ? String(free) : ''}
        value={port}
        onChange={(e) => setPort(e.target.value)}
      />
      {pull && found && (
        <>
          <label className="check">
            <input type="checkbox" checked={private_} onChange={(e) => setPrivate(e.target.checked)} />
            <span>
              Retirer aussi son port public {open.map((p) => p.published).join(', ')}
              <small className="mute">Le service n’est plus joignable depuis Internet par ce port</small>
            </span>
          </label>
          {private_ && <RelaunchNote services={[found]} />}
        </>
      )}
      {found?.orchestrator === 'compose' && open.length > 0 && (
        <p className="mute">
          Le port public {open.map((p) => p.published).join(', ')} vient de votre fichier Compose. Fermez-le dans la
          page Accès pour que le service ne soit plus joignable depuis Internet.
        </p>
      )}
      <p className="mute">Le service n’est pas relancé pour être ouvert. Rien n’est exposé à Internet.</p>
      {run.identity}
    </Dialog>
  )
}

function CloseLocal({ local, onClose }: { local: Local; onClose: () => void }) {
  const run = useSensitive({
    action: () => unwrap(api.DELETE('/api/locals/{port}', { params: { path: { port: local.port } } })),
    onDone: onClose,
  })
  return (
    <Dialog
      title={`Fermer l’accès à ${local.service}`}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn danger" disabled={run.pending}>
          {run.pending ? 'Fermeture' : 'Fermer'}
        </button>
      }
    >
      <p>Le service n’est plus joignable sur localhost:{local.port}. Il continue de tourner sans relance.</p>
      {run.identity}
    </Dialog>
  )
}

type Turn = { kind: 'on' | 'off' } | { kind: 'close' | 'open'; door: Door }
type Node = View['nodes'][number]

const wallKey = (node: string) => ['firewall', node]

function Doors({ view, node }: { view: View; node: Node }) {
  const [turn, setTurn] = useState<Turn>()
  const queries = useQueryClient()
  const state = useQuery({
    queryKey: wallKey(node.id),
    queryFn: () => unwrap(api.GET('/api/nodes/{node}/firewall', { params: { path: { node: node.id } } })),
    refetchInterval: 15_000,
  })
  const wall = state.data
  const rows = doors(view, node.id, wall)
  const several = view.nodes.length > 1
  const locked = (d: Door) =>
    d.ssh ? 'Protégé : votre accès au serveur' : several && isClusterPort(d) ? 'Relie vos serveurs' : ''
  return (
    <section>
      <div className="heading">
        <h2>{several ? `Ouverts sur Internet, ${node.name}` : 'Ouverts sur Internet'}</h2>
        {wall && (
          <button
            type="button"
            className={wall.active ? 'btn small' : 'btn small main'}
            onClick={() => setTurn({ kind: wall.active ? 'off' : 'on' })}
          >
            {wall.active ? 'Désactiver le pare-feu' : 'Activer le pare-feu'}
          </button>
        )}
      </div>
      <Failure>{state.isError && messageOf(state.error)}</Failure>
      <Failure>{wall?.problem}</Failure>
      {wall?.undone && (
        <p className="failure soft">
          Le dernier changement a été annulé {ago(wall.undone)} : votre navigateur ne joignait plus Nexora.
        </p>
      )}
      {wall && !wall.active && (
        <p className="mute">
          Activez le pare-feu pour fermer un port d’ici et voir aussi les programmes installés hors de Docker.
        </p>
      )}
      <Table
        rows={rows}
        id={refKey}
        empty="Aucun port ouvert."
        columns={[
          {
            label: 'Port',
            width: '16%',
            cell: (d) => (
              <span className="mono">
                {d.port}
                {d.protocol === 'udp' && ' UDP'}
              </span>
            ),
          },
          {
            label: 'Utilisé par',
            cell: (d) =>
              d.services.length ? <Users services={d.services} /> : d.program || <span className="mute">rien</span>,
          },
          {
            label: 'Depuis Internet',
            width: '28%',
            cell: (d) =>
              d.closed ? (
                <span className="state idle">Fermé</span>
              ) : (
                <>
                  <span className="state warn">Ouvert</span>
                  {locked(d) && <small className="mute">{locked(d)}</small>}
                </>
              ),
          },
          {
            label: 'Actions',
            width: '110px',
            cell: (d) =>
              wall?.active &&
              !locked(d) && (
                <button
                  type="button"
                  className={d.closed ? 'btn small' : 'btn small alert'}
                  aria-label={`${d.closed ? 'Ouvrir' : 'Fermer'} le port ${d.port}`}
                  onClick={() => setTurn({ kind: d.closed ? 'open' : 'close', door: d })}
                >
                  {d.closed ? 'Ouvrir' : 'Fermer'}
                </button>
              ),
          },
        ]}
      />
      <p className="mute">
        Un pare-feu réglé chez votre hébergeur n’est pas visible ici : un port marqué ouvert peut y être déjà bloqué.
      </p>
      {turn && wall && (
        <TurnDialog
          turn={turn}
          wall={wall}
          node={node}
          onClose={() => {
            setTurn(undefined)
            queries.invalidateQueries({ queryKey: wallKey(node.id) })
          }}
        />
      )}
    </section>
  )
}

const pause = (ms: number) => new Promise((done) => setTimeout(done, ms))

/** Applique des règles, puis prouve que ce navigateur joint encore Nexora. Sans cette preuve, le serveur les annule. */
async function apply(node: string, closed: PortRef[]) {
  const send = (action: 'set' | 'keep') =>
    unwrap(
      api.POST('/api/nodes/{node}/firewall/{action}', {
        params: { path: { node, action } },
        body: { closed },
        signal: AbortSignal.timeout(8000),
      }),
    )
  // Fermer un port peut couper la connexion en cours : seule la confirmation tranche.
  await send('set').catch((e) => {
    if (e instanceof ApiError && e.status >= 400) throw e
  })
  for (let n = 0; ; n++) {
    try {
      return await send('keep')
    } catch (e) {
      // Un refus est une réponse : Nexora est joignable, inutile d'insister.
      if (n === 2 || (e instanceof ApiError && e.status >= 400))
        throw new ApiError(
          0,
          'Le changement coupait votre accès à Nexora, ou n’a pas pu être confirmé. Les règles d’avant reviennent seules en moins d’une minute.',
        )
      await pause(2000)
    }
  }
}

const TITLES = {
  on: 'Activer le pare-feu',
  off: 'Désactiver le pare-feu',
  close: 'Fermer le port',
  open: 'Ouvrir le port',
}

function TurnDialog({ turn, wall, node, onClose }: { turn: Turn; wall: Firewall; node: Node; onClose: () => void }) {
  const door = 'door' in turn ? turn.door : undefined
  const others = wall.closed.filter((p) => !door || refKey(p) !== refKey(door))
  const run = useSensitive({
    action: () =>
      turn.kind === 'on' || turn.kind === 'off'
        ? unwrap(
            api.POST('/api/nodes/{node}/firewall/{action}', {
              params: { path: { node: node.id, action: turn.kind } },
              body: { closed: [] },
            }),
          )
        : apply(
            node.id,
            turn.kind === 'close' && door ? [...others, { port: door.port, protocol: door.protocol }] : others,
          ),
    onDone: onClose,
  })
  const title = `${TITLES[turn.kind]}${door ? ` ${door.port}` : ''}`
  const web = door?.services.some(isNPM) && (door.port === 80 || door.port === 443)
  return (
    <Dialog
      title={title}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className={turn.kind === 'close' ? 'btn danger' : 'btn main'} disabled={run.pending}>
          {run.pending ? 'En cours' : TITLES[turn.kind].split(' ')[0]}
        </button>
      }
    >
      {turn.kind === 'on' && (
        <>
          <p>
            Nexora lance sur {node.name} un petit programme séparé, qui voit les ports ouverts et peut les fermer. Rien
            ne se ferme tant que vous ne le demandez pas.
          </p>
          <ul className="plain">
            <li>Le port de SSH ne peut jamais être fermé.</li>
            <li>Un changement qui vous couperait de Nexora s’annule seul en 30 secondes.</li>
            <li>Vos règles existantes, celles de Docker ou d’ufw, ne sont pas touchées.</li>
          </ul>
        </>
      )}
      {turn.kind === 'off' && (
        <p>
          {wall.closed.length > 0
            ? `${plural(wall.closed.length, 'port')} fermé${wall.closed.length > 1 ? 's' : ''} par Nexora redevien${wall.closed.length > 1 ? 'nent' : 't'} joignable${wall.closed.length > 1 ? 's' : ''} depuis Internet. Vos choix reviendront si vous le réactivez.`
            : 'Aucun port n’est fermé par Nexora. Rien ne change pour vos services.'}
        </p>
      )}
      {turn.kind === 'close' && door && (
        <>
          {web && (
            <div className="note">
              <p>
                <b>Vos domaines passent par ce port.</b> Ils ne répondront plus
                {door.port === 80 && ', et leurs certificats pourraient ne plus se renouveler'}.
              </p>
            </div>
          )}
          <p>
            {door.services.length
              ? `${door.services.map((s) => s.name).join(', ')} ne sera plus joignable par ce port depuis Internet, sans relance.`
              : 'Ce port ne répondra plus depuis Internet.'}{' '}
            Vos services continuent de se parler entre eux, et le port reste joignable sur le serveur lui-même.
          </p>
        </>
      )}
      {turn.kind === 'open' && <p>Le port {door?.port} redevient joignable par tout Internet.</p>}
      {run.identity}
    </Dialog>
  )
}
