import { useQuery, useQueryClient } from '@tanstack/react-query'
import { type ReactNode, useEffect, useRef, useState } from 'react'
import { api, type Schemas, unwrap, type View } from '../api/client'
import { useLive } from '../api/live'
import { ago, bytes, dateTime, plural } from '../lib/format'
import { everyone, isKube, isOwn, isProxy, spaceOf } from '../lib/infra'
import { Combo } from '../ui/Combo'
import { Dialog, Dot, Failure, Field, Page, Table } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'
import { ServiceLink, StackName, Users } from './lists'

type Report = Schemas['Report']
type Target = Schemas['Target']
type Snapshot = Schemas['Snapshot']
/** Un volume présent, ou disparu mais encore dans les sauvegardes. */
type Row = Target & { stack: string; driver: string; gone: boolean; copies: Snapshot[] }

/** Docker nomme par 64 caractères un volume créé sans nom. */
const anonymous = (name: string) => /^[0-9a-f]{64}$/.test(name)
const same = (a: Target, b: Target) => a.node === b.node && a.name === b.name
const only = ({ node, name }: Target): Target => ({ node, name })
const isLocked = (problem: string) => problem.includes('n’ouvre pas') || problem.includes("n'ouvre pas")

function useBackups() {
  const queries = useQueryClient()
  const state = useQuery({
    queryKey: ['backups'],
    queryFn: () => unwrap(api.GET('/api/backups')),
    refetchInterval: (q) => (q.state.data?.work ? 1500 : 60_000),
  })
  return { state, refresh: () => queries.invalidateQueries({ queryKey: ['backups'] }) }
}

function rowsOf(view: View, report: Report | undefined): Row[] {
  const copies = (t: Target) =>
    report?.shelves.find((s) => s.node === t.node)?.snapshots.filter((x) => x.volume === t.name) ?? []
  const present = view.volumes
    .filter((v) => !v.kube)
    .map((v): Row => {
      const t = { node: v.nodeId, name: v.name }
      return { ...t, stack: v.stack, driver: v.driver, gone: false, copies: copies(t) }
    })
  const lost = (report?.shelves ?? []).flatMap((s) =>
    [...new Set(s.snapshots.map((x) => x.volume))]
      .map((name) => ({ node: s.node, name }))
      .filter((t) => !present.some((p) => same(p, t)))
      .map((t): Row => ({ ...t, stack: '', driver: 'local', gone: true, copies: copies(t) })),
  )
  return [...present, ...lost].sort((a, b) => Number(anonymous(a.name)) - Number(anonymous(b.name)))
}

