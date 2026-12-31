import { useQuery } from '@tanstack/react-query'
import { getRouteApi, Link, useNavigate } from '@tanstack/react-router'
import { type ReactNode, useDeferredValue, useId, useState } from 'react'
import { api, messageOf, type Service, unwrap, type View } from '../api/client'
import { useLive } from '../api/live'
import {
  adviceFor,
  changesOf,
  type Draft,
  emptyDraft,
  type File,
  type Form,
  fullName,
  inKube,
  joinCommand,
  moveForm,
  parseEnv,
  type Row,
  reachable,
  row,
  sourceOf,
  splitCommand,
  splitImage,
  toDraft,
  toForm,
} from '../lib/draft'
import { plural } from '../lib/format'
import { isKube, isOwn, published, spaceOf } from '../lib/infra'
import { Combo } from '../ui/Combo'
import { Icon } from '../ui/Icon'
import { Dialog, Failure, Field, Page, ServiceLogo } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'
import { Health, Reserve, Rights } from './fine'

const route = getRouteApi('/app/service')

/** Crée un service, ou modifie celui de l'adresse. */
export function Editor() {
  const { id, stack, kube } = route.useSearch()
  const view = useLive((s) => s.view)
  const current = useQuery({
    queryKey: ['draft', id],
    enabled: !!id,
    gcTime: 0,
    staleTime: Number.POSITIVE_INFINITY,
    queryFn: () => unwrap(api.GET('/api/services/{id}/draft', { params: { path: { id: id ?? '' } } })),
  })
  if (!view) return null
  if (id && !current.data)
    return (
      <Page title="Modifier un service" intro={current.isError ? '' : 'Lecture des réglages.'}>
        <Failure>{current.isError && messageOf(current.error)}</Failure>
      </Page>
    )
  // Kubernetes est proposé d'abord, dès qu'un cluster est relié. Le choix reste ouvert.
  const linked = view.orchestrators.some((o) => o.kind === 'kubernetes')
  const first =
    linked && (kube || !stack)
      ? { ...toDraft(moveForm(toForm(emptyDraft()), 'kubernetes')), stack: stack ?? '' }
      : emptyDraft(stack)
  return <Sheet key={id ?? 'nouveau'} view={view} id={id} start={current.data ?? first} choice={linked && !id} />
}

