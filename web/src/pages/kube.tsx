import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Link } from '@tanstack/react-router'
import { useId, useState } from 'react'
import { api, messageOf, unwrap, type View } from '../api/client'
import type { components } from '../api/schema'
import { ago, bytes, plural } from '../lib/format'
import { exposed, isKube, STATES, TOOLS } from '../lib/infra'
import { Dialog, Failure, Field } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'

type Status = components['schemas']['KubeLink']
type Action = 'install' | 'adopt' | 'upgrade' | 'remove'

const turn = (action: Action) => unwrap(api.POST('/api/kubernetes/{action}', { params: { path: { action } } }))

/** Kubernetes sur la page « Orchestrateurs ». */
export function Kubernetes({ view }: { view: View }) {
  const queries = useQueryClient()
  const [open, setOpen] = useState<'install' | 'link' | 'unlink' | 'upgrade' | 'remove' | 'ports'>()
  const state = useQuery({
    queryKey: ['kube'],
    queryFn: () => unwrap(api.GET('/api/kubernetes')),
    refetchInterval: 10_000,
  })
  const s = state.data
  const close = () => {
    setOpen(undefined)
    queries.invalidateQueries({ queryKey: ['kube'] })
  }
  return (
    <section>
      <header>
        <h2>{TOOLS.kubernetes.name}</h2>
        {s?.linked && (
          <span className={s.online ? 'state good' : 'state bad'}>{s.online ? 'répond' : 'ne répond pas'}</span>
        )}
      </header>
      <Failure>{state.isError && messageOf(state.error)}</Failure>
      {s && !s.linked && (
        <>
          <p>Aucun cluster relié. Swarm et Compose continuent de marcher à côté, rien n’est déplacé.</p>
          <div className="acts">
            <button type="button" className="btn small main" onClick={() => setOpen('install')}>
              Installer Kubernetes ici
            </button>
            <button type="button" className="btn small" onClick={() => setOpen('link')}>
              Relier un cluster existant
            </button>
          </div>
        </>
      )}
      {s?.linked && (
        <>
          {s.problem && (
            <p className="failure">
              {s.problem}
              {s.nodes.length > 0 && ` La carte montre le dernier état lu, ${ago(s.seenAt)}.`}
            </p>
          )}
          <dl>
            <dt>Version</dt>
            <dd>{s.version || 'inconnue'}</dd>
            <dt>Services</dt>
            <dd>
              <Link to="/services">{view.services.filter(isKube).length}</Link>
            </dd>
            <dt>{s.nodes.length > 1 ? 'Serveurs' : 'Serveur'}</dt>
            <dd>
              {s.nodes.map((n) => (
                <span key={n.name} className={n.ready ? undefined : 'bad'}>
                  {n.name}
                  {!n.ready && ', pas prêt'}
                </span>
              ))}
            </dd>
            <dt>Adresse de l’API</dt>
            <dd className="mono">{s.address}</dd>
          </dl>
          <Parts parts={s.system} />
          {clashes(view).map((c) => (
            <Failure key={c}>{c}</Failure>
          ))}
          {s.offer && (
            <p className="mute">
              La version {s.offer} est disponible.{' '}
              <button type="button" className="link" onClick={() => setOpen('upgrade')}>
                Mettre à jour
              </button>
            </p>
          )}
          <div className="acts">
            <button type="button" className="btn small" onClick={() => setOpen('unlink')}>
              Délier
            </button>
            {s.ours && (
              <button type="button" className="btn small" onClick={() => setOpen('ports')}>
                Ports publics
              </button>
            )}
            {s.ours && (
              <button type="button" className="btn small alert" onClick={() => setOpen('remove')}>
                Désinstaller
              </button>
            )}
          </div>
        </>
      )}
      {open === 'ports' && <PortsDialog view={view} onClose={close} />}
      {open === 'install' && <InstallDialog onClose={close} />}
      {open === 'link' && <LinkClusterDialog onClose={close} />}
      {open === 'unlink' && <UnlinkDialog onClose={close} />}
      {s && open === 'upgrade' && <UpgradeDialog status={s} onClose={close} />}
      {s && open === 'remove' && <RemoveDialog status={s} view={view} onClose={close} />}
    </section>
  )
}

/** Les ports publics que Docker et Kubernetes veulent tous les deux. */
const clashes = (view: View) =>
  view.doors.flatMap((d) => {
    if (!d.public) return []
    const rival = view.services.find(
      (s) => !isKube(s) && s.desired > 0 && exposed(s).some((p) => p.published === d.port),
    )
    const mine = view.services.find((s) => s.id === d.service)
    return rival && mine
      ? [`${mine.name} demande le port public ${d.port}, déjà tenu par ${rival.name}. Un seul des deux peut l’avoir.`]
      : []
  })