export function Storage() {
  const view = useLive((s) => s.view)
  const { state, refresh } = useBackups()
  const [open, setOpen] = useState<'plan' | 'start' | 'key' | 'adopt'>()
  const [chosen, setChosen] = useState<Target>()
  const [dropping, setDropping] = useState<Target & { copies: number }>()
  const [creating, setCreating] = useState(false)
  if (!view) return null
  const report = state.data
  const rows = rowsOf(view, report)
  const row = rows.find((r) => chosen && same(r, chosen))
  const close = () => {
    setOpen(undefined)
    refresh()
  }
  const claims = view.volumes.filter((v) => v.kube)
  const binds = everyone(view).flatMap((s) =>
    s.mounts.filter((m) => m.type === 'bind').map((m) => ({ ...m, service: s })),
  )
  return (
    <Page
      title="Stockage"
      intro="Les volumes gardent les données quand un service est remplacé."
      aside={
        <button type="button" className="btn main" onClick={() => setCreating(true)}>
          Créer un volume
        </button>
      }
    >
      <DiskUse view={view} report={report} />
      <section className="vault">
        <h2>Sauvegardes</h2>
        <Failure>{state.isError && state.error.message}</Failure>
        {!report && !state.isError && <p className="mute">Lecture des sauvegardes.</p>}
        {report && <Summary report={report} rows={rows} onOpen={setOpen} />}
      </section>
      <section>
        <h2>Volumes</h2>
        <Table
          rows={rows}
          id={(v) => v.node + v.name}
          empty="Aucun volume sur ces serveurs."
          columns={[
            {
              label: 'Volume',
              width: '32%',
              cell: (v) =>
                anonymous(v.name) ? (
                  <span className="mono mute" title={v.name}>
                    anonyme {v.name.slice(0, 12)}
                  </span>
                ) : (
                  <b className="mono">{v.name}</b>
                ),
            },
            { label: 'Stack', cell: (v) => <StackName view={view} name={v.stack} /> },
            { label: 'Serveur', cell: (v) => view.nodes.find((n) => n.id === v.node)?.name ?? '' },
            {
              label: 'Utilisé par',
              width: '22%',
              cell: (v) =>
                v.gone ? <span className="warn">volume supprimé</span> : <Users services={usersOf(view, v)} />,
            },
            { label: 'Dernière copie', cell: (v) => report && <LastCopy row={v} report={report} /> },
            {
              label: 'Action',
              width: '210px',
              cell: (v) =>
                isOwn(v) ? (
                  <span className="mute">protégé</span>
                ) : (
                  <span className="acts">
                    <button
                      type="button"
                      className="btn small"
                      disabled={!report || v.driver !== 'local'}
                      aria-label={`Sauvegardes de ${v.name}`}
                      onClick={() => setChosen(only(v))}
                    >
                      Sauvegardes
                    </button>
                    {!v.gone && usersOf(view, v).length === 0 && (
                      <button
                        type="button"
                        className="btn small alert"
                        aria-label={`Supprimer ${v.name}`}
                        onClick={() => setDropping({ ...only(v), copies: v.copies.length })}
                      >
                        Supprimer
                      </button>
                    )}
                  </span>
                ),
            },
          ]}
        />
      </section>
      {claims.length > 0 && (
        <section>
          <h2>Volumes de Kubernetes</h2>
          <p className="mute">Les sauvegardes de Nexora ne les couvrent pas encore.</p>
          <Table
            rows={claims}
            id={(v) => v.name}
            empty=""
            columns={[
              { label: 'Volume', width: '32%', cell: (v) => <b className="mono">{v.name}</b> },
              { label: 'Espace de noms', cell: (v) => <StackName view={view} name={v.stack} /> },
              { label: 'Classe', cell: (v) => <span className="mono">{v.driver}</span> },
              { label: 'Utilisé par', cell: (v) => <Users services={usersOf(view, { node: '', name: v.name })} /> },
              {
                label: 'Action',
                width: '120px',
                cell: (v) =>
                  usersOf(view, { node: '', name: v.name }).length === 0 && (
                    <button
                      type="button"
                      className="btn small alert"
                      aria-label={`Supprimer ${v.name}`}
                      onClick={() => setDropping({ node: v.nodeId, name: v.name, copies: 0 })}
                    >
                      Supprimer
                    </button>
                  ),
              },
            ]}
          />
        </section>
      )}
      {binds.length > 0 && (
        <section>
          <h2>Dossiers du serveur</h2>
          <p className="mute">
            Nexora ne copie pas ces dossiers. Mettez les données importantes dans un volume, ou sauvegardez-les à part.
          </p>
          <Table
            rows={binds}
            id={(b) => b.service.id + b.target}
            empty=""
            columns={[
              { label: 'Dossier', cell: (b) => <span className="mono">{b.source}</span> },
              { label: 'Dans le service', cell: (b) => <span className="mono">{b.target}</span> },
              { label: 'Droits', cell: (b) => (b.readOnly ? 'lecture' : 'lecture et écriture') },
              { label: 'Service', cell: (b) => <ServiceLink service={b.service} /> },
            ]}
          />
        </section>
      )}
      {report && open === 'plan' && (
        <PlanDialog
          report={report}
          rows={rows}
          onClose={close}
          onSaved={() => {
            close()
            // La clé vient d'être créée : c'est le moment de la mettre à l'abri.
            if (!report.hasKey) setOpen('key')
          }}
        />
      )}
      {report && open === 'start' && <StartDialog view={view} report={report} rows={rows} onClose={close} />}
      {open === 'key' && <KeyDialog onClose={close} />}
      {open === 'adopt' && <AdoptDialog onClose={close} />}
      {creating && <CreateVolume view={view} onClose={() => setCreating(false)} />}
      {dropping && <DropVolume volume={dropping} onClose={() => setDropping(undefined)} />}
      {report && row && (
        <CopiesDialog view={view} report={report} row={row} refresh={refresh} onClose={() => setChosen(undefined)} />
      )}
    </Page>
  )
}

