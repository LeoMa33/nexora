import { useState } from 'react'
import { api, type Service, unwrap, type View } from '../api/client'
import { useLive } from '../api/live'
import { type Form, splitImage } from '../lib/draft'
import { bytes } from '../lib/format'
import { delayText, errorText, sum } from '../lib/traffic'
import { type Mode, nextShare, SHARES, titleOf, trialOf } from '../lib/trial'
import { Dialog } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'
import { VersionPicker } from './Editor'
import { npmFor, useConnect, useNPM } from './publish'

type Way = Mode | 'roll'

/** Les traits d'une méthode : l'ancienne version en blanc, la nouvelle en vert. */
const DRAWN: Record<Way, [string, string, number][]> = {
  canary: [
    ['M4 12H116', '#ECEEF2', 7],
    ['M44 12L62 30H116', '#6FE0A8', 2.5],
  ],
  bg: [
    ['M4 12H46M70 12H116', '#ECEEF2', 5],
    ['M46 12L62 30H116', '#6FE0A8', 5],
  ],
  roll: [
    ['M8 21H32M42 21H66', '#6FE0A8', 14],
    ['M76 21H100M110 21H116', '#ECEEF2', 14],
  ],
}
const WAYS: [Way, string, string][] = [
  ['canary', 'Canary', 'Une petite part des visiteurs essaie la nouvelle version. Vous augmentez quand tout va bien.'],
  [
    'bg',
    'Blue-green',
    'La nouvelle version démarre à côté, sans visiteur. Vous la testez, puis tout bascule d’un coup.',
  ],
  ['roll', 'Progressive', 'Les répliques sont remplacées une par une. Simple, sans réglage.'],
]

/** Copie des volumes, et n'aboutit qu'une fois la copie faite. */
async function saved(volumes: { node: string; name: string }[], since: number, tell: (step: string) => void) {
  await unwrap(api.POST('/api/backups', { body: { volumes } }))
  for (;;) {
    await new Promise((r) => setTimeout(r, 1500))
    const now = await unwrap(api.GET('/api/backups'))
    if (now.work) {
      tell(`Copie des données, ${now.work.percent} %`)
      continue
    }
    // L'heure du serveur et celle du navigateur peuvent différer un peu.
    if (!now.last || Date.parse(now.last.end) < since - 60_000) continue
    const failed = now.last.failed[0]
    if (failed) throw new Error(`La sauvegarde a échoué, rien n’a été mis à jour. ${failed.reason}`)
    if (volumes.every((v) => now.last?.done.some((d) => d.name === v.name))) return
    throw new Error('La sauvegarde n’a pas copié ces données, rien n’a été mis à jour.')
  }
}

