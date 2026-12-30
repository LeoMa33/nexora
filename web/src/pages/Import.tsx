import { useMutation } from '@tanstack/react-query'
import { getRouteApi, Link } from '@tanstack/react-router'
import { useId, useState } from 'react'
import { ApiError, api, messageOf, type Service, unwrap, type View } from '../api/client'
import { useLive } from '../api/live'
import type { components } from '../api/schema'
import { adviceFor, changesOf, emptyDraft, toForm } from '../lib/draft'
import { plural } from '../lib/format'
import { impactOf, isOwn } from '../lib/infra'
import { Failure, Field, Page } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'
import { lostLabel } from './keep'
import { RelaunchNote } from './manage'

type Plan = components['schemas']['ImportPlan']
type Item = Plan['services'][number]
type Need = Plan['needs'][number]
type Kind = 'swarm' | 'kubernetes'
type Input = {
  orchestrator: Kind
  stack: string
  text: string
  env: string
  folder: string
  values: Record<string, string>
}

const route = getRouteApi('/app/import')

/** Déploie un fichier Compose dans Swarm ou dans Kubernetes, après un aperçu. */
export function Import() {
  const { stack } = route.useSearch()
  const view = useLive((s) => s.view)
  const list = useId()
  const text = useId()
  const env = useId()
  const [input, setInput] = useState<Input>({
    orchestrator: stack || !view?.orchestrators.some((o) => o.kind === 'kubernetes') ? 'swarm' : 'kubernetes',
    stack: stack ?? '',
    text: '',
    env: '',
    folder: '',
    values: {},
  })
  const [result, setResult] = useState<components['schemas']['ImportResult']>()
  const plan = useMutation({
    mutationFn: async (body: Input) => ({ body, plan: await unwrap(api.POST('/api/import/plan', { body })) }),
  })
  // Un aperçu ne vaut que pour ce qui a été lu : toute modification l'efface.
  const set = (part: Partial<Input>) => {
    setInput((i) => ({ ...i, ...part }))
    if (plan.data?.plan.needs.length === 0 || plan.isError) plan.reset()
  }
  if (!view) return null
  const kube = input.orchestrator === 'kubernetes'
  const linked = view.orchestrators.some((o) => o.kind === 'kubernetes')
  if (result) return <Outcome stack={input.stack} kube={kube} result={result} onBack={() => setResult(undefined)} />
  const stacks = [
    ...new Set(view.services.filter((s) => s.orchestrator === input.orchestrator && !isOwn(s)).map((s) => s.stack)),
  ]
  const known = stacks.filter(Boolean).includes(input.stack)
  const needs = plan.data?.plan.needs ?? []
  const ready = plan.data && needs.length === 0 ? plan.data : undefined
  return (
    <Page
      title={stack ? `Redéployer ${stack}` : 'Importer un fichier Compose'}
      intro="Vous verrez tout ce qui change avant de confirmer."
    >
      <form
        className="import"
        onSubmit={(e) => {
          e.preventDefault()
          plan.mutate(input)
        }}
      >
        <section className="block">
          {linked && !stack && (
            <fieldset className="checks ways whole">
              <legend>Où le lancer</legend>
              <label className="check">
                <input type="radio" name="where" checked={kube} onChange={() => set({ orchestrator: 'kubernetes' })} />
                <span>
                  Kubernetes
                  <small className="mute">Crée de nouveaux services dans un espace de noms</small>
                </span>
              </label>
              <label className="check">
                <input type="radio" name="where" checked={!kube} onChange={() => set({ orchestrator: 'swarm' })} />
                <span>
                  Docker Swarm
                  <small className="mute">Crée une stack, ou met à jour celle qui existe</small>
                </span>
              </label>
            </fieldset>
          )}
          <Field
            key={input.orchestrator}
            label={kube ? 'Espace de noms' : 'Nom de la stack'}
            list={list}
            required
            maxLength={63}
            pattern={kube ? '[a-z]([a-z0-9\\-]*[a-z0-9])?' : '[a-zA-Z0-9][a-zA-Z0-9_\\-]*'}
            title={
              kube
                ? 'Minuscules, chiffres et tirets, en commençant par une lettre'
                : 'Lettres sans accent, chiffres et tirets'
            }
            value={input.stack}
            onChange={(e) => set({ stack: e.target.value })}
            hint={
              known
                ? kube
                  ? 'Cet espace existe : les services du fichier s’y ajoutent, à condition de porter d’autres noms.'
                  : 'Cette stack existe : ses services seront mis à jour, avec vos changements faits dans Nexora.'
                : kube
                  ? 'Un nom nouveau crée un nouvel espace'
                  : 'Un nom nouveau crée une nouvelle stack'
            }
          />
          <datalist id={list}>
            {stacks.filter(Boolean).map((s) => (
              <option key={s} value={s} />
            ))}
          </datalist>
          <div className="field">
            <label htmlFor={text}>Contenu du fichier</label>
            <textarea
              id={text}
              className="mono paper"
              spellCheck={false}
              required
              placeholder={'services:\n  web:\n    image: nginx:1.29'}
              value={input.text}
              onChange={(e) => set({ text: e.target.value })}
            />
          </div>
          <label className="btn small pick">
            Choisir un fichier
            <input
              type="file"
              accept=".yml,.yaml,.txt"
              onChange={async (e) => {
                const file = e.target.files?.[0]
                e.target.value = ''
                if (file) set({ text: await file.text() })
              }}
            />
          </label>
          <details>
            <summary>Ajouter un fichier .env</summary>
            <div className="field">
              <label htmlFor={env}>Contenu du fichier .env</label>
              <textarea
                id={env}
                className="mono"
                spellCheck={false}
                autoComplete="off"
                value={input.env}
                onChange={(e) => set({ env: e.target.value })}
              />
            </div>
          </details>
        </section>
        {needs.length > 0 && <Needs needs={needs} input={input} set={set} />}
        <Failure>{plan.isError && messageOf(plan.error)}</Failure>
        {needs.length > 0 && <Refused plan={plan.data?.plan} />}
        {!ready && (
          <button type="submit" className="btn main" disabled={plan.isPending}>
            {plan.isPending ? 'Lecture' : needs.length > 0 ? 'Continuer' : 'Voir l’aperçu'}
          </button>
        )}
      </form>
      {ready && <Preview key={ready.plan.print} view={view} plan={ready.plan} body={ready.body} onDone={setResult} />}
    </Page>
  )
}