function Sheet({ view, id, start, choice }: { view: View; id?: string; start: Draft; choice: boolean }) {
  const navigate = useNavigate()
  const [form, setForm] = useState<Form>(() => toForm(start))
  const [review, setReview] = useState(false)
  const set = (part: Partial<Form>) => setForm((f) => ({ ...f, ...part }))
  const draft = toDraft(form)
  const networkName = (n: string) => view.networks.find((x) => x.id === n)?.name ?? n
  const kube = inKube(draft)
  const changes = changesOf(id ? start : emptyDraft(), draft, networkName)
  const name = fullName(draft)
  const title = id ? `Modifier ${name}` : 'Créer un service'
  const back = id ? { service: id } : {}
  return (
    <>
      <form
        className="editor"
        onSubmit={(e) => {
          e.preventDefault()
          setReview(true)
        }}
      >
        <Page
          title={title}
          intro={
            id
              ? 'Rien n’est appliqué avant votre confirmation. Les réglages que Nexora n’affiche pas sont gardés.'
              : `Le service sera créé dans ${kube ? 'Kubernetes' : 'Docker Swarm'}. Rien n’est appliqué avant votre confirmation.`
          }
        >
          {choice && (
            <fieldset className="checks ways where">
              <legend>Où le lancer</legend>
              {(
                [
                  ['kubernetes', 'Kubernetes', 'Mises à jour sans coupure, retour aux versions précédentes'],
                  ['swarm', 'Docker Swarm', 'À côté de vos services Swarm, sur leurs réseaux'],
                ] as const
              ).map(([kind, title, text]) => (
                <label key={kind} className="check">
                  <input
                    type="radio"
                    name="ou"
                    checked={kube === (kind === 'kubernetes')}
                    onChange={() => setForm((f) => moveForm(f, kind))}
                  />
                  <span>
                    {title}
                    <small className="mute">{text}</small>
                  </span>
                </label>
              ))}
            </fieldset>
          )}
          <Identity view={view} form={form} set={set} fixed={!!id} />
          <Ports form={form} set={set} view={view} own={id} />
          <Variables form={form} set={set} view={view} />
          <Volumes form={form} set={set} view={view} />
          {!kube && <Networks form={form} set={set} view={view} />}
          <Files
            title="Secrets"
            intro="Un secret arrive dans un fichier que l’application lit. Sa valeur ne peut plus être relue ensuite."
            add="Ajouter un secret"
            rows={form.secrets}
            onChange={(secrets) => set({ secrets })}
            known={reachable(
              view.secrets.filter((x) => !isOwn(x)),
              draft,
            )}
            kube={kube}
            path={(n) => `/run/secrets/${n}`}
            masked
          />
          <Files
            title="Fichiers de configuration"
            intro={`Un fichier posé dans le conteneur, lisible dans ${kube ? 'Kubernetes' : 'Docker'}. N’y mettez pas de mot de passe.`}
            add="Ajouter un fichier"
            rows={form.configs}
            onChange={(configs) => set({ configs })}
            known={reachable(
              view.configs.filter((x) => !isOwn(x)),
              draft,
            )}
            kube={kube}
            path={(n) => `/etc/${n}`}
          />
          <Running form={form} set={set} start={start} />
          <Block
            title="Santé"
            intro="Une vérification régulière dit si le service marche, pas seulement s’il est lancé."
          >
            <Health key={form.orchestrator} form={form} set={set} start={start} />
          </Block>
          <Block title="Droits" intro="Moins le service a de droits, moins une faille a de conséquences.">
            <Rights form={form} set={set} />
          </Block>
        </Page>
        <aside>
          <Advices view={view} form={form} setForm={setForm} />
          <div className="send">
            <span className="mute">{changes.length ? plural(changes.length, 'changement') : 'Aucun changement'}</span>
            <Link to="/" search={back} className="btn">
              Annuler
            </Link>
            <button type="submit" className="btn main" disabled={changes.length === 0}>
              {id ? 'Voir les changements' : 'Vérifier et créer'}
            </button>
          </div>
        </aside>
      </form>
      {review && (
        <Review
          id={id}
          draft={draft}
          changes={changes}
          alerts={adviceFor(form, view)
            .filter((a) => a.tone === 'bad')
            .map((a) => a.title)}
          onClose={() => setReview(false)}
          onDone={(made) => navigate({ to: '/', search: { service: made } })}
        />
      )}
    </>
  )
}