/** Qui, hors de Kubernetes, tient les ports du web. */
const webHolders = (view: View) =>
  view.services.filter(
    (s) => !isKube(s) && s.desired > 0 && exposed(s).some((p) => p.published === 80 || p.published === 443),
  )

function PortsDialog({ view, onClose }: { view: View; onClose: () => void }) {
  const site = useQuery({
    queryKey: ['kube-site'],
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    queryFn: () => unwrap(api.GET('/api/kubernetes/site')),
  })
  const now = site.data?.public
  const [choice, setChoice] = useState<{ balancer: boolean; traefik: boolean }>()
  const want = choice ?? now ?? { balancer: false, traefik: false }
  const holders = webHolders(view)
  const same = now && now.balancer === want.balancer && now.traefik === want.traefik
  const run = useSensitive({
    action: () => unwrap(api.PUT('/api/kubernetes/ports', { body: want })),
    onDone: onClose,
  })
  return (
    <Dialog
      title="Ports publics de Kubernetes"
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={!now || same || run.pending}>
          {run.pending ? 'Redémarrage de K3s' : 'Appliquer'}
        </button>
      }
    >
      <Failure>{site.isError && messageOf(site.error)}</Failure>
      {site.isPending && <p>Lecture des réglages de K3s.</p>}
      {now && (
        <>
          <fieldset className="checks ways">
            <legend>Ce que Kubernetes peut ouvrir à Internet</legend>
            <label className="check">
              <input
                type="checkbox"
                checked={want.balancer}
                onChange={(e) => setChoice({ balancer: e.target.checked, traefik: e.target.checked && want.traefik })}
              />
              <span>
                Des ports publics pour ses services
                <small className="mute">
                  Un service de type LoadBalancer pourra prendre un port du serveur, comme 80 et 443 pour un NPM placé
                  dans Kubernetes
                </small>
              </span>
            </label>
            <label className="check">
              <input
                type="checkbox"
                disabled={holders.length > 0 && !want.traefik}
                checked={want.traefik}
                onChange={(e) => setChoice({ balancer: want.balancer || e.target.checked, traefik: e.target.checked })}
              />
              <span>
                Traefik sur les ports 80 et 443
                <small className="mute">
                  {holders.length > 0
                    ? `Indisponible : ${holders.map((s) => s.name).join(', ')} tient déjà ces ports`
                    : 'Le reverse proxy fourni avec K3s. Inutile si NPM reçoit vos visiteurs'}
                </small>
              </span>
            </label>
          </fieldset>
          <p className="mute">
            K3s redémarre en quelques secondes, vos services continuent de tourner. Swarm et Compose ne sont pas
            touchés.
          </p>
        </>
      )}
      {run.identity}
    </Dialog>
  )
}

function Parts({ parts }: { parts: Status['system'] }) {
  const bad = parts.filter((p) => !['ok', 'done'].includes(p.state))
  if (parts.length === 0) return null
  if (bad.length === 0) return <p className="mute">Ses {parts.length} composants internes fonctionnent.</p>
  return bad.map((p) => (
    <p key={p.name} className="row">
      <span className="mono">{p.name}</span>
      <span className={`state ${STATES[p.state].tone}`} title={p.issue}>
        {STATES[p.state].label}
      </span>
    </p>
  ))
}

function InstallDialog({ onClose }: { onClose: () => void }) {
  const site = useQuery({
    queryKey: ['kube-site'],
    gcTime: 0,
    retry: false,
    refetchOnWindowFocus: false,
    queryFn: () => unwrap(api.GET('/api/kubernetes/site')),
  })
  const s = site.data
  const there = !!s?.installed
  const run = useSensitive({ action: () => turn(there ? 'adopt' : 'install'), onDone: onClose })
  const blocked = !s || s.blocks.length > 0
  return (
    <Dialog
      title="Installer Kubernetes"
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending || blocked}>
          {run.pending ? (there ? 'Liaison' : 'Installation, 2 à 5 minutes') : there ? 'Relier' : 'Installer'}
        </button>
      }
    >
      <Failure>{site.isError && messageOf(site.error)}</Failure>
      {site.isPending && <p>Examen du serveur.</p>}
      {s && there && (
        <p>
          K3s {s.installed} est déjà sur ce serveur. Nexora y crée son compte d’administration, <b>nexora</b>, et ne
          change rien d’autre.
        </p>
      )}
      {s && !there && (
        <>
          <p>
            Nexora installe K3s {s.offer}, une version légère et complète de Kubernetes, directement sur ce serveur. Vos
            services Swarm et Compose ne sont ni arrêtés ni déplacés.
          </p>
          <dl>
            <dt>Mémoire libre</dt>
            <dd>
              {bytes(s.free)} sur {bytes(s.memory)}, K3s en prend environ 700 Mio
            </dd>
            <dt>Disque libre</dt>
            <dd>{bytes(s.disk)}</dd>
            <dt>Processeur</dt>
            <dd>{plural(s.cpus, 'cœur')}</dd>
            <dt>Réseaux réservés</dt>
            <dd className="mono">
              {s.pods}, {s.virtual}
            </dd>
          </dl>
          {s.blocks.map((b) => (
            <Failure key={b}>{b}</Failure>
          ))}
          {s.warnings.map((w) => (
            <p key={w} className="note">
              {w}
            </p>
          ))}
          <p className="mute">
            Le pare-feu de Nexora est activé et ferme les ports 6443 et 10250 à Internet. Les secrets sont chiffrés sur
            le disque. Nexora vérifie ensuite que les ports de vos services répondent toujours. Au moindre échec, tout
            est retiré.
          </p>
        </>
      )}
      {run.identity}
    </Dialog>
  )
}