function CreateVolume({ view, onClose }: { view: View; onClose: () => void }) {
  const linked = view.orchestrators.some((o) => o.kind === 'kubernetes')
  const [kube, setKube] = useState(linked)
  const [name, setName] = useState('')
  const [stack, setStack] = useState('')
  const [size, setSize] = useState('1')
  const [node, setNode] = useState(view.nodes[0]?.id ?? '')
  const run = useSensitive({
    action: () =>
      unwrap(
        api.POST('/api/volumes', {
          body: kube ? { kube, name, stack, size: Math.round(Number(size) * 2 ** 30) } : { kube, name, nodeId: node },
        }),
      ),
    onDone: onClose,
  })
  return (
    <Dialog
      title="Créer un volume"
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending}>
          {run.pending ? 'En cours' : 'Créer le volume'}
        </button>
      }
    >
      {linked && (
        <fieldset className="checks ways">
          <legend>Pour quels services</legend>
          <label className="check">
            <input type="radio" name="ou" checked={kube} onChange={() => setKube(true)} /> Kubernetes
          </label>
          <label className="check">
            <input type="radio" name="ou" checked={!kube} onChange={() => setKube(false)} /> Docker Swarm et Compose
          </label>
        </fieldset>
      )}
      {kube && (
        <Combo
          label="Espace de noms"
          placeholder="default"
          hint="Seuls les services de cet espace pourront s’en servir"
          value={stack}
          options={[...new Set(view.services.filter(isKube).map(spaceOf))].sort()}
          onChange={setStack}
        />
      )}
      {!kube && view.nodes.length > 1 && (
        <div className="field">
          <label htmlFor="volume-node">Serveur</label>
          <select id="volume-node" value={node} onChange={(e) => setNode(e.target.value)}>
            {view.nodes.map((n) => (
              <option key={n.id} value={n.id}>
                {n.name}
              </option>
            ))}
          </select>
        </div>
      )}
      <Field
        label="Nom"
        required
        maxLength={kube ? 63 : 128}
        autoComplete="off"
        pattern={kube ? '[a-z0-9]([a-z0-9.\\-]*[a-z0-9])?' : '[a-zA-Z0-9][a-zA-Z0-9_.\\-]+'}
        title={kube ? 'Minuscules, chiffres, tirets et points' : 'Lettres sans accent, chiffres, tirets et points'}
        value={name}
        onChange={(e) => setName(e.target.value)}
      />
      {kube && (
        <Field
          label="Taille en Gio"
          type="number"
          required
          min={0.1}
          max={100000}
          step="any"
          value={size}
          onChange={(e) => setSize(e.target.value)}
        />
      )}
      <p className="mute">Il se choisit ensuite dans la partie Volumes d’un service.</p>
      {run.identity}
    </Dialog>
  )
}

