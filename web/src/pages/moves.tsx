import { useQuery } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useState } from 'react'
import { api, messageOf, type Service, unwrap, type View } from '../api/client'
import type { components } from '../api/schema'
import { bytes, plural } from '../lib/format'
import { movingOf, placeOf, sitesOf, stepOf, trialCommand, volumeName } from '../lib/moves'
import { Copy, Dialog, Failure, Field } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'
import { kubeName } from './bridge'

type Move = View['moves'][number]
type Plan = components['schemas']['MovePlan']
export type Arrival = 'swarm' | 'kubernetes'
type Action = 'switch' | 'return' | 'drop' | 'finish'

const step = (id: string, action: Action, data = false, volumes: string[] = []) =>
  unwrap(api.POST('/api/moves/{id}/{action}', { params: { path: { id, action } }, body: { data, volumes } }))

/** L'aperçu, puis la copie. Les originaux tournent toujours pendant ce temps. */
export function MoveDialog({ services: all, to, onClose }: { services: Service[]; to: Arrival; onClose: () => void }) {
  // Une tâche Compose déjà finie tournerait en boucle dans Kubernetes.
  const left =
    to === 'kubernetes' && all.length > 1 ? all.filter((s) => s.orchestrator === 'compose' && !s.running) : []
  const services = all.filter((s) => !left.includes(s))
  const raise = to === 'swarm'
  const from = placeOf(services[0]?.orchestrator ?? '')
  const first = services[0]?.stack || services[0]?.shortName || ''
  const [space, setSpace] = useState(raise ? first : kubeName(first))
  const [asked, setAsked] = useState(space)
  const [idle, setIdle] = useState<Record<string, boolean>>({})
  const ids = services.map((s) => s.id)
  const plan = useQuery({
    queryKey: ['move-plan', to, asked, ...ids],
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    queryFn: () => unwrap(api.POST('/api/moves/plan', { body: { to, services: ids, space: asked, try: [] } })),
  })
  const p = plan.data
  // Ce que personne n'appelle agit de lui-même : deux copies agiraient deux fois.
  const waits = (x: Plan['services'][number]) => idle[x.id] ?? x.doubles
  const run = useSensitive({
    action: async () => {
      if (!p) return
      const wanted = p.services.filter((x) => !waits(x)).map((x) => x.id)
      await unwrap(api.POST('/api/moves', { body: { to, services: ids, space: asked, try: wanted, print: p.print } }))
    },
    onDone: onClose,
  })
  const ready = p && p.refused.length === 0 && space === asked
  return (
    <Dialog
      title={`Passer ${services.length > 1 ? services[0]?.stack : services[0]?.name} à ${placeOf(to)}`}
      onClose={onClose}
      onSubmit={() => (space === asked ? run.submit() : setAsked(space))}
      actions={
        <button type="submit" className="btn main" disabled={run.pending || (space === asked && !ready)}>
          {run.pending ? 'Départ' : space !== asked ? 'Revoir l’aperçu' : raise ? 'Passer à Swarm' : 'Créer la copie'}
        </button>
      }
    >
      {raise ? (
        <p>
          Nexora prépare tout dans Swarm, arrête les conteneurs de Compose, puis démarre Swarm sur les mêmes volumes.{' '}
          <b>Ces services sont coupés pendant ce temps</b>, en général moins d’une minute. Si l’un d’eux ne démarre pas,
          Compose reprend.
        </p>
      ) : (
        <p>
          Nexora crée une copie dans Kubernetes et vous l’essayez. {from} continue de servir vos visiteurs, rien ne
          bascule sans vous.
        </p>
      )}
      <Field
        label={raise ? 'Nom de la stack dans Swarm' : 'Espace de noms dans Kubernetes'}
        required
        maxLength={63}
        pattern={raise ? '[a-zA-Z0-9][a-zA-Z0-9_.\\-]*' : '[a-z]([a-z0-9\\-]*[a-z0-9])?'}
        title={
          raise
            ? 'Lettres sans accent, chiffres et tirets'
            : 'Minuscules, chiffres et tirets, en commençant par une lettre'
        }
        value={space}
        onChange={(e) => setSpace(e.target.value)}
        onBlur={() => space && setAsked(space)}
      />
      {left.length > 0 && (
        <p className="note">
          À l’arrêt, donc {left.length > 1 ? 'laissés' : 'laissé'} dans Compose : {left.map((s) => s.name).join(', ')}.
        </p>
      )}
      {plan.isFetching && <p>{raise ? 'Lecture des services.' : 'Lecture des services et mesure des volumes.'}</p>}
      <Failure>{plan.isError && messageOf(plan.error)}</Failure>
      {p?.refused.map((r) => (
        <Failure key={r}>{r}</Failure>
      ))}
      {p?.loose.map((x) => (
        <p key={x} className="note">
          {x}
        </p>
      ))}
      {p && raise && <RaisePreview plan={p} />}
      {p && !raise && <Preview plan={p} waits={waits} setIdle={(id, v) => setIdle((x) => ({ ...x, [id]: v }))} />}
      {run.identity}
    </Dialog>
  )
}