function LinkClusterDialog({ onClose }: { onClose: () => void }) {
  const field = useId()
  const [text, setText] = useState('')
  const run = useSensitive({ action: () => unwrap(api.PUT('/api/kubernetes', { body: { text } })), onDone: onClose })
  return (
    <Dialog
      title="Relier un cluster existant"
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending}>
          {run.pending ? 'Essai de connexion' : 'Relier'}
        </button>
      }
    >
      <p>
        Collez le fichier kubeconfig du cluster. Pour l’obtenir :{' '}
        <span className="mono">kubectl config view --raw --flatten --minify</span>
      </p>
      <div className="field">
        <label htmlFor={field}>Fichier kubeconfig</label>
        <textarea
          id={field}
          className="masked"
          autoComplete="off"
          spellCheck={false}
          required
          value={text}
          onChange={(e) => setText(e.target.value)}
        />
      </div>
      <p className="mute">Nexora garde cet accès chiffré et ne le montre plus. Rien ne change dans le cluster.</p>
      {run.identity}
    </Dialog>
  )
}

function UnlinkDialog({ onClose }: { onClose: () => void }) {
  const run = useSensitive({ action: () => unwrap(api.DELETE('/api/kubernetes')), onDone: onClose })
  return (
    <Dialog
      title="Délier Kubernetes"
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending}>
          Délier
        </button>
      }
    >
      <p>Le cluster et ses services continuent de tourner. Nexora oublie son accès et ne les montre plus.</p>
      {run.identity}
    </Dialog>
  )
}

function UpgradeDialog({ status: s, onClose }: { status: Status; onClose: () => void }) {
  const run = useSensitive({ action: () => turn('upgrade'), onDone: onClose })
  return (
    <Dialog
      title="Mettre Kubernetes à jour"
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending}>
          {run.pending ? 'Mise à jour, quelques minutes' : 'Mettre à jour'}
        </button>
      }
    >
      <p>
        De {s.version} à {s.offer}. Vos services continuent de tourner pendant que K3s redémarre, mais aucun changement
        ne passe durant ce temps.
      </p>
      <p className="mute">
        L’état du cluster est copié avant, dans <span className="mono">/var/lib/nexora/save/kubernetes</span>. Si la
        nouvelle version ne démarre pas, l’ancienne revient.
      </p>
      {run.identity}
    </Dialog>
  )
}

function RemoveDialog({ status: s, view, onClose }: { status: Status; view: View; onClose: () => void }) {
  const [typed, setTyped] = useState('')
  const run = useSensitive({ action: () => turn('remove'), onDone: onClose })
  const services = view.services.filter(isKube)
  const volumes = view.volumes.filter((v) => v.kube)
  return (
    <Dialog
      title="Désinstaller Kubernetes"
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn danger" disabled={run.pending || typed !== 'kubernetes'}>
          {run.pending ? 'Désinstallation' : 'Désinstaller définitivement'}
        </button>
      }
    >
      <p>
        K3s {s.version} est retiré du serveur avec tout ce qu’il contient. Vos services Swarm et Compose ne sont pas
        touchés.
      </p>
      {services.length > 0 && (
        <div className="note">
          <p>
            <b>{plural(services.length, 'service disparaît', 'services disparaissent')} :</b>{' '}
            {services.map((x) => x.name).join(', ')}
          </p>
          {volumes.length > 0 && (
            <p>
              <b>{plural(volumes.length, 'volume est effacé', 'volumes sont effacés')}, données comprises :</b>{' '}
              {volumes.map((v) => v.name).join(', ')}
            </p>
          )}
        </div>
      )}
      <Field
        label="Écrivez kubernetes pour confirmer"
        autoComplete="off"
        spellCheck={false}
        required
        value={typed}
        onChange={(e) => setTyped(e.target.value)}
      />
      {run.identity}
    </Dialog>
  )
}