export function Review({
  id,
  draft,
  changes,
  alerts,
  onClose,
  onDone,
}: {
  id?: string
  draft: Draft
  changes: ReturnType<typeof changesOf>
  alerts: string[]
  onClose: () => void
  onDone: (id: string) => void
}) {
  const name = fullName(draft)
  const kube = inKube(draft)
  const spaces =
    useLive((s) => s.view)
      ?.services.filter(isKube)
      .map(spaceOf) ?? []
  const run = useSensitive({
    action: async () => {
      if (id) {
        await unwrap(api.PUT('/api/services/{id}', { params: { path: { id } }, body: draft }))
        return onDone(id)
      }
      const made = await unwrap(api.POST('/api/services', { body: draft }))
      onDone(made.id)
    },
    onDone: () => {},
  })
  const file = useQuery({
    queryKey: ['preview', id, draft],
    enabled: !!draft.file && !!id,
    gcTime: 0,
    retry: false,
    queryFn: () => unwrap(api.POST('/api/services/{id}/preview', { params: { path: { id: id ?? '' } }, body: draft })),
  })
  return (
    <Dialog
      title={id ? `Appliquer à ${name}` : `Créer ${name}`}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending || (!!draft.file && !file.isSuccess)}>
          {run.pending ? 'En cours' : id ? 'Appliquer' : 'Créer le service'}
        </button>
      }
    >
      {alerts.length > 0 && (
        <div className="failure">
          <b>À vérifier avant de continuer</b>
          {alerts.map((a) => (
            <p key={a}>{a}</p>
          ))}
        </div>
      )}
      <ul className="diff">
        {changes.map((c) => (
          <li key={c.label + c.after}>
            <b>{c.label}</b>
            {c.before !== undefined && id && <del>{c.before || 'vide'}</del>}
            {c.after !== undefined && <ins>{c.after || 'vide'}</ins>}
          </li>
        ))}
      </ul>
      {draft.file && (
        <>
          <h3 className="mono">{draft.file.path}</h3>
          {file.isPending && <p className="mute">Vérification du fichier par Docker Compose.</p>}
          <Failure>{file.isError && messageOf(file.error)}</Failure>
          {file.data && file.data.lines.length > 0 && (
            <pre className="diff-lines">
              {file.data.lines.map((l, i) => (
                <span key={i} className={l.kind}>
                  {l.kind === 'gap' ? '…' : `${{ old: '-', new: '+', same: ' ' }[l.kind]} ${l.text}`}
                </span>
              ))}
            </pre>
          )}
          {file.data?.lines.length === 0 && <p className="mute">Le fichier ne change pas.</p>}
          {file.data?.notes.map((n) => (
            <p key={n} className="warn">
              {n}
            </p>
          ))}
          <p className="mute">
            Une copie de l’ancien fichier est gardée dans /var/lib/nexora/save/compose. Le service est coupé quelques
            secondes. S’il ne repart pas, Nexora remet l’ancien fichier et l’ancien service.
          </p>
        </>
      )}
      {id && kube && (
        <p className="mute">
          {changes.every((c) => c.label === 'Répliques')
            ? 'Kubernetes change le nombre de copies sans relancer les autres.'
            : changes.every((c) => c.label.startsWith('Port'))
              ? 'Seule l’adresse du service change. Il n’est pas relancé.'
              : draft.startFirst
                ? 'Kubernetes démarre la nouvelle copie, attend qu’elle réponde, puis arrête l’ancienne. Si elle ne démarre pas, l’ancienne reste en service.'
                : 'Kubernetes arrête l’ancienne copie avant de lancer la nouvelle : le service sera coupé quelques secondes.'}
        </p>
      )}
      {!id && kube && draft.stack && !spaces.includes(draft.stack) && (
        <p className="mute">L’espace de noms {draft.stack} sera créé.</p>
      )}
      {id && !kube && !draft.file && (
        <p className="mute">
          {changes.every((c) => c.label === 'Répliques')
            ? 'Swarm change le nombre de copies sans relancer les autres.'
            : draft.startFirst && !draft.ports.some((p) => p.mode === 'host')
              ? 'Swarm démarre la nouvelle copie avant d’arrêter l’ancienne.'
              : 'Swarm arrête l’ancienne copie avant de lancer la nouvelle : le service sera coupé quelques secondes.'}
          {draft.stack &&
            ' Votre fichier de stack n’est pas modifié. Si un redéploiement annule ces changements, Nexora vous proposera de les remettre.'}
        </p>
      )}
      {run.identity}
    </Dialog>
  )
}

function Advices({ view, form, setForm }: { view: View; form: Form; setForm: (f: (x: Form) => Form) => void }) {
  const list = adviceFor(useDeferredValue(form), view)
  return (
    <section className="advices" aria-label="Conseils">
      <h2>Conseils</h2>
      {!form.image && <p className="mute">Choisissez une image. Les conseils s’adaptent à ce que vous réglez.</p>}
      {form.image && list.length === 0 && <p className="state good">Rien à signaler</p>}
      {list.map((a) => (
        <div key={a.id} className={`advice ${a.tone}`}>
          <b>{a.title}</b>
          <p>{a.text}</p>
          {a.fix && (
            <button type="button" className="btn small" onClick={() => a.fix && setForm(a.fix.apply)}>
              {a.fix.label}
            </button>
          )}
        </div>
      ))}
    </section>
  )
}

export type Part = { form: Form; set: (p: Partial<Form>) => void }

const Block = ({ title, intro, children }: { title: string; intro?: string; children: ReactNode }) => (
  <section className="block">
    <h2>{title}</h2>
    {intro && <p className="mute">{intro}</p>}
    {children}
  </section>
)

const Drop = ({ label, onClick }: { label: string; onClick: () => void }) => (
  <button type="button" className="icon" aria-label={label} title={label} onClick={onClick}>
    <Icon name="close" />
  </button>
)