/** Compose vers Swarm : rien n'est copié, il faut dire ce qui change et ce qui reste. */
function RaisePreview({ plan: p }: { plan: Plan }) {
  const notes = p.services.flatMap((x) => x.notes.map((n) => ({ key: x.id + n, name: x.name, text: n })))
  return (
    <>
      <section>
        <h3>Services</h3>
        {p.services.map((x) => (
          <p key={x.id} className="row">
            <span>{x.to}</span>
            <span className="mute">
              {[
                x.replicas > 0 ? plural(x.replicas, 'réplique') : 'à l’arrêt',
                ...x.ports.map((d) => `port ${d.published}`),
              ].join(', ')}
            </span>
          </p>
        ))}
      </section>
      {p.volumes.length > 0 && (
        <section>
          <h3>Données gardées en place</h3>
          <p className="mono">{p.volumes.map((v) => volumeName(v.from)).join(', ')}</p>
          <p className="mute">
            Rien n’est copié. Swarm lit et écrit dans les mêmes volumes, et Compose les retrouve si vous revenez.
          </p>
        </section>
      )}
      {p.networks.length > 0 && (
        <section>
          <h3>Réseaux créés</h3>
          <p className="mono">{p.networks.join(', ')}</p>
          <p className="mute">
            Swarm ne peut pas entrer dans un réseau de Compose. Ceux-ci les remplacent, avec les mêmes noms de services.
            {p.joined.length > 0 &&
              ` ${p.joined.join(', ')} ${p.joined.length > 1 ? 'y entrent aussi, pour que tous continuent' : 'y entre aussi, pour qu’il continue'} de se joindre.`}
          </p>
        </section>
      )}
      {p.sites > 0 && (
        <p className="mute">
          Nexora demandera {p.sites > 1 ? `les ${p.sites} pages concernées` : 'la page concernée'} à NPM avant et après.
          Si une page est perdue, Compose reprend.
        </p>
      )}
      <Notes list={notes} />
    </>
  )
}

function Notes({ list }: { list: { key: string; name: string; text: string }[] }) {
  if (!list.length) return null
  return (
    <section>
      <h3>À savoir</h3>
      {list.map((n) => (
        <p key={n.key} className="mute">
          <b>{n.name}</b> : {n.text}
        </p>
      ))}
    </section>
  )
}

