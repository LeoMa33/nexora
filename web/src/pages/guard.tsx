import { useState } from 'react'
import { createPortal } from 'react-dom'
import { api, type LinkUsage, type Service, unwrap, type View } from '../api/client'
import { useLive } from '../api/live'
import { plural } from '../lib/format'
import {
  type Call,
  callersNow,
  callerText,
  callsOf,
  covers,
  kubePorts,
  letIn,
  type Outlet,
  outletText,
  readOutlet,
  readPorts,
} from '../lib/guard'
import { isKube, isNPM, isOwn } from '../lib/infra'
import { Dialog, Failure, Field, Table } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'
import { Users } from './lists'

/** Une version à l'essai suit le service qu'elle remplacera. */
export const settable = (s: Service) =>
  !isOwn(s) && !s.trial && !(isKube(s) && ['pod', 'replicated-job'].includes(s.mode))

export function guardSummary(s: Service): string {
  const out = !s.internet.cut
    ? 'Internet autorisé'
    : s.internet.allow.length
      ? `Internet limité à ${plural(s.internet.allow.length, 'adresse')}`
      : 'Internet coupé'
  return s.callers?.only ? `${out}, appelants choisis` : out
}

export function InternetState({ service: s }: { service: Service }) {
  if (!s.internet.cut) return <span className="state good">Autorisé</span>
  return (
    <>
      <span className={s.internet.problem ? 'state warn' : 'state idle'}>
        {s.internet.allow.length ? `Limité à ${plural(s.internet.allow.length, 'adresse')}` : 'Coupé'}
      </span>
      {s.internet.problem && <small className="warn wrap">{s.internet.problem}</small>}
    </>
  )
}

function CallLines({ service: s, calls }: { service: Service; calls: Call[] }) {
  return calls.map((c) => {
    const passes = !s.internet.cut || covers(s.internet.allow, c)
    return (
      <p key={outletText(c)} className="row">
        <span className="mono">{outletText(c)}</span>
        <span className={passes ? 'mute' : 'warn'}>
          {passes ? (c.seen ? 'en cours' : 'dans une variable') : 'refusé'}
        </span>
      </p>
    )
  })
}

/** La rubrique de la fiche : ce que le service joint dehors, et qui le joint. */
export function GuardPart({ service: s, view }: { service: Service; view: View }) {
  const live = useLive((l) => l.traffic)
  const [dialog, setDialog] = useState<'internet' | 'callers'>()
  const calls = callsOf(s, live)
  const extra = s.internet.allow.filter((a) => !calls.some((c) => covers([a], c)))
  return (
    <>
      <h3>Vers Internet</h3>
      <div className="entry">
        <span>
          <InternetState service={s} />
        </span>
        {settable(s) && (
          <button type="button" className="btn small" onClick={() => setDialog('internet')}>
            Régler
          </button>
        )}
      </div>
      <CallLines service={s} calls={calls} />
      {s.internet.cut &&
        extra.map((a) => (
          <p key={outletText(a)} className="row">
            <span className="mono">{outletText(a)}</span>
            <span className="mute">permise</span>
          </p>
        ))}
      {calls.length === 0 && <p className="mute">Aucun appel vers Internet repéré.</p>}
      {isKube(s) && s.callers && (
        <>
          <h3>Qui peut l’appeler</h3>
          <div className="entry">
            <span>
              {s.callers.only
                ? s.callers.list.map(callerText).join(', ') || 'Personne'
                : 'Tous les services, sur tous ses ports'}
              {s.callers.problem && <small className="warn wrap">{s.callers.problem}</small>}
            </span>
            {settable(s) && (
              <button
                type="button"
                className="btn small"
                aria-label="Choisir qui peut l’appeler"
                onClick={() => setDialog('callers')}
              >
                Régler
              </button>
            )}
          </div>
        </>
      )}
      {!isKube(s) && (
        <p className="mute">Dans Docker, ce sont les réseaux qui décident quels services se joignent entre eux.</p>
      )}
      {dialog === 'internet' &&
        createPortal(<InternetDialog service={s} view={view} onClose={() => setDialog(undefined)} />, document.body)}
      {dialog === 'callers' &&
        createPortal(<CallersDialog service={s} view={view} onClose={() => setDialog(undefined)} />, document.body)}
    </>
  )
}

type Way = 'all' | 'some' | 'none'