/** La version de l'image, à choisir parmi celles du registre. */
export function VersionPicker({ form, set }: Part) {
  const { repo, tag } = splitImage(form.image)
  const [asked, setAsked] = useState('')
  const versions = useQuery({
    queryKey: ['versions', asked],
    enabled: !!asked,
    staleTime: 5 * 60_000,
    retry: false,
    queryFn: () => unwrap(api.GET('/api/images/versions', { params: { query: { image: asked } } })),
  })
  const mine = asked === repo.trim()
  const note = !repo
    ? 'Écrivez d’abord le nom de l’image.'
    : versions.isFetching
      ? 'Lecture du registre.'
      : versions.isError && mine
        ? messageOf(versions.error)
        : versions.data?.partial
          ? 'Le registre en a d’autres : écrivez la version si elle manque.'
          : undefined
  return (
    <Combo
      label="Version"
      placeholder="latest"
      value={tag}
      options={mine ? (versions.data?.versions ?? []) : []}
      note={note}
      onOpen={() => setAsked(repo.trim())}
      onChange={(v) => set({ image: v ? `${repo}:${v.trim()}` : repo })}
    />
  )
}

function Identity({ view, form, set, fixed }: Part & { view: View; fixed: boolean }) {
  const { repo } = splitImage(form.image)
  const kube = inKube(form)
  const stacks = [
    ...new Set(
      view.services
        .filter((s) => s.orchestrator === (kube ? 'kubernetes' : 'swarm') && !isOwn(s))
        .map((s) => (kube ? spaceOf(s) : s.stack)),
    ),
  ]
  // Kubernetes n'accepte que des minuscules, des chiffres et des tirets.
  const named = kube
    ? { pattern: '[a-z]([a-z0-9\\-]*[a-z0-9])?', title: 'Minuscules, chiffres et tirets' }
    : { pattern: '[a-zA-Z0-9]([a-zA-Z0-9_\\-]*[a-zA-Z0-9])?', title: 'Lettres sans accent, chiffres et tirets' }
  const images = [...new Set(view.services.filter((s) => !isOwn(s)).map((s) => splitImage(s.image).repo))].sort()
  const preview = { image: form.image, shortName: form.name || repo.split('/').at(-1) || '?' } as Service
  return (
    <Block title="Service">
      <div className="identity">
        <ServiceLogo service={preview} size={64} />
        <Combo
          label="Image"
          required
          placeholder="nginx, ghcr.io/moi/app"
          value={repo}
          options={images}
          onChange={(v) => {
            // Une image collée avec sa version remplit les deux champs.
            const next = splitImage(v)
            const { tag } = splitImage(form.image)
            set({ image: next.tag || v.endsWith(':') ? v : tag ? `${v}:${tag}` : v })
          }}
        />
        <VersionPicker form={form} set={set} />
      </div>
      {fixed ? (
        <label className="check">
          <input type="checkbox" checked={form.refresh} onChange={(e) => set({ refresh: e.target.checked })} />
          Reprendre la dernière image publiée sous cette version
        </label>
      ) : (
        <div className="two">
          <Field
            label="Nom"
            required
            maxLength={63}
            {...named}
            value={form.name}
            onChange={(e) => set({ name: e.target.value })}
            hint={(form.stack || kube) && form.name ? `Nom complet : ${fullName(form)}` : undefined}
          />
          <Combo
            label={kube ? 'Espace de noms' : 'Stack (facultatif)'}
            maxLength={40}
            placeholder={kube ? 'default' : undefined}
            {...named}
            value={form.stack}
            options={stacks.filter(Boolean).sort()}
            hint={
              form.stack && !stacks.includes(form.stack)
                ? `${kube ? 'Nouvel espace, créé' : 'Nouvelle stack, créée'} avec ce service`
                : `Choisissez ${kube ? 'un espace' : 'une stack'}, ou écrivez un nouveau nom`
            }
            onChange={(stack) => set({ stack })}
          />
        </div>
      )}
      {form.mode === 'global' && fixed ? (
        <p className="mute">Une réplique sur chaque serveur.</p>
      ) : (
        <div className="two">
          {!fixed && (
            <Choice
              label="Répartition"
              value={form.mode}
              onChange={(mode) => set({ mode: mode as Form['mode'] })}
              options={[
                ['replicated', 'Nombre de répliques au choix'],
                ['global', 'Une réplique par serveur'],
              ]}
            />
          )}
          {(form.mode === 'replicated' || form.mode === 'stateful') && (
            <Field
              label="Répliques"
              type="number"
              min={0}
              max={500}
              required
              value={form.replicas}
              onChange={(e) => set({ replicas: Number(e.target.value) })}
            />
          )}
        </div>
      )}
    </Block>
  )
}

