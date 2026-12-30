import { Link } from '@tanstack/react-router'
import { useId, useState } from 'react'
import { api, type Service, unwrap, type View } from '../api/client'
import { useLive } from '../api/live'
import { ago, dateTime } from '../lib/format'
import { isKube, isOwn, spaceOf, TOOLS } from '../lib/infra'
import { lasted, saySchedule } from '../lib/schedule'
import { Combo } from '../ui/Combo'
import { Dialog, Field, Page, ServiceLogo, Table } from '../ui/parts'
import { SchedulePicker } from '../ui/Schedule'
import { useSensitive } from '../ui/sensitive'
import { Duties } from './duties'

type Task = NonNullable<Service['task']>
type Run = Task['runs'][number]
type Turn = 'run' | 'pause' | 'resume'
type Open = { task?: Service; what: 'edit' | 'runs' | 'remove' | Turn }

const HERE = Intl.DateTimeFormat().resolvedOptions().timeZone || 'Europe/Paris'
const running = (t: Task) => t.runs[0]?.state === 'running'

export function Tasks() {
  const view = useLive((s) => s.view)
  const [open, setOpen] = useState<Open>()
  if (!view) return null
  const close = () => setOpen(undefined)
  const current = open?.task && (view.tasks.find((x) => x.id === open.task?.id) ?? open.task)
  return (
    <Page
      title="Tâches"
      intro="Une tâche démarre un conteneur, fait son travail, puis s’arrête."
      aside={
        <button type="button" className="btn main" onClick={() => setOpen({ what: 'edit' })}>
          Créer une tâche
        </button>
      }
    >
      <section>
        <Table
          rows={view.tasks}
          id={(s) => s.id}
          empty="Aucune tâche. Créez-en une pour un nettoyage, un envoi ou un calcul qui revient à heure fixe."
          columns={[
            {
              label: 'Tâche',
              width: '26%',
              cell: (s) => (
                <span className="cell">
                  <ServiceLogo service={s} size={34} />
                  <span>
                    <b>{s.name}</b>
                    <small className="mono mute">{s.image}</small>
                  </span>
                </span>
              ),
            },
            { label: 'Orchestrateur', width: '120px', cell: (s) => TOOLS[s.orchestrator].name },
            { label: 'Quand', cell: (s) => s.task && <When task={s.task} /> },
            {
              label: 'Dernier passage',
              cell: (s) =>
                s.task?.runs[0] ? (
                  <button type="button" className="link quiet" onClick={() => setOpen({ task: s, what: 'runs' })}>
                    <Last run={s.task.runs[0]} />
                  </button>
                ) : (
                  <span className="mute">jamais lancée</span>
                ),
            },
            {
              label: 'Actions',
              width: '330px',
              cell: (s) => s.task && <Buttons s={s} task={s.task} onOpen={(what) => setOpen({ task: s, what })} />,
            },
          ]}
        />
        {view.tasks.length > 0 && (
          <p className="mute small">
            Swarm ne sait pas programmer une tâche : l’agent de Nexora la lance à l’heure, même si l’application est
            arrêtée. Kubernetes s’en charge seul.
          </p>
        )}
      </section>
      <Duties />
      {open?.what === 'edit' && <Edit view={view} old={current} onClose={close} />}
      {open?.what === 'runs' && current?.task && <Runs s={current} task={current.task} onClose={close} />}
      {open?.what === 'remove' && current && <Remove s={current} onClose={close} />}
      {current && (open?.what === 'run' || open?.what === 'pause' || open?.what === 'resume') && (
        <TurnDialog s={current} turn={open.what} onClose={close} />
      )}
    </Page>
  )
}

function When({ task: t }: { task: Task }) {
  return (
    <span>
      {t.fixed ? 'Une seule fois' : saySchedule(t.schedule)}
      {t.schedule && (
        <small className="mute">
          {t.active ? (t.next ? `Prochain : ${dateTime(t.next)}` : '') : 'En pause'}
          {t.zone && t.zone !== HERE && `, heure de ${t.zone}`}
        </small>
      )}
    </span>
  )
}

function Last({ run: r }: { run: Run }) {
  if (r.state === 'running')
    return <span className="state good">En cours depuis {lasted(r.at, new Date().toISOString())}</span>
  return (
    <>
      <span className={r.state === 'done' ? 'state good' : 'state bad'}>
        {r.state === 'done' ? 'Réussi' : 'Échoué'}
      </span>
      <small className="mute" title={dateTime(r.at)}>
        {ago(r.at)}, en {lasted(r.at, r.end)}
      </small>
    </>
  )
}