export function InternetDialog({ service: s, view, onClose }: { service: Service; view: View; onClose: () => void }) {
  // Figées à l'ouverture : une case ne doit pas apparaître sous la souris.
  const [calls] = useState(() => callsOf(s, useLive.getState().traffic))
  const [way, setWay] = useState<Way>(!s.internet.cut ? 'all' : s.internet.allow.length ? 'some' : 'none')
  const [list, setList] = useState<Outlet[]>(
    s.internet.cut && s.internet.allow.length ? s.internet.allow : calls.map(({ host, port }) => ({ host, port })),
  )
  const [added, setAdded] = useState<Outlet[]>([])
  const [text, setText] = useState('')
  const [wrong, setWrong] = useState(false)
  const same = (a: Outlet, b: Outlet) => a.host === b.host && a.port === b.port
  const shown = [...calls, ...s.internet.allow, ...added].filter((o, i, all) => all.findIndex((x) => same(x, o)) === i)
  const allow = way === 'some' ? list : []
  const run = useSensitive({
    action: () =>
      unwrap(
        api.POST('/api/services/{id}/internet', {
          params: { path: { id: s.id } },
          body: { cut: way !== 'all', allow },
        }),
      ),
    onDone: onClose,
  })
  const add = () => {
    const o = readOutlet(text)
    setWrong(!o)
    if (!o) return
    setAdded((a) => [...a, o])
    setList((l) => (l.some((x) => same(x, o)) ? l : [...l, { host: o.host, port: o.port }]))
    setText('')
  }
  const waiting = way === 'some' && text.trim() !== ''
  return (
    <Dialog
      title={`Accès à Internet de ${s.shortName}`}
      onClose={onClose}
      onSubmit={() => (waiting ? add() : run.submit())}
      actions={
        <button
          type="submit"
          className={way === 'all' ? 'btn main' : 'btn danger'}
          disabled={run.pending || (way === 'some' && list.length === 0 && !waiting)}
        >
          {run.pending
            ? 'Application'
            : waiting
              ? 'Ajouter l’adresse'
              : { all: 'Autoriser Internet', some: 'Limiter Internet', none: 'Couper Internet' }[way]}
        </button>
      }
    >
      <fieldset className="checks whole ways">
        <legend>Ce service peut appeler</legend>
        {(
          [
            ['all', 'Tout Internet', 'Le fonctionnement habituel'],
            ['some', 'Seulement certaines adresses', 'Les autres sont refusées tout de suite'],
            ['none', 'Rien sur Internet', 'Il garde ses liens avec vos autres services'],
          ] as const
        ).map(([id, label, note]) => (
          <label key={id} className="check">
            <input type="radio" name="way" checked={way === id} onChange={() => setWay(id)} />
            <span>
              {label}
              <small className="mute">{note}</small>
            </span>
          </label>
        ))}
      </fieldset>
      {way === 'some' && (
        <>
          {shown.length > 0 && (
            <fieldset className="checks">
              <legend>Adresses permises</legend>
              {shown.map((o) => (
                <label key={outletText(o)} className="check">
                  <input
                    type="checkbox"
                    checked={list.some((x) => same(x, o))}
                    onChange={(e) =>
                      setList((l) =>
                        e.target.checked ? [...l, { host: o.host, port: o.port }] : l.filter((x) => !same(x, o)),
                      )
                    }
                  />
                  <span className="mono">{outletText(o)}</span>
                </label>
              ))}
            </fieldset>
          )}
          <div className="couple">
            <Field
              label="Ajouter une adresse"
              placeholder="api.exemple.com:443"
              hint="Sans port, tous ses ports sont permis."
              value={text}
              onChange={(e) => {
                setText(e.target.value)
                setWrong(false)
              }}
            />
          </div>
          <Failure>
            {wrong && 'Écrivez un nom comme api.exemple.com ou une adresse IP, avec son port si besoin.'}
          </Failure>
        </>
      )}
      {way !== 'all' && (
        <div className="note calm">
          <p>
            La règle s’applique tout de suite, sans relancer le service. Ses visiteurs et vos autres services ne sont
            pas touchés.{' '}
            {isKube(s)
              ? 'Une connexion déjà ouverte vers Internet peut continuer jusqu’à sa fin.'
              : 'Une connexion déjà ouverte vers Internet est coupée aussi.'}
          </p>
          {way === 'some' && (
            <p>
              Nexora suit les adresses de ces noms toutes les 30 secondes. Un très gros site, qui en change sans cesse,
              peut refuser un appel de temps en temps.
            </p>
          )}
          {!isKube(s) && (
            <p>
              Le pare-feu de Nexora est lancé s’il ne l’est pas encore. Les ports que vous y aviez fermés se referment.
            </p>
          )}
        </div>
      )}
      {way !== 'all' && isNPM(s) && (
        <p className="failure soft">
          NPM a besoin d’Internet pour renouveler vos certificats. Sans lui, ils expirent et vos sites affichent une
          alerte.
        </p>
      )}
      {way !== 'all' && view.nodes.length > 1 && !isKube(s) && (
        <p className="mute">La règle est posée sur chacun de vos serveurs.</p>
      )}
      {run.identity}
    </Dialog>
  )
}