export function Choice({
  label,
  value,
  options,
  onChange,
  bare,
}: {
  label: string
  value: string
  options: [string, string][]
  onChange: (v: string) => void
  bare?: boolean
}) {
  const id = useId()
  const select = (
    <select id={id} aria-label={bare ? label : undefined} value={value} onChange={(e) => onChange(e.target.value)}>
      {options.map(([v, text]) => (
        <option key={v} value={v}>
          {text}
        </option>
      ))}
    </select>
  )
  if (bare) return select
  return (
    <div className="field">
      <label htmlFor={id}>{label}</label>
      {select}
    </div>
  )
}

/** Remplace une ligne d'une liste, ou la retire. */
function edit<T>(rows: Row<T>[], k: number, part?: Partial<T>): Row<T>[] {
  return part ? rows.map((r) => (r.k === k ? { ...r, ...part } : r)) : rows.filter((r) => r.k !== k)
}

export function Ports({ form, set, view, own }: Part & { view: View; own?: string }) {
  const kube = inKube(form)
  const mode = form.ports[0]?.mode ?? 'cluster'
  const change = (k: number, p?: Partial<Form['ports'][number]>) => set({ ports: edit(form.ports, k, p) })
  const taken = (n: number, protocol: string) =>
    n > 0 &&
    view.services.find((s) => s.id !== own && published(s).some((p) => p.published === n && p.protocol === protocol))
  return (
    <Block
      title={kube ? 'Ports' : 'Ports ouverts'}
      intro={
        kube
          ? 'Les ports où l’application écoute. Kubernetes leur donne une adresse fixe, que NPM peut aussi joindre.'
          : 'Un port ouvert est joignable depuis Internet. Entre services, un réseau commun suffit.'
      }
    >
      {kube && form.ports.length > 0 && (
        <Choice
          label="Joignables depuis"
          value={mode}
          onChange={(v) => set({ ports: form.ports.map((p) => ({ ...p, published: 0, mode: v as 'cluster' })) })}
          options={[
            ['cluster', 'Ce serveur seulement : Kubernetes, NPM et vos autres services'],
            ['node', 'Internet, sur un port entre 30000 et 32767'],
            ['balancer', 'Internet, sur le port de votre choix'],
          ]}
        />
      )}
      {form.ports.map((p) => {
        const other = mode === 'cluster' && kube ? undefined : taken(p.published || (kube ? p.target : 0), p.protocol)
        return (
          <div key={p.k} className="line ports">
            <Field
              label={kube && mode === 'cluster' ? 'Port de l’adresse' : 'Port du serveur'}
              type="number"
              min={kube && mode === 'node' ? 30000 : 0}
              max={kube && mode === 'node' ? 32767 : 65535}
              value={p.published || ''}
              placeholder={kube && mode !== 'node' ? 'le même' : 'au choix'}
              onChange={(e) => change(p.k, { published: Number(e.target.value) })}
            />
            <Field
              label="Port de l’application"
              type="number"
              min={1}
              max={65535}
              required
              value={p.target || ''}
              onChange={(e) => change(p.k, { target: Number(e.target.value) })}
            />
            <Choice
              label="Protocole"
              value={p.protocol}
              onChange={(v) => change(p.k, { protocol: v as 'tcp' })}
              options={[
                ['tcp', 'TCP'],
                ['udp', 'UDP'],
                ...(p.protocol === 'sctp' ? ([['sctp', 'SCTP']] as [string, string][]) : []),
              ]}
            />
            <Drop label="Retirer ce port" onClick={() => change(p.k)} />
            {other && (
              <p className="bad">
                {other.name} utilise déjà le port {p.published || p.target}.
              </p>
            )}
          </div>
        )
      })}
      <button
        type="button"
        className="btn small"
        onClick={() =>
          set({
            ports: [
              ...form.ports,
              row({ target: 0, published: 0, protocol: 'tcp', mode: kube ? (mode as 'cluster') : 'ingress' }),
            ],
          })
        }
      >
        {kube ? 'Ajouter un port' : 'Ouvrir un port'}
      </button>
    </Block>
  )
}