const ASK: Record<Need['kind'], (name: string) => string> = {
  variable: (n) => `Variable ${n}`,
  secret: (n) => `Valeur du secret ${n}`,
  config: (n) => `Contenu du fichier ${n}`,
  envfile: (n) => `Contenu de ${n}`,
  folder: () => 'Dossier du projet sur le serveur',
}

function Needs({ needs, input, set }: { needs: Need[]; input: Input; set: (p: Partial<Input>) => void }) {
  const id = useId()
  return (
    <section className="block">
      <h2>Il manque des informations</h2>
      <p className="mute">Le fichier y fait référence sans les contenir.</p>
      {needs.map((n) => {
        const value = input.values[n.key] ?? ''
        const change = (v: string) => set({ values: { ...input.values, [n.key]: v } })
        if (n.kind === 'folder')
          return (
            <Field
              key={n.key}
              label={ASK.folder('')}
              className="mono"
              required
              pattern="/.*"
              title="Un chemin complet, qui commence par /"
              placeholder="/srv/mon-projet"
              value={input.folder}
              onChange={(e) => set({ folder: e.target.value })}
              hint="Les chemins « ./ » du fichier partent de ce dossier"
            />
          )
        if (n.kind === 'variable')
          return (
            <Field
              key={n.key}
              label={ASK.variable(n.name)}
              className="mono"
              autoComplete="off"
              spellCheck={false}
              value={value}
              onChange={(e) => change(e.target.value)}
              hint="Laissez vide pour une valeur vide"
            />
          )
        return (
          <div key={n.key} className="field">
            <label htmlFor={id + n.key}>{ASK[n.kind](n.name)}</label>
            <textarea
              id={id + n.key}
              className={n.kind === 'secret' ? 'mono masked' : 'mono'}
              autoComplete="off"
              spellCheck={false}
              required
              value={value}
              onChange={(e) => change(e.target.value)}
            />
          </div>
        )
      })}
    </section>
  )
}

const Refused = ({ plan }: { plan?: Plan }) =>
  plan && plan.refused.length > 0 ? (
    <div className="failure">
      <b>À corriger dans le fichier</b>
      {plan.refused.map((r) => (
        <p key={r}>{r}</p>
      ))}
    </div>
  ) : null