export function CallersDialog({ service: s, view, onClose }: { service: Service; view: View; onClose: () => void }) {
  const [only, setOnly] = useState(s.callers?.only ?? false)
  const [list, setList] = useState<Record<string, string>>(() =>
    Object.fromEntries(
      (s.callers?.only ? s.callers.list : callersNow(view, s, useLive.getState().traffic)).map((c) => [
        c.service,
        c.ports.join(', '),
      ]),
    ),
  )
  // Ceux qui étaient cochés à l'ouverture restent en tête.
  const [first] = useState(() => Object.keys(list).sort())
  const [search, setSearch] = useState('')
  const ports = kubePorts(view, s)
  const names = [
    ...new Set([
      '',
      ...first,
      ...view.services.filter((x) => isKube(x) && x.id !== s.id && !x.trial).map((x) => x.name),
    ]),
  ].filter((n) => (n || 'hors du cluster').includes(search.trim().toLowerCase()))
  const wrong = Object.values(list).some((t) => readPorts(t) === undefined)
  const run = useSensitive({
    action: () =>
      unwrap(
        api.POST('/api/services/{id}/callers', {
          params: { path: { id: s.id } },
          body: {
            only,
            list: only ? Object.entries(list).map(([service, t]) => ({ service, ports: readPorts(t) ?? [] })) : [],
          },
        }),
      ),
    onDone: onClose,
  })
  return (
    <Dialog
      title={`Qui peut appeler ${s.shortName}`}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className={only ? 'btn danger' : 'btn main'} disabled={run.pending || (only && wrong)}>
          {run.pending ? 'Application' : only ? 'Limiter les appels' : 'Tout permettre'}
        </button>
      }
    >
      <fieldset className="checks whole ways">
        <legend>Ce service accepte les appels</legend>
        <label className="check">
          <input type="radio" name="who" checked={!only} onChange={() => setOnly(false)} />
          <span>
            De tous
            <small className="mute">Le fonctionnement habituel de Kubernetes</small>
          </span>
        </label>
        <label className="check">
          <input type="radio" name="who" checked={only} onChange={() => setOnly(true)} />
          <span>
            Seulement de ceux que je choisis
            <small className="mute">Port par port, les autres sont refusés</small>
          </span>
        </label>
      </fieldset>
      {only && (
        <>
          {view.services.filter(isKube).length > 8 && (
            <Field label="Chercher un service" value={search} onChange={(e) => setSearch(e.target.value)} />
          )}
          <div className="callers">
            {names.map((n) => {
              const chosen = n in list
              return (
                <div key={n} className="caller">
                  <label className="check">
                    <input
                      type="checkbox"
                      checked={chosen}
                      onChange={(e) =>
                        setList((l) => {
                          const { [n]: _, ...rest } = l
                          return e.target.checked ? { ...rest, [n]: '' } : rest
                        })
                      }
                    />
                    <span>
                      {n || 'Hors du cluster'}
                      {!n && <small className="mute">Swarm, Compose, NPM et les ports publics</small>}
                    </span>
                  </label>
                  {chosen && (
                    <input
                      className="mono"
                      aria-label={`Ports permis à ${n || 'ce qui est hors du cluster'}`}
                      placeholder="tous les ports"
                      value={list[n]}
                      aria-invalid={readPorts(list[n] ?? '') === undefined}
                      onChange={(e) => setList((l) => ({ ...l, [n]: e.target.value }))}
                    />
                  )}
                </div>
              )
            })}
          </div>
          <Failure>{wrong && 'Un port est un nombre de 1 à 65535. Séparez-les par des virgules.'}</Failure>
          <div className="note calm">
            <p>
              {ports.length > 0 && `Ce service écoute sur ${ports.join(', ')}. `}
              Les appels déjà repérés sont cochés. La règle s’applique en quelques secondes, sans relancer le service.
            </p>
            <p>
              Les composants de Kubernetes, dont Traefik, et les vérifications de santé passent toujours. Un port public
              ouvert par K3s peut passer par eux : pour le fermer, retirez-le au service.
            </p>
          </div>
        </>
      )}
      {run.identity}
    </Dialog>
  )
}