export function Variables({ form, set, view }: Part & { view: View }) {
  const kube = inKube(form)
  // Un secret à créer avec le service peut déjà servir à ses variables.
  const entries = [
    ...reachable(view.secrets, form).flatMap((x) => (x.keys ?? []).map((k) => `${x.name}/${k}`)),
    ...form.secrets.filter((x) => x.value && x.name).map((x) => `${x.name}/${x.key || x.path.split('/').at(-1)}`),
  ]
  const change = (k: number, p?: Partial<Form['env'][number]>) => set({ env: edit(form.env, k, p) })
  const paste = (k: number) => (e: React.ClipboardEvent) => {
    const found = parseEnv(e.clipboardData.getData('text'))
    if (found.length === 0) return
    e.preventDefault()
    // Une variable collée remplace celle du même nom.
    const names = new Set(found.map((x) => x.name))
    set({ env: [...form.env.filter((x) => x.k !== k && !names.has(x.name)), ...found.map(row)] })
  }
  return (
    <Block title="Variables" intro="Collez un fichier .env dans un champ « Nom » pour tout ajouter d’un coup.">
      {form.env.map((e) => (
        <div key={e.k} className="line env">
          <input
            aria-label="Nom de la variable"
            placeholder="Nom"
            className="mono"
            spellCheck={false}
            autoComplete="off"
            value={e.name}
            readOnly={e.hidden}
            onPaste={paste(e.k)}
            onChange={(x) => change(e.k, { name: x.target.value })}
          />
          {e.hidden ? (
            <span className="kept">
              <span className="mute">{e.from ? sourceOf(e.from) : 'Valeur masquée, gardée telle quelle'}</span>
              <button
                type="button"
                className="link"
                onClick={() => change(e.k, { hidden: false, value: '', from: undefined })}
              >
                Remplacer
              </button>
            </span>
          ) : e.from !== undefined ? (
            <Combo
              label="Secret et entrée"
              hidden
              required
              placeholder="Choisir un secret et son entrée"
              value={e.from.replace(/^secret:/, '')}
              options={entries}
              onChange={(v) => change(e.k, { from: `secret:${v}` })}
            />
          ) : (
            <input
              aria-label={`Valeur de ${e.name || 'la variable'}`}
              placeholder="Valeur"
              className="mono"
              spellCheck={false}
              autoComplete="off"
              value={e.value}
              onChange={(x) => change(e.k, { value: x.target.value })}
            />
          )}
          <Drop label={`Retirer ${e.name || 'cette variable'}`} onClick={() => change(e.k)} />
        </div>
      ))}
      <button
        type="button"
        className="btn small"
        onClick={() => set({ env: [...form.env, row({ name: '', value: '', hidden: false })] })}
      >
        Ajouter une variable
      </button>
      {kube && entries.length > 0 && (
        <button
          type="button"
          className="btn small"
          onClick={() => set({ env: [...form.env, row({ name: '', value: '', hidden: false, from: 'secret:' })] })}
        >
          Ajouter depuis un secret
        </button>
      )}
    </Block>
  )
}