/** Choisit une version, puis la façon d'y faire passer les visiteurs. */
export function UpdateDialog({
  service: s,
  view,
  form,
  onRoll,
  onClose,
}: {
  service: Service
  view: View
  form: Form
  /** La mise à jour progressive passe par l'aperçu habituel. */
  onRoll: (image: string) => void
  onClose: () => void
}) {
  const [image, setImage] = useState(form.image)
  const [way, setWay] = useState<Way>(s.alone ? 'roll' : 'canary')
  const [auto, setAuto] = useState(true)
  const node = s.tasks.find((t) => t.state === 'running')?.nodeId ?? view.nodes[0]?.id ?? ''
  const volumes = s.orchestrator === 'kubernetes' ? [] : s.mounts.filter((m) => m.type === 'volume' && !m.readOnly)
  const [save, setSave] = useState(false)
  const [step, setStep] = useState('')
  const copy = useSensitive({
    action: async () => {
      const wanted = volumes.map((m) => ({ node, name: m.source }))
      const since = Date.now()
      setStep('Copie des données')
      try {
        await saved(wanted, since, setStep)
      } finally {
        setStep('')
      }
    },
    onDone: () => onRoll(image),
  })
  const npm = npmFor(view, s)
  const beside = way !== 'roll'
  const { state, refresh } = useNPM(beside ? npm : undefined)
  const login = useConnect(npm ?? s, refresh)
  const metrics = useLive((l) => l.metrics)
  const measured = useLive((l) => l.traffic?.on)
  const signed = state.data?.connected
  const start = useSensitive({
    action: () =>
      unwrap(
        api.POST('/api/services/{id}/trial', {
          params: { path: { id: s.id } },
          body: { image, mode: way === 'bg' ? 'bg' : 'canary', auto },
        }),
      ),
    onDone: onClose,
  })
  const need = metrics?.services[s.id]?.memory ?? 0
  const free = Object.values(metrics?.nodes ?? {}).reduce((n, x) => Math.max(n, x.memoryTotal - x.memoryUsed), 0)
  const same = image === form.image
  const run = !beside ? (save ? copy : undefined) : signed ? start : login
  return (
    <Dialog
      title={`Mettre à jour ${s.name}`}
      onClose={onClose}
      onSubmit={run ? run.submit : () => onRoll(image)}
      actions={
        <button type="submit" className="btn main" disabled={same || run?.pending || (beside && !state.data)}>
          {!beside
            ? save
              ? step || 'Sauvegarder, puis voir les changements'
              : 'Voir les changements'
            : !signed
              ? 'Connecter NPM et continuer'
              : start.pending
                ? 'Lancement'
                : 'Lancer la nouvelle version'}
        </button>
      }
    >
      <p className="mute">
        En service : <span className="mono">{splitImage(s.image).tag || 'latest'}</span>
      </p>
      <VersionPicker form={{ ...form, image }} set={(f) => f.image !== undefined && setImage(f.image)} />
      <fieldset className="methods">
        <legend>Comment faire passer les visiteurs ?</legend>
        {WAYS.map(([id, title, text]) => {
          const off = id !== 'roll' && s.alone !== ''
          return (
            <label key={id}>
              <input type="radio" name="methode" checked={way === id} disabled={off} onChange={() => setWay(id)} />
              <span>
                <b>{title}</b>
                <small className="mute">{off ? s.alone : text}</small>
              </span>
              <svg width="120" height="38" viewBox="0 0 120 38" fill="none" strokeLinejoin="round" aria-hidden="true">
                {DRAWN[id].map(([d, c, w]) => (
                  <path key={d} d={d} stroke={c} strokeWidth={w} />
                ))}
              </svg>
            </label>
          )
        })}
      </fieldset>
      {!beside && volumes.length > 0 && (
        <label className="check">
          <input type="checkbox" checked={save} onChange={(e) => setSave(e.target.checked)} />
          <span>
            Sauvegarder ses données avant
            <small className="mute">
              {volumes.map((m) => m.source).join(', ')}. Le service est mis en pause quelques secondes. La mise à jour
              attend que la copie soit faite.
            </small>
          </span>
        </label>
      )}
      {beside && (
        <>
          <p className="mute">
            {way === 'canary'
              ? 'Nexora lance un second service et règle la part de visiteurs dans Nginx Proxy Manager. Un visiteur garde la même version d’une page à l’autre.'
              : 'Les deux versions tournent côte à côte. La bascule change la destination dans Nginx Proxy Manager, le retour aussi.'}{' '}
            Les services qui appellent {s.shortName} directement restent sur l’ancienne version jusqu’à la fin.
          </p>
          {s.mounts.some((m) => !m.readOnly) && (
            <p className="note">
              Les deux versions écriront dans les mêmes données ({s.mounts.map((m) => m.target).join(', ')}). Si la
              nouvelle change leur format, l’ancienne risque de ne plus les lire. Dans le doute, choisissez la mise à
              jour progressive après une sauvegarde.
            </p>
          )}
          <label className="check">
            <input type="checkbox" checked={auto} onChange={(e) => setAuto(e.target.checked)} />
            <span>
              Revenir seul à l’ancienne version si la nouvelle va mal
              <small className="mute">
                Quand elle s’arrête, ou au-delà de 2 % d’erreurs pendant 2 minutes.
                {!measured && ' Les erreurs ne se comptent que si « Trafic en direct » est activé sur la carte.'}
              </small>
            </span>
          </label>
          {need > 0 && (
            <p className={need > free ? 'note' : 'mute'}>
              Pendant l’essai, les deux versions tournent : il faut environ {bytes(need)} de plus, {bytes(free)} sont
              libres.
            </p>
          )}
          {state.data && !signed && login.fields}
        </>
      )}
      {run?.identity}
    </Dialog>
  )
}