function DropVolume({ volume: v, onClose }: { volume: Target & { copies: number }; onClose: () => void }) {
  const [typed, setTyped] = useState('')
  const named = !anonymous(v.name)
  const run = useSensitive({
    action: () => unwrap(api.DELETE('/api/volumes', { params: { query: { name: v.name, node: v.node } } })),
    onDone: onClose,
  })
  return (
    <Dialog
      title={named ? `Supprimer ${v.name}` : `Supprimer le volume anonyme ${v.name.slice(0, 12)}`}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn danger" disabled={run.pending || (named && typed !== v.name)}>
          {run.pending ? 'Suppression' : 'Supprimer définitivement'}
        </button>
      }
    >
      <p>
        Aucun service ne s’en sert. Ses données seront perdues
        {v.copies > 0 ? `, sauf dans les sauvegardes : ${plural(v.copies, 'copie')}.` : '.'}
      </p>
      {named && (
        <Field
          label="Tapez son nom pour confirmer"
          required
          autoComplete="off"
          value={typed}
          onChange={(e) => setTyped(e.target.value)}
        />
      )}
      {run.identity}
    </Dialog>
  )
}

const usersOf = (view: View, t: Target) =>
  everyone(view).filter((s) => s.mounts.some((m) => m.type === 'volume' && m.source === t.name))

/** Ce que la nuit copie, comme le serveur en décide. */
const inNight = (v: Row, report: Report) =>
  !v.gone && v.driver === 'local' && !anonymous(v.name) && !isOwn(v) && !report.plan.skip.some((t) => same(t, v))

function LastCopy({ row, report }: { row: Row; report: Report }) {
  const last = row.copies.find((c) => !c.before)
  const failed = report.last?.failed.find((f) => same(f, row))
  if (failed)
    return (
      <span className="bad" title={failed.reason}>
        en échec
      </span>
    )
  if (last) return <span title={dateTime(last.at)}>{ago(last.at)}</span>
  if (isOwn(row) || anonymous(row.name)) return <span className="mute">non copié</span>
  return <span className={inNight(row, report) ? 'warn' : 'mute'}>aucune</span>
}

const STEPS: Record<string, string> = { backup: 'Sauvegarde', restore: 'Restauration', drop: 'Suppression' }