function Buttons({ s, task: t, onOpen }: { s: Service; task: Task; onOpen: (what: Open['what']) => void }) {
  if (isOwn(s)) return <span className="mute">protégée</span>
  const busy = running(t)
  return (
    <span className="acts">
      {!t.fixed && (
        <>
          <button type="button" className="btn small" disabled={busy} onClick={() => onOpen('run')}>
            Lancer
          </button>
          {t.schedule && (
            <button
              type="button"
              className="btn small"
              disabled={busy}
              onClick={() => onOpen(t.active ? 'pause' : 'resume')}
            >
              {t.active ? 'Pause' : 'Reprendre'}
            </button>
          )}
          <button type="button" className="btn small" disabled={busy} onClick={() => onOpen('edit')}>
            Modifier
          </button>
        </>
      )}
      <button type="button" className="btn small" onClick={() => onOpen('remove')}>
        Supprimer
      </button>
    </span>
  )
}

const TURNS: Record<Turn, { title: string; label: string; text: string }> = {
  run: { title: 'Lancer', label: 'Lancer maintenant', text: 'La tâche part tout de suite, en plus de son horaire.' },
  pause: {
    title: 'Mettre en pause',
    label: 'Mettre en pause',
    text: 'La tâche ne partira plus seule. Vous pourrez toujours la lancer.',
  },
  resume: {
    title: 'Reprendre',
    label: 'Reprendre',
    text: 'La tâche repart à son prochain horaire. Les passages manqués ne sont pas rattrapés.',
  },
}

function TurnDialog({ s, turn, onClose }: { s: Service; turn: Turn; onClose: () => void }) {
  const run = useSensitive({
    action: () => unwrap(api.POST('/api/tasks/{id}/{turn}', { params: { path: { id: s.id, turn } } })),
    onDone: onClose,
  })
  const t = TURNS[turn]
  return (
    <Dialog
      title={`${t.title} ${s.name}`}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending}>
          {t.label}
        </button>
      }
    >
      <p>{turn === 'run' && !s.task?.schedule ? 'La tâche part tout de suite.' : t.text}</p>
      {run.identity}
    </Dialog>
  )
}

function Remove({ s, onClose }: { s: Service; onClose: () => void }) {
  const run = useSensitive({
    action: () =>
      unwrap(
        api.POST('/api/services/{id}/run', {
          params: { path: { id: s.id } },
          body: { action: 'remove', replicas: 0, overlap: false, purge: true, volumes: [] },
        }),
      ),
    onDone: onClose,
  })
  return (
    <Dialog
      title={`Supprimer ${s.name}`}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn danger" disabled={run.pending}>
          Supprimer définitivement
        </button>
      }
    >
      <p>
        {s.task && running(s.task) && 'Elle tourne en ce moment : son travail est coupé. '}
        La tâche et les logs de ses passages disparaissent. Les volumes et les secrets qu’elle utilise restent.
      </p>
      {run.identity}
    </Dialog>
  )
}

function Runs({ s, task: t, onClose }: { s: Service; task: Task; onClose: () => void }) {
  return (
    <Dialog
      title={`Passages de ${s.name}`}
      onClose={onClose}
      onSubmit={onClose}
      cancel="Fermer"
      actions={
        <Link to="/logs" search={{ service: s.id }} className="btn main">
          Lire les logs
        </Link>
      }
    >
      {(t.command || t.hidden) && (
        <p>Commande : {t.hidden ? 'masquée, elle contient un secret' : <span className="mono">{t.command}</span>}</p>
      )}
      <Table
        rows={t.runs}
        id={(r) => r.id}
        empty="Aucun passage."
        columns={[
          { label: 'Départ', width: '190px', cell: (r) => dateTime(r.at) },
          { label: 'Durée', width: '90px', cell: (r) => (r.state === 'running' ? 'en cours' : lasted(r.at, r.end)) },
          {
            label: 'Résultat',
            cell: (r) => (
              <span>
                {r.state === 'failed' ? (
                  <span className="state bad">Échoué</span>
                ) : r.state === 'done' ? (
                  'Réussi'
                ) : (
                  'En cours'
                )}
                {r.reason && <small className="mute">{r.reason}</small>}
              </span>
            ),
          },
        ]}
      />
      <p className="mute small">
        {TOOLS[s.orchestrator].name} ne garde que les derniers passages. Les échecs restent dans l’historique de Nexora.
      </p>
    </Dialog>
  )
}