function Preview({
  plan: p,
  waits,
  setIdle,
}: {
  plan: Plan
  waits: (x: Plan['services'][number]) => boolean
  setIdle: (id: string, value: boolean) => void
}) {
  const notes = p.services.flatMap((x) => x.notes.map((n) => ({ key: x.id + n, name: x.name, text: n })))
  const size = p.volumes.reduce((n, v) => n + v.bytes, 0)
  return (
    <>
      <fieldset className="checks ways whole">
        <legend>À lancer pendant l’essai</legend>
        {p.services.map((x) => (
          <label key={x.id} className="check">
            <input type="checkbox" checked={!waits(x)} onChange={(e) => setIdle(x.id, !e.target.checked)} />
            <span>
              {x.name}
              <small className="mute">
                {x.doubles
                  ? 'Rien ne l’appelle : il agit sans doute seul, comme un robot. Lancé des deux côtés, il répondrait en double'
                  : `Deviendra ${x.to}, ${plural(x.replicas, 'réplique')}`}
              </small>
            </span>
          </label>
        ))}
      </fieldset>
      {p.volumes.length > 0 && (
        <section>
          <h3>Données copiées, {bytes(size)}</h3>
          {p.volumes.map((v) => (
            <p key={v.from} className="row">
              <span className="mono">{volumeName(v.from)}</span>
              <span className="mute">{bytes(v.bytes)}</span>
            </p>
          ))}
          <p className="mute">
            Les originaux ne sont pas touchés. À la bascule, seules les différences sont recopiées.
          </p>
        </section>
      )}
      {(p.secrets.length > 0 || p.configs.length > 0) && (
        <section>
          <h3>Secrets et fichiers repris</h3>
          <p className="mono">{[...p.secrets, ...p.configs].join(', ')}</p>
        </section>
      )}
      {p.domains.length > 0 && (
        <section>
          <h3>Domaines que NPM enverra vers Kubernetes à la bascule</h3>
          <p>{p.domains.join(', ')}</p>
        </section>
      )}
      {p.passages.length > 0 && (
        <section>
          <h3>Services qui restent sur Docker</h3>
          {p.passages.map((c) => (
            <p key={c.from + c.host + c.port} className="mute">
              {c.from} continuera de joindre {c.to}, par un passage nommé{' '}
              <span className="mono">{`${c.host}:${c.port}`}</span>.
            </p>
          ))}
        </section>
      )}
      {p.turns.length > 0 && (
        <section>
          <h3>Adresses corrigées dans la copie de NPM</h3>
          {p.turns.map((t) => (
            <p key={t.proxy + t.host + t.port} className="mute">
              {t.name} : <span className="mono">{`${t.host}:${t.port}`}</span> devient{' '}
              <span className="mono">{`${t.to}:${t.toPort}`}</span>
            </p>
          ))}
          <p className="mute">
            Certificats, listes d’accès et réglages sont repris tels quels. L’original n’est pas modifié.
            {p.sites > 0 &&
              ` Nexora demandera ${p.sites > 1 ? `chacune des ${p.sites} pages publiées` : 'la page publiée'} à NPM, puis à sa copie, et comparera les réponses.`}
          </p>
        </section>
      )}
      {p.left.map((c) => (
        <p key={c.from + c.to + c.port} className="note">
          {c.from} reste sur Docker et appelle {c.to}. Après la bascule, donnez-lui la nouvelle adresse, ou déplacez-le
          avec.
        </p>
      ))}
      {p.closed.length > 0 && (
        <p className="note">
          Avant la bascule, autorisez Kubernetes à ouvrir des ports publics : {p.closed.join(', ')}. Le réglage est dans{' '}
          <Link to="/orchestrateurs">Orchestrateurs</Link>, bouton « Ports publics ». L’essai n’en a pas besoin.
        </p>
      )}
      <Notes list={notes} />
    </>
  )
}

/** Les passages en cours, avec ce qu'il reste à décider. */
export function Moves({ view }: { view: View }) {
  const [open, setOpen] = useState<{ id: string; action: Action }>()
  const chosen = view.moves.find((m) => m.id === open?.id)
  return (
    <>
      {view.moves.map((m) => (
        <MoveCard key={m.id} move={m} view={view} onAsk={(action) => setOpen({ id: m.id, action })} />
      ))}
      {open && chosen && <StepDialog move={chosen} action={open.action} onClose={() => setOpen(undefined)} />}
    </>
  )
}