export function Volumes({ form, set, view }: Part & { view: View }) {
  const change = (k: number, p?: Partial<Form['mounts'][number]>) => set({ mounts: edit(form.mounts, k, p) })
  const kube = inKube(form)
  const known = [...new Set(reachable(view.volumes, form).map((v) => v.name))].filter(
    (n) => !/^[0-9a-f]{64}$/.test(n) && !isOwn({ name: n, stack: '' }),
  )
  const add = (type: string) =>
    set({
      mounts: [...form.mounts, row({ type, source: '', target: '', readOnly: false })],
      // Un nouveau service avec des données n'a pas deux versions à la fois.
      startFirst: kube && !form.version ? false : form.startFirst,
    })
  const labels: Record<string, string> = { volume: 'Volume', bind: 'Dossier du serveur', tmpfs: 'Mémoire' }
  return (
    <Block title="Volumes" intro="Ce qui n’est pas dans un volume disparaît à chaque relance.">
      {form.mounts.map((m) => (
        <div key={m.k} className="line mounts">
          {m.type === 'volume' ? (
            <Combo
              label="Volume"
              value={m.source}
              options={known}
              hint={m.source && form.mode !== 'stateful' && !known.includes(m.source) ? 'Nouveau volume' : undefined}
              onChange={(source) =>
                change(m.k, {
                  source: kube && !known.includes(source) ? source.toLowerCase().replace(/[^a-z0-9.-]/g, '-') : source,
                })
              }
            />
          ) : (
            <Field
              label={labels[m.type] ?? m.type}
              value={m.source}
              readOnly={m.type !== 'bind'}
              placeholder={m.type === 'bind' ? '/srv/donnees' : ''}
              required={m.type === 'bind'}
              onChange={(e) => change(m.k, { source: e.target.value })}
            />
          )}
          <Field
            label="Chemin dans le conteneur"
            required
            pattern="/.*"
            title="Un chemin complet, qui commence par /"
            placeholder="/data"
            value={m.target}
            onChange={(e) => change(m.k, { target: e.target.value })}
          />
          <label className="check">
            <input type="checkbox" checked={m.readOnly} onChange={(e) => change(m.k, { readOnly: e.target.checked })} />
            Lecture seule
          </label>
          <Drop label="Retirer ce volume" onClick={() => change(m.k)} />
        </div>
      ))}
      <div className="acts">
        <button type="button" className="btn small" onClick={() => add('volume')}>
          Ajouter un volume
        </button>
        <button type="button" className="btn small" onClick={() => add('bind')}>
          Ajouter un dossier du serveur
        </button>
        {!form.file && (
          <button type="button" className="btn small" onClick={() => add('tmpfs')}>
            Ajouter un dossier en mémoire
          </button>
        )}
      </div>
    </Block>
  )
}

function Networks({ form, set, view }: Part & { view: View }) {
  const list = view.networks.filter((n) => n.scope === 'swarm' && !n.ingress && !isOwn(n))
  const known = new Set(view.networks.map((n) => n.name))
  const suggested = form.stack ? `${form.stack}_default` : form.name ? `${form.name}_reseau` : 'reseau'
  const [creating, setCreating] = useState(false)
  let free = suggested
  for (let i = 2; known.has(free); i++) free = `${suggested}_${i}`
  return (
    <Block title="Réseaux" intro="Le service pourra parler à ceux qui partagent un réseau avec lui.">
      <div className="checks">
        {list.map((n) => {
          const members = view.services.filter((s) => s.networks.includes(n.id)).map((s) => s.name)
          return (
            <label key={n.id} className="check">
              <input
                type="checkbox"
                checked={form.networks.includes(n.id)}
                onChange={(e) =>
                  set({
                    networks: e.target.checked ? [...form.networks, n.id] : form.networks.filter((x) => x !== n.id),
                  })
                }
              />
              <span>
                {n.name} <small className="mute">{members.join(', ') || 'aucun service'}</small>
              </span>
            </label>
          )
        })}
      </div>
      {creating || form.newNetwork ? (
        <div className="line env">
          <Field
            label="Nouveau réseau"
            required
            maxLength={63}
            pattern="[a-zA-Z0-9][a-zA-Z0-9_.\-]*"
            title="Lettres sans accent, chiffres, tirets et points"
            value={form.newNetwork}
            onChange={(e) => set({ newNetwork: e.target.value })}
          />
          <Drop
            label="Ne pas créer ce réseau"
            onClick={() => {
              setCreating(false)
              set({ newNetwork: '' })
            }}
          />
        </div>
      ) : (
        <button
          type="button"
          className="btn small"
          onClick={() => {
            setCreating(true)
            set({ newNetwork: free })
          }}
        >
          Créer un réseau
        </button>
      )}
    </Block>
  )
}