type Ask = { share: number } | { keep: boolean }

/** L'avancement d'une nouvelle version, dans la fiche des deux services. */
export function TrialCard({ service, view, onOpen }: { service: Service; view: View; onOpen: (id: string) => void }) {
  const live = useLive((l) => l.traffic)
  const [ask, setAsk] = useState<Ask>()
  const both = trialOf(view, service)
  if (!both) return null
  const { old, next, trial: t } = both
  const tag = (s?: Service) => (s ? splitImage(s.image).tag || 'latest' : 'inconnue')
  const got = (s?: Service) => sum(live?.on && s ? live.links.filter((l) => l.to === s.id) : [])
  const [a, b] = [got(old), got(next)]
  const canary = t.mode === 'canary'
  const more = canary ? nextShare(t.share) : t.share < 100 ? 100 : undefined
  const busy = t.step !== 'run'
  return (
    <section className="trial" aria-label="Nouvelle version à l’essai">
      <h3>{titleOf(t)}</h3>
      <div className="split-bar" aria-hidden="true">
        <i style={{ width: `${100 - t.share}%` }} />
        <i style={{ width: `${t.share}%` }} />
      </div>
      <div className="two">
        <p>
          <small className="mute">Actuelle</small>
          <b className="mono">{t.step === 'end' ? 'en cours de remplacement' : tag(old)}</b>
          {100 - t.share} %
        </p>
        <p className="fresh">
          <small className="mute">Nouvelle</small>
          <b className="mono">{tag(next)}</b>
          {t.share} %
        </p>
      </div>
      {t.halted && <p className="failure soft">Tous les visiteurs sont revenus sur l’ancienne : {t.halted}.</p>}
      {t.problem && <p className="failure">{t.problem}</p>}
      {t.step === 'start' && (
        <p className="mute">
          {next.issue ||
            (canary
              ? 'Les premiers visiteurs y arriveront dès qu’elle répondra.'
              : 'Aucun visiteur n’y arrivera sans votre accord.')}
        </p>
      )}
      {t.step === 'end' && (
        <p className="mute">
          Les visiteurs sont sur la nouvelle version, le temps que {old?.name} la prenne à son tour. La copie
          disparaîtra ensuite toute seule.
        </p>
      )}
      {!busy && canary && (
        <fieldset className="seg" aria-label="Part des visiteurs sur la nouvelle version">
          {SHARES.map((x) => (
            <button key={x} type="button" aria-pressed={x === t.share} onClick={() => setAsk({ share: x })}>
              {x} %
            </button>
          ))}
        </fieldset>
      )}
      {(a.requests > 0 || b.requests > 0) && (
        <table className="versus">
          <thead>
            <tr>
              <th>5 dernières minutes</th>
              <th>Actuelle</th>
              <th>Nouvelle</th>
            </tr>
          </thead>
          <tbody>
            <tr>
              <th>Requêtes</th>
              <td>{a.requests}</td>
              <td>{b.requests}</td>
            </tr>
            <tr>
              <th>Erreurs</th>
              <td>{errorText(a)}</td>
              <td className={b.errors > 0 ? 'bad' : undefined}>{errorText(b)}</td>
            </tr>
            <tr>
              <th>Durée médiane</th>
              <td>{a.median ? delayText(a.median) : ''}</td>
              <td>{b.median ? delayText(b.median) : ''}</td>
            </tr>
          </tbody>
        </table>
      )}
      {!busy && !canary && t.share === 0 && (
        <p className="mute">
          Pour l’essayer depuis votre PC, ouvrez sa fiche et rendez son port accessible en local.{' '}
          {service.id !== next.id && (
            <button type="button" className="link" onClick={() => onOpen(next.id)}>
              Ouvrir sa fiche
            </button>
          )}
        </p>
      )}
      {!busy && t.share > 0 && (
        <p className="mute">
          {t.auto
            ? `Si elle s’arrête, ou au-delà de 2 % d’erreurs pendant 2 minutes, tout le monde revient sur ${tag(old)}.`
            : 'L’ancienne version tourne encore : revenir en arrière est immédiat.'}
        </p>
      )}
      <div className="acts">
        {!busy && more !== undefined && (
          <button type="button" className="btn main small" onClick={() => setAsk({ share: more })}>
            {canary ? `Passer à ${more} %` : 'Basculer tous les visiteurs'}
          </button>
        )}
        {!busy && t.share === 100 && (
          <button type="button" className="btn main small" onClick={() => setAsk({ keep: true })}>
            Terminer la mise à jour
          </button>
        )}
        {!busy && t.share > 0 && !canary && (
          <button type="button" className="btn small" onClick={() => setAsk({ share: 0 })}>
            Remettre les visiteurs sur {tag(old)}
          </button>
        )}
        {t.step !== 'end' && (
          <button type="button" className="btn small" onClick={() => setAsk({ keep: false })}>
            Abandonner et rester en {tag(old)}
          </button>
        )}
      </div>
      {ask && (
        <TrialDialog view={view} ask={ask} old={old} next={next} from={t.share} onClose={() => setAsk(undefined)} />
      )}
    </section>
  )
}