function Summary({
  report: r,
  rows,
  onOpen,
}: {
  report: Report
  rows: Row[]
  onOpen: (what: 'plan' | 'start' | 'key' | 'adopt') => void
}) {
  const copies = r.shelves.flatMap((s) => s.snapshots)
  const size = r.shelves.reduce((sum, s) => sum + s.size, 0)
  const locked = r.shelves.some((s) => isLocked(s.problem))
  const trouble = r.shelves.filter((s) => s.problem && !isLocked(s.problem))
  const night = rows.filter((v) => inNight(v, r)).length
  const failed = r.last?.failed ?? []
  return (
    <>
      <p>
        {r.plan.nightly ? (
          <>
            <b className="good">{rhythm(r.plan)}</b>, {plural(night, 'volume')} sur{' '}
            {rows.filter((v) => !v.gone && !anonymous(v.name) && !isOwn(v)).length}.
            {r.next && <span className="mute"> Prochaine le {dateTime(r.next)}.</span>}
          </>
        ) : (
          <>
            <b className="warn">Aucune sauvegarde automatique.</b> Un volume effacé ou abîmé serait perdu.
          </>
        )}
      </p>
      {copies.length > 0 && (
        <p className="mute">
          {plural(copies.length, 'copie')}, {bytes(size)} sur le disque du serveur, dans{' '}
          <span className="mono">/var/lib/nexora/save/volumes</span>. Elles protègent d’une erreur ou d’une panne de
          service, pas de la perte du serveur.
        </p>
      )}
      {r.work && (
        <div className="note calm" role="status">
          <p>
            <b>{STEPS[r.work.kind]} en cours</b>
            {r.work.volume.name && (
              <>
                {' '}
                de <span className="mono">{r.work.volume.name}</span>
              </>
            )}
            {r.work.step && ` : ${r.work.step.toLowerCase()}`}
            {r.work.percent > 0 && `, ${r.work.percent} %`}
          </p>
        </div>
      )}
      {!r.work && r.outcome?.problem && (
        <p className="failure" role="alert">
          {STEPS[r.outcome.kind]} {r.outcome.volume.name && `de ${r.outcome.volume.name} `}en échec, {ago(r.outcome.at)}
          . {r.outcome.problem}
        </p>
      )}
      {!r.work && r.outcome && !r.outcome.problem && (
        <p className="good">
          {r.outcome.kind === 'restore' ? 'Volume restauré' : 'Copie supprimée'}
          {r.outcome.volume.name && ` : ${r.outcome.volume.name}`}, {ago(r.outcome.at)}.
        </p>
      )}
      {failed.length > 0 && (
        <div className="failure" role="alert">
          <b>La dernière sauvegarde n’est pas complète.</b>
          {failed.map((f) => (
            <p key={f.node + f.name}>
              {f.name || 'Rangement des copies'} : {f.reason}
            </p>
          ))}
        </div>
      )}
      {(r.last?.notes ?? []).map((f) => (
        <p key={f.node + f.name} className="mute">
          {f.name} : {f.reason}
        </p>
      ))}
      {trouble.map((s) => (
        <Failure key={s.node}>{s.problem}</Failure>
      ))}
      {locked && (
        <div className="note">
          <p>Le dossier contient des copies d’une autre installation. Il faut leur clé pour les lire et continuer.</p>
          <button type="button" className="btn small" onClick={() => onOpen('adopt')}>
            Saisir la clé
          </button>
        </div>
      )}
      <div className="acts">
        <button type="button" className={r.plan.nightly ? 'btn' : 'btn main'} onClick={() => onOpen('plan')}>
          {r.plan.nightly ? 'Régler' : 'Activer les sauvegardes'}
        </button>
        <button type="button" className="btn" disabled={r.work !== undefined || locked} onClick={() => onOpen('start')}>
          Sauvegarder maintenant
        </button>
        {r.hasKey && (
          <button type="button" className="btn" onClick={() => onOpen('key')}>
            Afficher la clé
          </button>
        )}
      </div>
    </>
  )
}

type Every = Report['plan']['every']

const rhythm = ({ every, hour }: Report['plan']) =>
  every === 6 || every === 12
    ? `Toutes les ${every} heures, dont une à ${hour} h`
    : `${every === 168 ? 'Chaque dimanche' : 'Chaque nuit'} à ${hour} h`

/** Ce qui remplit le disque de chaque serveur. */
function DiskUse({ view, report }: { view: View; report: Report | undefined }) {
  const metrics = useLive((s) => s.metrics)
  return (
    <section>
      <h2>Disque</h2>
      {view.nodes
        .filter((n) => n.ready)
        .map((n) => (
          <NodeDisk
            key={n.id}
            node={n}
            several={view.nodes.length > 1}
            use={metrics?.nodes[n.id]}
            saves={report?.shelves.find((s) => s.node === n.id)?.size ?? 0}
          />
        ))}
    </section>
  )
}

