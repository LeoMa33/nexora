import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useId, useState } from 'react'
import { api, messageOf, type Service, unwrap } from '../api/client'
import { useLive } from '../api/live'
import type { components } from '../api/schema'
import { ago, dateTime, known } from '../lib/format'
import { isOwn, TOOLS } from '../lib/infra'
import { Combo } from '../ui/Combo'
import { Copy, Dialog, Failure, Field, Table } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'
import { ServiceLink } from './lists'

type GitLink = components['schemas']['GitLink']
type Open = { link?: GitLink; what: 'edit' | 'deploy' | 'drop' }

const EACH = 'sha-*'
const STATUS: Record<GitLink['status'], { text: string; tone: string }> = {
  fresh: { text: 'À jour', tone: 'good' },
  waiting: { text: 'Image attendue', tone: 'warn' },
  ready: { text: 'Nouvelle version prête', tone: 'warn' },
  deploying: { text: 'Déploiement en cours', tone: 'warn' },
  failed: { text: 'À vérifier', tone: 'bad' },
}
const repoOf = (l: GitLink) => l.address.replace(/^https:\/\/(github\.com\/)?/, '').replace(/\.git$/, '')
const tagOf = (image: string) => image.replace(/@.*/, '').match(/:([^/:]+)$/)?.[1] ?? 'latest'

/** Les services qui suivent la branche d'un dépôt. */
export function Deploys() {
  const queries = useQueryClient()
  const services = useLive((s) => s.view)?.services ?? []
  const [open, setOpen] = useState<Open>()
  const [failure, setFailure] = useState<string>()
  const [checking, setChecking] = useState('')
  const list = useQuery({ queryKey: ['git'], queryFn: () => unwrap(api.GET('/api/git')), refetchInterval: 5000 })
  const close = () => {
    setOpen(undefined)
    queries.invalidateQueries({ queryKey: ['git'] })
  }
  const check = (id: string) => {
    setChecking(id)
    setFailure(undefined)
    unwrap(api.POST('/api/git/{id}/check', { params: { path: { id } } }))
      .catch((e) => setFailure(messageOf(e)))
      .finally(() => {
        setChecking('')
        queries.invalidateQueries({ queryKey: ['git'] })
      })
  }
  return (
    <section>
      <div className="heading">
        <h2>Déploiement depuis Git</h2>
        <button type="button" className="btn small" onClick={() => setOpen({ what: 'edit' })}>
          Suivre un dépôt
        </button>
      </div>
      <p className="mute">
        Quand un envoi sur la branche a produit une nouvelle image, le service passe dessus. L’image est construite par
        votre dépôt, pas par Nexora, qui regarde toutes les deux minutes.
      </p>
      <Failure>{failure ?? (list.isError && messageOf(list.error))}</Failure>
      <Table
        rows={list.data ?? []}
        id={(l) => l.id}
        empty="Aucun service ne suit de dépôt."
        columns={[
          {
            label: 'Dépôt',
            width: '20%',
            cell: (l) => (
              <span>
                <b>{repoOf(l)}</b>
                <small className="mute">branche {l.branch}</small>
              </span>
            ),
          },
          {
            label: 'Met à jour',
            cell: (l) => {
              const s = services.find((x) => x.name === l.service && x.orchestrator === l.orchestrator)
              return (
                <span>
                  {s ? <ServiceLink service={s} /> : l.service}
                  <small className="mono mute">{l.follow}</small>
                </span>
              )
            },
          },
          {
            label: 'Quand l’image est prête',
            cell: (l) => (l.auto ? 'Déployer tout de suite' : 'Demander avant de déployer'),
          },
          {
            label: 'Dernier envoi',
            width: '20%',
            cell: (l) =>
              l.commit.sha ? (
                <span>
                  {l.commit.title || 'Envoi'}
                  <small className="mute" title={dateTime(known(l.commit.at) ? l.commit.at : l.seenAt)}>
                    <span className="mono">{l.commit.sha.slice(0, 7)}</span>,{' '}
                    {known(l.commit.at) ? ago(l.commit.at) : `vu ${ago(l.seenAt)}`}
                  </small>
                </span>
              ) : (
                <span className="mute">inconnu</span>
              ),
          },
          {
            label: 'État',
            cell: (l) => (
              <span>
                <span className={`state ${STATUS[l.status].tone}`}>{STATUS[l.status].text}</span>
                {l.text ? (
                  <small className="wrap">{l.text}</small>
                ) : (
                  known(l.doneAt) && <small className="mute">Déployé {ago(l.doneAt)}</small>
                )}
              </span>
            ),
          },
          {
            label: 'Actions',
            width: '230px',
            cell: (l) => (
              <span className="acts">
                {l.status === 'ready' || (l.status === 'failed' && l.image) ? (
                  <button type="button" className="btn small main" onClick={() => setOpen({ link: l, what: 'deploy' })}>
                    Déployer
                  </button>
                ) : (
                  <button type="button" className="btn small" disabled={checking !== ''} onClick={() => check(l.id)}>
                    {checking === l.id ? 'Lecture' : 'Vérifier'}
                  </button>
                )}
                <button type="button" className="btn small" onClick={() => setOpen({ link: l, what: 'edit' })}>
                  Régler
                </button>
                <button type="button" className="btn small" onClick={() => setOpen({ link: l, what: 'drop' })}>
                  Retirer
                </button>
              </span>
            ),
          },
        ]}
      />
      {open?.what === 'edit' && <Edit old={open.link} services={services} onClose={close} />}
      {open?.link && open.what !== 'edit' && <Confirm link={open.link} drop={open.what === 'drop'} onClose={close} />}
    </section>
  )
}