function TrialDialog({
  view,
  ask,
  old,
  next,
  from,
  onClose,
}: {
  view: View
  ask: Ask
  old?: Service
  next: Service
  from: number
  onClose: () => void
}) {
  const path = { params: { path: { id: next.id } } }
  const npm = npmFor(view, old)
  const { state, refresh } = useNPM(npm)
  const login = useConnect(npm ?? next, refresh)
  const signed = !npm || state.data?.connected
  const run = useSensitive({
    action: () =>
      'share' in ask
        ? unwrap(api.POST('/api/trials/{id}/share', { ...path, body: { share: ask.share } }))
        : unwrap(api.POST('/api/trials/{id}/end', { ...path, body: { keep: ask.keep } })),
    onDone: onClose,
  })
  const name = old?.name ?? 'l’ancien service'
  const tag = splitImage(next.image).tag || 'latest'
  const [title, label, body] =
    'share' in ask
      ? [
          ask.share === 0 ? 'Remettre les visiteurs' : `Passer à ${ask.share} % des visiteurs`,
          ask.share === 0 ? 'Remettre' : `Passer à ${ask.share} %`,
          ask.share === 0
            ? `Tous les visiteurs de ${name} reviennent sur l’ancienne version. La nouvelle continue de tourner à côté.`
            : `La nouvelle version ${tag} reçoit ${from} % des visiteurs de ${name}, elle en recevra ${ask.share} %. Seul NPM est réglé, aucun service ne redémarre.`,
        ]
      : ask.keep
        ? [
            'Terminer la mise à jour',
            'Terminer',
            `${name} passe en ${tag} à son tour, sans coupure pour les visiteurs. Ensuite, NPM le vise de nouveau et la copie est supprimée.`,
          ]
        : [
            'Abandonner la nouvelle version',
            'Abandonner',
            `Tous les visiteurs reviennent sur ${name}, puis la copie en ${tag} est supprimée. Ce qu’elle a écrit dans les volumes et les bases reste.`,
          ]
  return (
    <Dialog
      title={title}
      onClose={onClose}
      onSubmit={signed ? run.submit : login.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending || login.pending || (!signed && !state.data)}>
          {!signed && state.data ? 'Connecter NPM et continuer' : run.pending ? 'En cours' : label}
        </button>
      }
    >
      <p>{body}</p>
      {state.data && !signed && login.fields}
      {signed ? run.identity : login.identity}
    </Dialog>
  )
}