function MoveCard({ move: m, view, onAsk }: { move: Move; view: View; onAsk: (a: Action) => void }) {
  const now = stepOf(m)
  const raise = m.target === 'swarm'
  const command = m.state === 'trial' ? trialCommand(view, m) : ''
  const button = (action: Action, label: string, tone = '') => (
    <button type="button" className={`btn small ${tone}`} disabled={m.busy} onClick={() => onAsk(action)}>
      {label}
    </button>
  )
  return (
    <section className="move">
      <header>
        <h2>
          Passage de {m.space} vers {placeOf(m.target)}
        </h2>
        <span className={`state ${m.problem ? 'bad' : now.tone}`}>{now.label}</span>
      </header>
      {m.busy ? (
        <div role="status">
          <p>{m.step || 'En cours'}</p>
          <progress max={100} value={m.percent > 0 ? m.percent : undefined} aria-label={m.step || 'En cours'} />
        </div>
      ) : (
        <p>{now.text}</p>
      )}
      <Failure>{m.problem}</Failure>
      <p className="mute">
        {m.services
          .map((x) => ((raise || m.state === 'trial') && !x.try ? `${x.name} (à l’arrêt)` : x.name))
          .join(', ')}
      </p>
      {!m.busy && !raise && ['trial', 'live'].includes(m.state) && <Sites move={m} />}
      {command && !m.busy && (
        <>
          <div className="row">
            <span className="mono">{command}</span>
            <Copy text={command} label="Copier" />
          </div>
          <p className="mute">
            Lancez cette commande sur votre PC, puis ouvrez <span className="mono">http://localhost</span> suivi du
            premier numéro de port. Rien n’est ouvert à Internet.
          </p>
        </>
      )}
      <div className="acts">
        {m.state === 'trial' && button('switch', 'Basculer', 'main')}
        {m.state === 'live' && button('finish', 'Terminer', 'main')}
        {(m.state === 'live' || m.state === 'switching') && button('return', `Revenir à ${placeOf(m.source)}`)}
        {(m.state === 'trial' || m.state === 'copying') && button('drop', 'Retirer la copie', 'alert')}
        {m.state === 'ending' && !m.busy && (
          <button type="button" className="btn small" onClick={() => step(m.id, 'drop').catch(() => {})}>
            Fermer
          </button>
        )}
      </div>
    </section>
  )
}

function Sites({ move }: { move: Move }) {
  const { live, lost, dead } = sitesOf(move)
  if (!live && !dead.length) return null
  const name = (s: Move['sites'][number]) => s.name + s.path
  return (
    <>
      {lost.length > 0 ? (
        <Failure>
          {`${plural(lost.length, 'site')} sur ${live} ne ${lost.length > 1 ? 'répondent' : 'répond'} pas par la copie de NPM : ${lost.map(name).join(', ')}. Corrigez avant de basculer.`}
        </Failure>
      ) : (
        live > 0 && (
          <p>
            {live > 1
              ? `Les ${live} sites en marche répondent aussi par la copie de NPM.`
              : 'Le site en marche répond aussi par la copie de NPM.'}
          </p>
        )
      )}
      {dead.length > 0 && <p className="mute">Déjà sans réponse avant ce transfert : {dead.map(name).join(', ')}.</p>}
    </>
  )
}