function Edit({ view, old, onClose }: { view: View; old?: Service | undefined; onClose: () => void }) {
  const ids = useId()
  const joined = view.orchestrators.some((o) => o.kind === 'kubernetes')
  const swarm = view.orchestrators.some((o) => o.kind === 'swarm')
  const was = old?.task
  const [kube, setKube] = useState(old ? isKube(old) : !swarm)
  const [name, setName] = useState(old?.shortName ?? '')
  const [stack, setStack] = useState(old ? (isKube(old) ? spaceOf(old) : old.stack) : '')
  const [from, setFrom] = useState('')
  const [image, setImage] = useState(old?.image ?? '')
  const [command, setCommand] = useState(was?.command ?? '')
  const [shell, setShell] = useState(was ? was.shell : true)
  const [keep, setKeep] = useState(was?.hidden ?? false)
  const [schedule, setSchedule] = useState(was?.schedule ?? '30 3 * * *')
  const [retries, setRetries] = useState(String(was?.retries ?? 0))
  const zone = was?.zone || HERE
  const peers = view.services.filter((s) => isKube(s) === kube && s.orchestrator !== 'compose' && !isOwn(s))
  const run = useSensitive({
    action: () => {
      const body = {
        name,
        stack,
        kube,
        image: image.trim(),
        schedule,
        zone,
        from: from || undefined,
        command: keep ? '' : command,
        shell: shell && (keep || command.trim() !== ''),
        retries: Number(retries),
        keep: keep || undefined,
      }
      return old
        ? unwrap(api.PUT('/api/tasks/{id}', { params: { path: { id: old.id } }, body }))
        : unwrap(api.POST('/api/tasks', { body }))
    },
    onDone: onClose,
  })
  const pattern = kube ? '[a-z]([a-z0-9\\-]*[a-z0-9])?' : '[a-zA-Z0-9]([a-zA-Z0-9_\\-]*[a-zA-Z0-9])?'
  const peer = peers.find((s) => s.id === from)
  return (
    <Dialog
      title={old ? `Modifier ${old.name}` : 'Créer une tâche'}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending}>
          {run.pending ? 'En cours' : old ? 'Enregistrer' : 'Créer la tâche'}
        </button>
      }
    >
      {!old && joined && swarm && (
        <fieldset className="checks ways">
          <legend>Orchestrateur</legend>
          {[false, true].map((k) => (
            <label key={String(k)} className="check">
              <input
                type="radio"
                name="ou"
                checked={kube === k}
                onChange={() => {
                  setKube(k)
                  setFrom('')
                  setStack('')
                }}
              />
              {k ? 'Kubernetes' : 'Swarm'}
            </label>
          ))}
        </fieldset>
      )}
      {!old && (
        <div className="two">
          <Field
            label="Nom"
            required
            maxLength={kube ? 52 : 63}
            pattern={pattern}
            title={kube ? 'Minuscules, chiffres et tirets' : 'Lettres sans accent, chiffres et tirets'}
            value={name}
            onChange={(e) => setName(e.target.value)}
          />
          <Combo
            label={kube ? 'Espace de noms' : 'Stack (facultatif)'}
            maxLength={40}
            pattern={pattern}
            placeholder={kube ? 'default' : undefined}
            value={stack}
            options={[...new Set(peers.map((s) => (kube ? spaceOf(s) : s.stack)).filter(Boolean))].sort()}
            onChange={setStack}
          />
        </div>
      )}
      {!old && (
        <div className="field">
          <label htmlFor={`${ids}f`}>Partir d’un service (facultatif)</label>
          <select
            id={`${ids}f`}
            value={from}
            onChange={(e) => {
              const s = peers.find((x) => x.id === e.target.value)
              setFrom(e.target.value)
              if (s) {
                setImage(s.image)
                setStack(kube ? spaceOf(s) : s.stack)
              }
            }}
          >
            <option value="">Aucun</option>
            {peers.map((s) => (
              <option key={s.id} value={s.id}>
                {s.name}
              </option>
            ))}
          </select>
          <small className="mute">
            {peer
              ? `La tâche reprend les variables, les secrets, les volumes et les réseaux de ${peer.name}, tels qu’ils sont aujourd’hui.`
              : 'La tâche reprendra ses variables, ses secrets, ses volumes et ses réseaux.'}
          </small>
        </div>
      )}
      <Combo
        label="Image"
        required
        placeholder="alpine:3"
        value={image}
        options={[...new Set(view.services.filter((s) => !isOwn(s)).map((s) => s.image))].sort()}
        onChange={setImage}
      />
      {keep ? (
        <p className="note">
          La commande contient un secret : Nexora ne l’affiche pas et la garde telle quelle.{' '}
          <button type="button" className="link" onClick={() => setKeep(false)}>
            La réécrire
          </button>
        </p>
      ) : (
        <>
          <div className="field">
            <label htmlFor={`${ids}c`}>Commande</label>
            <textarea
              id={`${ids}c`}
              className="mono"
              rows={3}
              maxLength={4000}
              spellCheck={false}
              value={command}
              onChange={(e) => setCommand(e.target.value)}
            />
            <small className="mute">Vide : l’image fait ce qu’elle fait d’habitude.</small>
          </div>
          <label className="check">
            <input type="checkbox" checked={shell} onChange={(e) => setShell(e.target.checked)} />
            <span>
              Passer par un shell
              <small className="mute">
                Pour enchaîner des commandes ou lire une variable. L’image doit contenir sh.
              </small>
            </span>
          </label>
        </>
      )}
      <SchedulePicker value={schedule} onChange={setSchedule} demand />
      <Field
        label="Nouveaux essais après un échec"
        type="number"
        min={0}
        max={10}
        required
        value={retries}
        onChange={(e) => setRetries(e.target.value)}
      />
      {schedule && (
        <p className="mute small">Heure de {zone}. Une tâche encore en cours n’est jamais lancée deux fois.</p>
      )}
      {run.identity}
    </Dialog>
  )
}