function Preview({
  view,
  plan,
  body,
  onDone,
}: {
  view: View
  plan: Plan
  body: Input
  onDone: (r: components['schemas']['ImportResult']) => void
}) {
  const run = useSensitive({
    action: async () => onDone(await unwrap(api.POST('/api/import', { body: { ...body, print: plan.print } }))),
    onDone: () => {},
  })
  const parts = [
    plan.networks.length > 0 && `${plural(plan.networks.length, 'réseau', 'réseaux')} : ${plan.networks.join(', ')}`,
    plan.secrets.length > 0 && `${plural(plan.secrets.length, 'secret')} : ${plan.secrets.join(', ')}`,
    plan.configs.length > 0 && `${plural(plan.configs.length, 'fichier')} : ${plan.configs.join(', ')}`,
  ].filter(Boolean)
  const blocked = plan.refused.length > 0
  return (
    <form
      className="import"
      onSubmit={(e) => {
        e.preventDefault()
        run.submit()
      }}
    >
      <Refused plan={plan} />
      {parts.length > 0 && (
        <section className="block">
          <h2>À créer avant les services</h2>
          {parts.map((p) => (
            <p key={String(p)}>{p}</p>
          ))}
        </section>
      )}
      {plan.services.map((s) => (
        <Planned key={s.name} item={s} view={view} />
      ))}
      {plan.left.length > 0 && (
        <p className="mute">
          Absents du fichier, laissés en place : {plan.left.join(', ')}. Supprimez-les depuis la liste des services si
          vous n’en voulez plus.
        </p>
      )}
      {run.identity}
      {!blocked && (
        <button type="submit" className="btn main" disabled={run.pending}>
          {run.pending ? 'Déploiement en cours' : `Déployer ${plural(plan.services.length, 'service')}`}
        </button>
      )}
    </form>
  )
}

function Planned({ item, view }: { item: Item; view: View }) {
  const changes = changesOf(item.before ?? emptyDraft(), item.draft, (n) => n)
  // Un service existant a déjà été examiné : ne rappeler que le grave.
  const advice = adviceFor(toForm(item.draft), view).filter(
    (a) => item.changed && (a.tone === 'bad' || (!item.id && a.tone === 'warn')),
  )
  const current = view.services.find((s) => s.id === item.id)
  return (
    <section className="block">
      <h2>
        {item.name}{' '}
        <small className="mute">{!item.id ? 'nouveau' : item.changed ? 'mis à jour' : 'aucun changement'}</small>
      </h2>
      {changes.length > 0 && (
        <ul className="diff full">
          {changes.map((c) => (
            <li key={c.label + c.after}>
              <b>{c.label}</b>
              {c.before !== undefined && item.id && <del>{c.before || 'vide'}</del>}
              {c.after !== undefined && <ins>{c.after || 'vide'}</ins>}
            </li>
          ))}
        </ul>
      )}
      {item.id && item.changed && changes.length === 0 && (
        <p className="mute">
          Des réglages que Nexora n’affiche pas encore changent{item.restarts ? '.' : ', sans relancer le service.'}
        </p>
      )}
      {item.kept.length > 0 && (
        <p className="state good">Gardé de vos changements dans Nexora : {item.kept.map(lostLabel).join(', ')}</p>
      )}
      {advice.map((a) => (
        <div key={a.id} className={`advice ${a.tone}`}>
          <b>{a.title}</b>
          <p>{a.text}</p>
        </div>
      ))}
      {item.notes.length > 0 && (
        <div className="note calm">
          {item.notes.map((n) => (
            <p key={n}>{n}</p>
          ))}
        </div>
      )}
      {current && item.restarts && impactOf(current) !== 'none' && (
        <div className="note calm">
          <RelaunchNote services={[{ ...current, relaunch: item.relaunch } as Service]} />
        </div>
      )}
    </section>
  )
}

function Outcome({
  stack,
  kube,
  result,
  onBack,
}: {
  stack: string
  kube: boolean
  result: components['schemas']['ImportResult']
  onBack: () => void
}) {
  return (
    <Page
      title={result.failed.length > 0 ? `${stack} est déployée en partie` : `${stack} est déployée`}
      intro={
        result.done.length > 0
          ? `${kube ? 'Kubernetes' : 'Swarm'} lance ${result.done.join(', ')}. Le premier téléchargement des images peut prendre quelques minutes.`
          : 'Aucun service n’a été déployé.'
      }
    >
      <Failure>
        {result.failed.length > 0 && messageOf(new ApiError(502, `Docker a refusé ${result.failed.join(' ')}`))}
      </Failure>
      <span className="acts">
        <Link to="/" search={{ stack }} className="btn main">
          Voir sur la carte
        </Link>
        {result.failed.length > 0 && (
          <button type="button" className="btn" onClick={onBack}>
            Revenir au fichier
          </button>
        )}
      </span>
    </Page>
  )
}