function NodeDisk({
  node,
  several,
  use,
  saves,
}: {
  node: View['nodes'][number]
  several: boolean
  use: { diskUsed: number; diskTotal: number } | undefined
  saves: number
}) {
  const waste = useQuery({
    queryKey: ['waste', node.id],
    staleTime: 300_000,
    queryFn: () => unwrap(api.GET('/api/nodes/{node}/waste', { params: { path: { node: node.id } } })),
  })
  if (!use?.diskTotal) return null
  const space = waste.data?.space
  const parts: [string, number, string][] = [
    ['Volumes', space?.volumes ?? 0, '#5CC3F2'],
    ['Sauvegardes', saves, '#6FE0A8'],
    ['Images', space?.images ?? 0, '#F5BE3D'],
    ['Cache de construction', space?.cache ?? 0, '#B79CF0'],
  ]
  const rest = Math.max(0, use.diskUsed - parts.reduce((n, [, x]) => n + x, 0))
  const all: typeof parts = [...parts, [space ? 'Système et le reste' : 'Utilisé', rest, '#8A92A3']]
  return (
    <div className="disk">
      <p>
        {several && <b>{node.name} : </b>}
        {bytes(use.diskUsed)} utilisés sur {bytes(use.diskTotal)}
        {waste.isPending && <span className="mute"> Calcul de la répartition.</span>}
      </p>
      <div className="disk-bar" aria-hidden="true">
        {all.map(([name, size, color]) => (
          <i key={name} style={{ width: `${(100 * size) / use.diskTotal}%`, background: color }} />
        ))}
      </div>
      <ul>
        {all
          .filter(([, size]) => size > 0)
          .map(([name, size, color]) => (
            <li key={name}>
              <Dot color={color} /> {name} <span className="mute">{bytes(size)}</span>
            </li>
          ))}
        <li>
          Libre <span className="mute">{bytes(use.diskTotal - use.diskUsed)}</span>
        </li>
      </ul>
    </div>
  )
}

function PlanDialog({
  report,
  rows,
  onClose,
  onSaved,
}: {
  report: Report
  rows: Row[]
  onClose: () => void
  onSaved: () => void
}) {
  const { plan } = report
  const [nightly, setNightly] = useState(true)
  const [hour, setHour] = useState(plan.nightly ? plan.hour : 3)
  const [keep, setKeep] = useState(String(plan.keep))
  const [every, setEvery] = useState<Every>(plan.every || 24)
  const [skip, setSkip] = useState<Target[]>(plan.skip)
  const list = rows.filter((v) => !v.gone && v.driver === 'local' && !anonymous(v.name) && !isOwn(v))
  const run = useSensitive({
    action: () =>
      unwrap(
        api.PUT('/api/backups/plan', {
          body: {
            nightly,
            hour,
            every,
            keep: Number(keep),
            skip,
            zone: Intl.DateTimeFormat().resolvedOptions().timeZone,
          },
        }),
      ),
    onDone: onSaved,
  })
  return (
    <Dialog
      title="Sauvegarde automatique"
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending}>
          {run.pending ? 'En cours' : 'Enregistrer'}
        </button>
      }
    >
      <label className="check">
        <input type="checkbox" checked={nightly} onChange={(e) => setNightly(e.target.checked)} />
        <span>Sauvegarder à heure fixe</span>
      </label>
      {nightly && (
        <>
          <div className="field">
            <label htmlFor="rythme">Rythme</label>
            <select id="rythme" value={every} onChange={(e) => setEvery(Number(e.target.value) as Every)}>
              <option value={6}>Toutes les 6 heures</option>
              <option value={12}>Toutes les 12 heures</option>
              <option value={24}>Chaque nuit</option>
              <option value={168}>Chaque dimanche</option>
            </select>
          </div>
          <div className="pair">
            <div className="field">
              <label htmlFor="heure">{every < 24 ? 'À partir de' : 'Heure'}</label>
              <select id="heure" value={hour} onChange={(e) => setHour(Number(e.target.value))}>
                {Array.from({ length: 24 }, (_, h) => (
                  <option key={h} value={h}>
                    {h} h
                  </option>
                ))}
              </select>
            </div>
            <Field
              label="Jours gardés"
              type="number"
              min={1}
              max={365}
              required
              value={keep}
              onChange={(e) => setKeep(e.target.value)}
            />
          </div>
          <p className="mute">S’y ajoutent une copie par semaine pendant 4 semaines et une par mois pendant 6 mois.</p>
          <fieldset className="checks">
            <legend>Volumes copiés</legend>
            {list.map((v) => (
              <label key={v.node + v.name} className="check">
                <input
                  type="checkbox"
                  checked={!skip.some((t) => same(t, v))}
                  onChange={(e) => setSkip((s) => (e.target.checked ? s.filter((t) => !same(t, v)) : [...s, only(v)]))}
                />
                <span className="mono">{v.name}</span>
              </label>
            ))}
          </fieldset>
          <FreezeNote />
        </>
      )}
      {run.identity}
    </Dialog>
  )
}