function StepDialog({ move: m, action, onClose }: { move: Move; action: Action; onClose: () => void }) {
  const [data, setData] = useState(true)
  const [volumes, setVolumes] = useState<string[]>([])
  // Après une bascule ratée, Kubernetes n'a rien écrit à ramener.
  const served = m.state === 'live'
  const [from, to] = [placeOf(m.source), placeOf(m.target)]
  const raise = m.target === 'swarm'
  const run = useSensitive({
    action: () =>
      step(
        m.id,
        action,
        action === 'return' && !raise && data && served && m.volumes.length > 0,
        action === 'finish' ? volumes : [],
      ),
    onDone: onClose,
  })
  const names = m.services.map((x) => x.name).join(', ')
  const proxy = m.services.some(
    (x) => m.turns.some((t) => t.proxy === x.from) || m.sites.some((s) => s.proxy === x.from),
  )
  const { lost } = sitesOf(m)
  const old = raise ? [] : m.volumes.filter((v) => !v.folder)
  const titles = {
    switch: ['Basculer vers Kubernetes', 'Basculer'],
    return: [`Revenir à ${from}`, 'Revenir'],
    drop: ['Retirer la copie', 'Retirer'],
    finish: ['Terminer le passage', 'Supprimer les originaux'],
  }[action]
  return (
    <Dialog
      title={titles[0] ?? ''}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button
          type="submit"
          className={`btn ${action === 'drop' || action === 'finish' ? 'danger' : 'main'}`}
          disabled={run.pending}
        >
          {run.pending ? 'En cours' : titles[1]}
        </button>
      }
    >
      {action === 'switch' && (
        <>
          <p>
            Ces services seront coupés le temps de recopier les dernières données et de démarrer dans Kubernetes :{' '}
            <b>{names}</b>.
          </p>
          {proxy && (
            <p className="note">
              <b>Tous les sites servis par NPM seront coupés pendant ce temps</b>, Nexora compris si vous l’ouvrez par
              un domaine. Comptez en général moins d’une minute. Les ports publics passent à Kubernetes une fois chaque
              site contrôlé.
            </p>
          )}
          {lost.length > 0 && (
            <Failure>
              {`${lost.map((s) => s.name + s.path).join(', ')} ne ${lost.length > 1 ? 'répondent' : 'répond'} pas par la copie. La bascule se fera quand même pour ${lost.length > 1 ? 'eux' : 'lui'}.`}
            </Failure>
          )}
          <p>
            Si l’un d’eux ne répond pas, Nexora relance {from} et remet les domaines comme avant. Les originaux sont
            gardés à l’arrêt jusqu’à ce que vous terminiez.
          </p>
          {m.volumes.length > 0 && (
            <p className="note">
              Ce que vous avez écrit dans la copie pendant l’essai est remplacé par les vraies données.
            </p>
          )}
        </>
      )}
      {action === 'return' && (
        <>
          <p>
            {to} s’arrête, puis {from} relance <b>{names}</b>
            {raise ? ' avec les données telles qu’elles sont maintenant' : ' et NPM retrouve ses anciennes cibles'}. Le
            service est coupé pendant ce temps.
          </p>
          {served && !raise && m.volumes.length > 0 && (
            <fieldset className="checks ways whole">
              <legend>Données écrites depuis la bascule</legend>
              <label className="check">
                <input type="radio" name="data" checked={data} onChange={() => setData(true)} />
                <span>
                  Les ramener dans {from}
                  <small className="mute">Elles remplacent celles d’avant la bascule</small>
                </span>
              </label>
              <label className="check">
                <input type="radio" name="data" checked={!data} onChange={() => setData(false)} />
                <span>
                  Reprendre les données d’avant la bascule
                  <small className="mute">Ce qui a été écrit depuis reste dans la copie, puis part avec elle</small>
                </span>
              </label>
            </fieldset>
          )}
        </>
      )}
      {action === 'drop' && (
        <p>
          Les services, volumes et secrets créés par ce passage dans l’espace {m.space} sont supprimés. {from} n’est pas
          touché.
        </p>
      )}
      {action === 'finish' && (
        <>
          <p>
            Les services <b>{names}</b> sont supprimés de {from}. Vous ne pourrez plus revenir en arrière d’un clic.
            {raise && ' Leurs volumes servent à Swarm : ils restent.'}
          </p>
          {old.length > 0 && (
            <fieldset className="checks whole">
              <legend>Supprimer aussi les anciens volumes</legend>
              {old.map((v) => (
                <label key={v.from} className="check">
                  <input
                    type="checkbox"
                    checked={volumes.includes(v.from)}
                    onChange={(e) =>
                      setVolumes((x) => (e.target.checked ? [...x, v.from] : x.filter((n) => n !== v.from)))
                    }
                  />
                  <span className="mono">{volumeName(v.from)}</span>
                </label>
              ))}
            </fieldset>
          )}
        </>
      )}
      {run.identity}
    </Dialog>
  )
}

/** Dit pourquoi le passage à Kubernetes n'est pas proposé, et où aller. */
export function NoCluster({ view, what }: { view: View; what: string }) {
  if (view.joined) return null
  const linked = view.orchestrators.some((o) => o.kind === 'kubernetes')
  return (
    <p className="mute">
      {linked ? (
        `Pour passer ${what} à Kubernetes, le cluster doit tourner sur ce même serveur. Le vôtre est ailleurs ou en réunit plusieurs.`
      ) : (
        <>
          Pour passer {what} à Kubernetes, installez-le d’abord depuis <Link to="/orchestrateurs">Orchestrateurs</Link>.
        </>
      )}
    </p>
  )
}

/** Vers où ce service ou cette stack peut passer. */
export function MoveButtons({
  view,
  services,
  onAsk,
}: {
  view: View
  services: Service[]
  onAsk: (to: Arrival) => void
}) {
  const kind = services[0]?.orchestrator
  if (kind === 'kubernetes' || services.some((x) => movingOf(view, x))) return null
  return (
    <>
      {kind === 'compose' && (
        <button type="button" className="btn small" onClick={() => onAsk('swarm')}>
          Passer à Swarm
        </button>
      )}
      {view.joined && (
        <button type="button" className="btn small" onClick={() => onAsk('kubernetes')}>
          Passer à Kubernetes
        </button>
      )}
    </>
  )
}