function Confirm({ link: l, drop, onClose }: { link: GitLink; drop: boolean; onClose: () => void }) {
  const params = { path: { id: l.id } }
  const run = useSensitive({
    action: () =>
      drop ? unwrap(api.DELETE('/api/git/{id}', { params })) : unwrap(api.POST('/api/git/{id}/deploy', { params })),
    onDone: onClose,
  })
  return (
    <Dialog
      title={drop ? `Ne plus suivre ${repoOf(l)}` : `Déployer ${l.service}`}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className={drop ? 'btn danger' : 'btn main'} disabled={run.pending}>
          {drop ? 'Ne plus suivre' : run.pending ? 'En cours' : 'Déployer'}
        </button>
      }
    >
      {drop ? (
        <p>Le service {l.service} garde sa version actuelle. Il ne sera plus mis à jour depuis ce dépôt.</p>
      ) : (
        <>
          <p>
            {l.commit.title && <b>{l.commit.title}</b>} <span className="mono">{l.commit.sha.slice(0, 7)}</span>
          </p>
          <p>
            Image : <span className="mono">{l.image}</span>
          </p>
          <p className="mute">
            Le service est relancé.{' '}
            {l.orchestrator === 'compose'
              ? 'Docker Compose arrête l’ancienne version avant de lancer la nouvelle.'
              : `Si la nouvelle version ne répond pas, ${TOOLS[l.orchestrator].name} garde l’ancienne.`}
          </p>
        </>
      )}
      {run.identity}
    </Dialog>
  )
}