const FreezeNote = () => (
  <div className="note calm">
    <p>
      Pour que la copie soit cohérente, chaque service est mis en pause à la fin, quelques secondes en général et 20 au
      plus. Nginx Proxy Manager n’est jamais mis en pause.
    </p>
  </div>
)

function StartDialog({
  view,
  report,
  rows,
  target,
  onClose,
}: {
  view: View
  report: Report
  rows: Row[]
  target?: Row
  onClose: () => void
}) {
  const list = target ? [target] : rows.filter((v) => inNight(v, report))
  const paused = view.services.filter(
    (s) => s.running > 0 && !isProxy(s) && list.some((v) => usersOf(view, v).includes(s)),
  )
  const run = useSensitive({
    action: () => unwrap(api.POST('/api/backups', { body: { volumes: list.map(only) } })),
    onDone: onClose,
  })
  return (
    <Dialog
      title={target ? `Sauvegarder ${target.name}` : 'Sauvegarder maintenant'}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending || list.length === 0}>
          {run.pending ? 'En cours' : 'Sauvegarder'}
        </button>
      }
    >
      {!target && <p>{list.length > 0 ? `${plural(list.length, 'volume')} à copier.` : 'Aucun volume à copier.'}</p>}
      {paused.length > 0 && (
        <>
          <p>Services mis en pause un court instant : {paused.map((s) => s.name).join(', ')}.</p>
          <FreezeNote />
        </>
      )}
      {run.identity}
    </Dialog>
  )
}

function CopiesDialog({
  view,
  report,
  row,
  refresh,
  onClose,
}: {
  view: View
  report: Report
  row: Row
  refresh: () => void
  onClose: () => void
}) {
  const [act, setAct] = useState<{ kind: 'restore' | 'drop' | 'start'; copy?: Snapshot }>()
  const done = () => {
    setAct(undefined)
    refresh()
    onClose()
  }
  const back = () => setAct(undefined)
  if (act?.kind === 'start') return <StartDialog view={view} report={report} rows={[]} target={row} onClose={done} />
  if (act?.copy) return <CopyDialog view={view} row={row} copy={act.copy} kind={act.kind} onBack={back} onDone={done} />
  return (
    <Dialog
      title={`Sauvegardes de ${row.name}`}
      onClose={onClose}
      onSubmit={() => setAct({ kind: 'start' })}
      cancel="Fermer"
      actions={
        !row.gone && (
          <button type="submit" className="btn main" disabled={report.work !== undefined}>
            Sauvegarder maintenant
          </button>
        )
      }
    >
      {row.copies.length === 0 && <p className="mute">Aucune copie de ce volume.</p>}
      {report.work && <p className="mute">Une opération est en cours. Attendez sa fin pour restaurer ou supprimer.</p>}
      <div>
        {row.copies.map((c) => (
          <div key={c.id} className="entry">
            <span>
              {dateTime(c.at)}
              <small className="mute">
                {bytes(c.size)}
                {c.before && ', faite avant une restauration'}
              </small>
            </span>
            <span className="acts">
              <button
                type="button"
                className="btn small"
                disabled={report.work !== undefined}
                onClick={() => setAct({ kind: 'restore', copy: c })}
              >
                Restaurer
              </button>
              <button
                type="button"
                className="btn small alert"
                disabled={report.work !== undefined}
                onClick={() => setAct({ kind: 'drop', copy: c })}
              >
                Supprimer
              </button>
            </span>
          </div>
        ))}
      </div>
    </Dialog>
  )
}

