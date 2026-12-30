import { useState } from 'react'
import { api, type Service, unwrap, type View } from '../api/client'
import type { components } from '../api/schema'
import { isKube, portsOf, spaceOf } from '../lib/infra'
import { Copy, Dialog, Field, ServiceLogo } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'

export type Passage = components['schemas']['Passage']

/** Un nom que Kubernetes accepte : minuscules, chiffres et tirets. */
export const kubeName = (text: string) =>
  text
    .toLowerCase()
    .replace(/[^a-z0-9-]+/g, '-')
    .replace(/^[^a-z]+|-+$/g, '')
    .slice(0, 63) || 'service'

/** Les adresses auxquelles `from` joint déjà `to`, quand l'un des deux vit dans Kubernetes. */
export function addressesOf(view: View, from: Service, to: Service): string[] {
  if (isKube(to)) {
    const doors = view.doors.filter((d) => d.service === to.id)
    if (isKube(from)) {
      const suffix = `.${spaceOf(from)}`
      return doors.map((d) => `${d.name.endsWith(suffix) ? d.name.slice(0, -suffix.length) : d.name}:${d.port}`)
    }
    return view.joined ? doors.map((d) => `${d.host}:${d.port}`) : []
  }
  return view.passages.filter((p) => p.to === to.id && p.space === spaceOf(from)).map((p) => `${p.name}:${p.target}`)
}

/** Relie deux services dont l'un au moins vit dans Kubernetes. Aucun réseau n'est à créer. */
export function BridgeDialog({
  view,
  from: first,
  to: second,
  onClose,
}: {
  view: View
  from: Service
  to: Service
  onClose: () => void
}) {
  const [swapped, setSwapped] = useState(false)
  const [from, to] = swapped ? [second, first] : [first, second]
  const passage = isKube(from) && !isKube(to)
  const ports = portsOf(to)
  const [port, setPort] = useState<string>()
  const [name, setName] = useState<string>()
  // Le port 22 sert à l'administration, rarement à un autre service.
  const wanted = port ?? String(ports.find((p) => p !== 22) ?? ports[0] ?? '')

  const found = addressesOf(view, from, to)
  const run = useSensitive({
    action: () =>
      passage
        ? unwrap(
            api.POST('/api/passages', {
              body: { from: from.id, to: to.id, target: Number(wanted), name: alias.trim() },
            }),
          )
        : unwrap(api.POST('/api/doors', { body: { service: to.id, port: Number(wanted) } })),
    // La fenêtre reste ouverte : l'adresse à recopier y apparaît.
    onDone: () => setMore(false),
  })
  const turn = (value: boolean) => {
    setSwapped(value)
    setMore(false)
    setPort(undefined)
    setName(undefined)
  }
  const [more, setMore] = useState(false)
  const ready = found.length > 0 && !more
  // Un nom ne mène qu'à un port : le suivant en prend un autre.
  const alias = name ?? kubeName(more ? `${to.shortName}-${wanted}` : to.shortName)
  const refused =
    !view.joined && (!isKube(from) || !isKube(to))
      ? 'Docker et Kubernetes ne se joignent que s’ils tournent sur le même serveur.'
      : ''
  return (
    <Dialog
      title="Relier deux services"
      onClose={onClose}
      onSubmit={ready ? onClose : run.submit}
      cancel={ready ? 'Fermer' : undefined}
      actions={
        !ready && (
          <button type="submit" className="btn main" disabled={run.pending || refused !== ''}>
            {run.pending
              ? 'Ouverture'
              : refused
                ? 'Lien impossible'
                : passage
                  ? 'Ouvrir le passage'
                  : 'Créer l’adresse'}
          </button>
        )
      }
    >
      <div className="couple">
        <ServiceLogo service={from} size={44} /> <b>{from.name}</b>
        <span className="mute">appelle</span>
        <ServiceLogo service={to} size={44} /> <b>{to.name}</b>
      </div>
      <p>
        <button type="button" className="btn small" onClick={() => turn(!swapped)}>
          Inverser le sens
        </button>
      </p>
      {refused && <p className="note">{refused}</p>}
      {!refused && ready && (
        <>
          <p>
            {from.name} peut joindre {to.name} à {found.length > 1 ? 'ces adresses' : 'cette adresse'} :
          </p>
          {found.map((a) => (
            <div key={a} className="row">
              <span className="mono">{a}</span>
              <Copy text={a} label="Copier" />
            </div>
          ))}
          <p className="mute">
            Elle n’est pas ouverte à Internet et ne change pas au redémarrage du serveur. Écrivez-la dans la variable de{' '}
            {from.shortName} qui désigne {to.shortName}.
          </p>
          <p>
            <button type="button" className="btn small" onClick={() => setMore(true)}>
              Ouvrir un autre port
            </button>
          </p>
        </>
      )}
      {!refused && !ready && (
        <>
          <p>
            {passage
              ? `${to.name} reste où il est. Nexora lui donne un nom dans l’espace ${spaceOf(from)} de Kubernetes, et un relais sur ce serveur transmet les appels.`
              : `${to.name} n’a pas encore d’adresse fixe. Nexora lui en crée une dans Kubernetes.`}
          </p>
          <div className="pair">
            <Field
              label={`Port de ${to.shortName}`}
              inputMode="numeric"
              required
              pattern="[0-9]{1,5}"
              title="Un nombre entre 1 et 65535"
              value={wanted}
              onChange={(e) => setPort(e.target.value)}
              hint={ports.length > 0 ? `Annoncé par l’image : ${ports.join(', ')}` : undefined}
            />
            {passage && (
              <Field
                label="Nom dans Kubernetes"
                required
                maxLength={63}
                pattern="[a-z]([a-z0-9\-]*[a-z0-9])?"
                title="Minuscules, chiffres et tirets, en commençant par une lettre"
                value={alias}
                onChange={(e) => setName(e.target.value)}
              />
            )}
          </div>
          <p className="mute">
            {to.networks.length === 0 && to.orchestrator === 'swarm'
              ? `${to.shortName} n’a aucun réseau : il est relancé une fois pour en rejoindre un.`
              : 'Aucun des deux services n’est relancé.'}{' '}
            Rien n’est ouvert à Internet.
          </p>
        </>
      )}
      {!ready && run.identity}
    </Dialog>
  )
}

/** Retire le nom donné à un service de Docker dans Kubernetes. */
export function DropPassage({ passage: p, onClose }: { passage: Passage; onClose: () => void }) {
  const run = useSensitive({
    action: () =>
      unwrap(api.DELETE('/api/passages/{space}/{name}', { params: { path: { space: p.space, name: p.name } } })),
    onDone: onClose,
  })
  return (
    <Dialog
      title="Retirer ce passage"
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn danger" disabled={run.pending}>
          {run.pending ? 'En cours' : 'Retirer'}
        </button>
      }
    >
      <p>
        Les services de l’espace {p.space} ne pourront plus appeler{' '}
        <span className="mono">{`${p.name}:${p.target}`}</span>. {p.service} continue de tourner.
      </p>
      {run.identity}
    </Dialog>
  )
}