function Edit({ old, services, onClose }: { old?: GitLink | undefined; services: Service[]; onClose: () => void }) {
  const id = useId()
  const key = (s: { name: string; orchestrator: string }) => `${s.orchestrator} ${s.name}`
  const [address, setAddress] = useState(old?.address ?? '')
  const [branch, setBranch] = useState(old?.branch ?? 'main')
  const [service, setService] = useState(old ? key({ name: old.service, orchestrator: old.orchestrator }) : '')
  const [follow, setFollow] = useState(old?.follow ?? '')
  const [auto, setAuto] = useState(old?.auto ?? false)
  const [token, setToken] = useState('')
  const [forget, setForget] = useState(false)
  const target = services.find((s) => key(s) === service)
  const run = useSensitive({
    action: () => {
      if (!target) return Promise.reject(new Error('Choisissez un service.'))
      const rule = {
        address,
        branch: branch.trim(),
        service: target.name,
        orchestrator: target.orchestrator,
        follow,
        auto,
      }
      const body = { rule, token: token.trim() || undefined, forget: forget || undefined }
      return old
        ? unwrap(api.PUT('/api/git/{id}', { params: { path: { id: old.id } }, body }))
        : unwrap(api.POST('/api/git', { body }))
    },
    onDone: onClose,
  })
  const workflow = target && buildFile(branch.trim() || 'main', target.image)
  return (
    <Dialog
      title="Déployer depuis Git"
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending}>
          {run.pending ? 'Lecture du dépôt' : old ? 'Enregistrer' : 'Suivre ce dépôt'}
        </button>
      }
    >
      <Field
        label="Dépôt"
        required
        placeholder="https://github.com/nom/projet"
        value={address}
        onChange={(e) => setAddress(e.target.value)}
      />
      <div className="two">
        <Field label="Branche" required value={branch} onChange={(e) => setBranch(e.target.value)} />
        <div className="field">
          <label htmlFor={id}>Service</label>
          <select
            id={id}
            required
            value={service}
            onChange={(e) => {
              setService(e.target.value)
              const s = services.find((x) => key(x) === e.target.value)
              if (s) setFollow(tagOf(s.image))
            }}
          >
            <option value="">Choisir un service</option>
            {services
              .filter((s) => !isOwn(s))
              .map((s) => (
                <option key={key(s)} value={key(s)}>
                  {s.name}
                </option>
              ))}
          </select>
        </div>
      </div>
      <Combo
        label="Version de l’image à suivre"
        required
        value={follow}
        options={[...new Set([target ? tagOf(target.image) : '', branch, 'latest', EACH].filter(Boolean))]}
        hint={
          follow === EACH
            ? 'Chaque envoi publie sa propre version, comme sha-4f2a91c'
            : `La version que chaque envoi remplace. Mettez ${EACH} si chaque envoi publie la sienne`
        }
        onChange={setFollow}
      />
      <fieldset className="checks ways">
        <legend>Quand l’image est prête</legend>
        <label className="check">
          <input type="radio" name="quand" checked={!auto} onChange={() => setAuto(false)} />
          <span>
            Me demander
            <small className="mute">Un message part sur Discord si les alertes sont réglées</small>
          </span>
        </label>
        <label className="check">
          <input type="radio" name="quand" checked={auto} onChange={() => setAuto(true)} />
          <span>
            Déployer tout de suite
            <small className="mute">Si la nouvelle version ne répond pas, l’orchestrateur garde l’ancienne</small>
          </span>
        </label>
      </fieldset>
      {old?.private && !forget ? (
        <p>
          Un jeton est enregistré.{' '}
          <button type="button" className="link" onClick={() => setForget(true)}>
            Le remplacer ou l’effacer
          </button>
        </p>
      ) : (
        <Field
          label="Jeton de lecture (dépôt privé seulement)"
          type="password"
          autoComplete="off"
          value={token}
          onChange={(e) => setToken(e.target.value)}
          hint="Sur GitHub, un jeton limité à ce dépôt, avec « Contents » en lecture. Nexora le garde chiffré"
        />
      )}
      {workflow && (
        <details>
          <summary>Mon dépôt ne publie pas encore d’image</summary>
          <p>
            Sur GitHub, ajoutez ce fichier sous <span className="mono">.github/workflows/image.yml</span>. Il construit
            le <span className="mono">Dockerfile</span> à chaque envoi. GitHub publie l’image en privé : enregistrez
            aussi <span className="mono">ghcr.io</span> sur cette page, avec un jeton de lecture.
          </p>
          <pre className="code">{workflow}</pre>
          <Copy text={workflow} label="Copier le fichier" />
        </details>
      )}
      {run.identity}
    </Dialog>
  )
}

function buildFile(branch: string, image: string): string {
  const repo = image.replace(/@.*/, '').replace(/:[^/:]+$/, '')
  const name = repo.startsWith('ghcr.io/') ? repo : `ghcr.io/\${{ github.repository }}`
  return `name: Image
on:
  push:
    branches: [${branch}]
jobs:
  image:
    runs-on: ubuntu-latest
    permissions:
      contents: read
      packages: write
    steps:
      - uses: actions/checkout@v7
      - uses: docker/login-action@v4
        with:
          registry: ghcr.io
          username: \${{ github.actor }}
          password: \${{ secrets.GITHUB_TOKEN }}
      - uses: docker/metadata-action@v6
        id: meta
        with:
          images: ${name}
          tags: |
            type=ref,event=branch
            type=sha
      - uses: docker/build-push-action@v7
        with:
          push: true
          tags: \${{ steps.meta.outputs.tags }}
          labels: \${{ steps.meta.outputs.labels }}
`
}