function CopyDialog({
  view,
  row,
  copy,
  kind,
  onBack,
  onDone,
}: {
  view: View
  row: Row
  copy: Snapshot
  kind: 'restore' | 'drop' | 'start'
  onBack: () => void
  onDone: () => void
}) {
  const volume = only(row)
  const restoring = kind === 'restore'
  const stopped = usersOf(view, row).filter((s) => s.desired > 0)
  const run = useSensitive({
    action: () =>
      restoring
        ? unwrap(api.POST('/api/backups/restore', { body: { volume, snapshot: copy.id } }))
        : unwrap(api.POST('/api/backups/drop', { body: { volume, snapshots: [copy.id] } })),
    onDone,
  })
  let text: ReactNode = <p>La copie du {dateTime(copy.at)} sera effacée. Le volume lui-même n’est pas touché.</p>
  if (restoring)
    text = (
      <>
        <p>
          <span className="mono">{row.name}</span> reviendra à son état du {dateTime(copy.at)}. Tout ce qui a été écrit
          depuis sera remplacé.
        </p>
        <div className={stopped.length > 0 ? 'note' : 'note calm'}>
          {stopped.length > 0 && (
            <p>
              <b>{stopped.map((s) => s.name).join(', ')}</b> {stopped.length > 1 ? 'seront arrêtés' : 'sera arrêté'}{' '}
              pendant la restauration, puis {stopped.length > 1 ? 'redémarrés' : 'redémarré'}.
            </p>
          )}
          {!row.gone && <p>L’état actuel est copié d’abord : vous pourrez y revenir.</p>}
          {row.gone && <p>Le volume sera recréé.</p>}
        </div>
      </>
    )
  return (
    <Dialog
      title={restoring ? 'Restaurer ce volume' : 'Supprimer cette copie'}
      onClose={onBack}
      onSubmit={run.submit}
      cancel="Retour"
      actions={
        <button type="submit" className="btn danger" disabled={run.pending}>
          {run.pending ? 'En cours' : restoring ? 'Restaurer' : 'Supprimer'}
        </button>
      }
    >
      {text}
      {run.identity}
    </Dialog>
  )
}

function KeyDialog({ onClose }: { onClose: () => void }) {
  const [key, setKey] = useState('')
  const run = useSensitive({
    action: async () => setKey((await unwrap(api.POST('/api/backups/key'))).key),
    onDone: () => {},
  })
  const asked = useRef(false)
  useEffect(() => {
    if (!asked.current) run.submit()
    asked.current = true
  })
  return (
    <Dialog
      title="Clé des sauvegardes"
      onClose={onClose}
      onSubmit={key ? onClose : run.submit}
      cancel="Fermer"
      actions={
        !key && (
          <button type="submit" className="btn main" disabled={run.pending}>
            {run.pending ? 'En cours' : 'Afficher la clé'}
          </button>
        )
      }
    >
      {key && (
        <>
          <p className="code">{key}</p>
          <p>
            <b>Gardez-la hors de ce serveur.</b> Les copies sont chiffrées : si Nexora est perdu, elles sont illisibles
            sans cette clé.
          </p>
          <p className="mute">Pour lire les copies sans Nexora, lancez cette commande sur le serveur :</p>
          <p className="code">
            docker run --rm -it -v /var/lib/nexora/save/volumes:/repo restic/restic -r /repo snapshots
          </p>
        </>
      )}
      {run.identity}
    </Dialog>
  )
}

function AdoptDialog({ onClose }: { onClose: () => void }) {
  const [key, setKey] = useState('')
  const run = useSensitive({
    action: () => unwrap(api.PUT('/api/backups/key', { body: { key: key.trim() } })),
    onDone: onClose,
  })
  return (
    <Dialog
      title="Reprendre des sauvegardes"
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending}>
          {run.pending ? 'Vérification' : 'Vérifier et garder'}
        </button>
      }
    >
      <Field
        label="Clé de l’installation précédente"
        required
        autoComplete="off"
        spellCheck={false}
        value={key}
        onChange={(e) => setKey(e.target.value)}
      />
      {run.identity}
    </Dialog>
  )
}