/** Un appel que la règle refuse : la réponse est de le permettre, pas de toucher aux réseaux. */
export function LetIn({ view, from, to, port }: { view: View; from: Service; to: Service; port: number }) {
  const [asking, setAsking] = useState(false)
  const list = letIn(view, to, from, port)
  const run = useSensitive({
    action: () =>
      unwrap(api.POST('/api/services/{id}/callers', { params: { path: { id: to.id } }, body: { only: true, list } })),
    onDone: () => setAsking(false),
  })
  const mine = list[list.length - 1]
  return (
    <>
      <button type="button" className="btn small" onClick={() => setAsking(true)}>
        Autoriser cet appel
      </button>
      {asking &&
        createPortal(
          <Dialog
            title="Autoriser cet appel"
            onClose={() => setAsking(false)}
            onSubmit={run.submit}
            actions={
              <button type="submit" className="btn main" disabled={run.pending}>
                {run.pending ? 'Application' : 'Autoriser'}
              </button>
            }
          >
            <p>
              {to.name} acceptera les appels {isKube(from) ? `de ${from.name}` : 'venus de Docker et des ports publics'}
              {mine?.ports.length
                ? `, sur ${mine.ports.length > 1 ? 'les ports' : 'le port'} ${mine.ports.join(', ')}`
                : ''}
              . Rien n’est relancé.
            </p>
            {run.identity}
          </Dialog>,
          document.body,
        )}
    </>
  )
}

const busy = (s: Service, links: LinkUsage[]) => links.some((l) => l.from === s.id && l.to === '')

/** Dans la page Accès : qui appelle quoi sur Internet. */
export function ToInternet({ view }: { view: View }) {
  const live = useLive((l) => l.traffic)
  const [setting, setSetting] = useState<Service>()
  const [all, setAll] = useState(false)
  const candidates = view.services.filter(settable)
  const rows = candidates.filter((s) => all || s.internet.cut || s.calls.length > 0 || busy(s, live?.links ?? []))
  return (
    <section>
      <div className="heading">
        <h2>Vers Internet</h2>
        {candidates.length > 0 && (
          <button type="button" className="btn small" onClick={() => setAll(!all)}>
            {all ? 'Seulement ceux qui appellent' : 'Tous les services'}
          </button>
        )}
      </div>
      <p className="mute">
        Les services externes que les vôtres appellent, d’après leurs variables{live?.on ? ' et le trafic mesuré' : ''}.
      </p>
      <Table
        rows={rows}
        id={(s) => s.id}
        empty="Aucun appel vers Internet repéré."
        columns={[
          { label: 'Service', width: '28%', cell: (s) => <Users services={[s]} /> },
          {
            label: 'Appelle',
            cell: (s) => {
              const calls = callsOf(s, live)
              return calls.length ? (
                <>
                  {calls.slice(0, 5).map((c) => {
                    const passes = !s.internet.cut || covers(s.internet.allow, c)
                    return (
                      <span key={outletText(c)} className="line">
                        <span className="mono">{outletText(c)}</span>
                        {!passes && <span className="warn">, refusé</span>}
                      </span>
                    )
                  })}
                  {calls.length > 5 && <small className="mute">et {calls.length - 5} autres</small>}
                </>
              ) : (
                <span className="mute">rien de repéré</span>
              )
            },
          },
          { label: 'Accès', width: '24%', cell: (s) => <InternetState service={s} /> },
          {
            label: 'Actions',
            width: '110px',
            cell: (s) => (
              <button
                type="button"
                className="btn small"
                aria-label={`Régler l’accès à Internet de ${s.name}`}
                onClick={() => setSetting(s)}
              >
                Régler
              </button>
            ),
          },
        ]}
      />
      {setting && <InternetDialog service={setting} view={view} onClose={() => setSetting(undefined)} />}
    </section>
  )
}