function Files({
  title,
  intro,
  add,
  rows,
  onChange,
  known: list,
  kube,
  path,
  masked,
}: {
  title: string
  intro: string
  add: string
  rows: Row<File>[]
  onChange: (rows: Row<File>[]) => void
  known: { name: string; keys?: string[] | null }[]
  kube: boolean
  path: (name: string) => string
  masked?: boolean
}) {
  const change = (k: number, p?: Partial<File>) => onChange(edit(rows, k, p))
  const known = list.map((x) => x.name)
  return (
    <Block title={title} intro={intro}>
      {rows.map((f) => {
        const fresh = f.name !== '' && !known.includes(f.name)
        return (
          <div key={f.k} className="line files">
            <Combo
              label="Nom"
              required
              maxLength={64}
              value={f.name}
              options={known}
              hint={fresh ? 'Nouveau, créé avec le service' : undefined}
              onChange={(typed) => {
                const name = kube && !known.includes(typed) ? typed.toLowerCase().replace(/[^a-z0-9.-]/g, '-') : typed
                const keys = list.find((x) => x.name === name)?.keys ?? []
                // Le chemin suit le nom tant qu'il n'a pas été changé.
                change(f.k, {
                  name,
                  path: !f.path || f.path === path(f.name) ? path(name) : f.path,
                  value: known.includes(name) ? undefined : f.value,
                  key: keys.length === 1 ? keys[0] : undefined,
                })
              }}
            />
            {kube && !fresh && f.name && (
              <Combo
                label="Entrée"
                placeholder="toutes, dans un dossier"
                value={f.key ?? ''}
                options={list.find((x) => x.name === f.name)?.keys ?? []}
                onChange={(key) => change(f.k, { key: key || undefined })}
              />
            )}
            <Field
              label={kube && !fresh && !f.key ? 'Dossier dans le conteneur' : 'Chemin dans le conteneur'}
              required
              value={f.path}
              onChange={(e) => change(f.k, { path: e.target.value })}
            />
            <Drop label={`Retirer ${f.name || 'cette ligne'}`} onClick={() => change(f.k)} />
            {fresh && (
              <textarea
                aria-label={`Contenu de ${f.name}`}
                placeholder={masked ? 'Valeur du secret' : 'Contenu du fichier'}
                className={masked ? 'masked' : undefined}
                required
                spellCheck={false}
                autoComplete="off"
                value={f.value ?? ''}
                onChange={(e) => change(f.k, { value: e.target.value })}
              />
            )}
          </div>
        )
      })}
      <button type="button" className="btn small" onClick={() => onChange([...rows, row({ name: '', path: '' })])}>
        {add}
      </button>
    </Block>
  )
}

export function Running({ form, set, start }: Part & { start: Draft }) {
  const [command, setCommand] = useState(() => joinCommand(start.command))
  const mib = form.limits.memoryBytes / 2 ** 20
  return (
    <Block title="Fonctionnement">
      <div className="two">
        <Field
          label="Mémoire maximale, en Mio"
          type="number"
          min={6}
          step="any"
          placeholder="sans limite"
          value={mib || ''}
          onChange={(e) =>
            set({ limits: { ...form.limits, memoryBytes: Math.round(Number(e.target.value) * 2 ** 20) } })
          }
        />
        <Field
          label="Processeur maximal, en cœurs"
          type="number"
          min={0.01}
          step="any"
          placeholder="sans limite"
          value={form.limits.cpus || ''}
          onChange={(e) => set({ limits: { ...form.limits, cpus: Number(e.target.value) } })}
        />
      </div>
      <Reserve form={form} set={set} />
      {form.commandHidden ? (
        <p className="kept">
          <span className="mute">La commande contient un mot de passe : elle est masquée et gardée telle quelle.</span>
          <button type="button" className="link" onClick={() => set({ commandHidden: false })}>
            Remplacer
          </button>
        </p>
      ) : (
        <Field
          label="Commande (facultatif)"
          className="mono"
          spellCheck={false}
          placeholder="celle de l’image"
          value={command}
          onChange={(e) => {
            setCommand(e.target.value)
            set({ command: splitCommand(e.target.value) })
          }}
        />
      )}
      {!form.file && (
        <>
          {!inKube(form) && (
            <label className="check">
              <input
                type="checkbox"
                checked={form.autoRollback}
                onChange={(e) => set({ autoRollback: e.target.checked })}
              />
              Revenir seul à la version précédente si une mise à jour échoue
            </label>
          )}
          {!(inKube(form) && form.mode !== 'replicated') && (
            <label className="check">
              <input
                type="checkbox"
                checked={form.startFirst}
                onChange={(e) => set({ startFirst: e.target.checked })}
              />
              Démarrer la nouvelle version avant d’arrêter l’ancienne
            </label>
          )}
        </>
      )}
    </Block>
  )
}
