import { useQuery } from '@tanstack/react-query'
import { useState } from 'react'
import { ApiError, api, messageOf, type Service, unwrap, type View } from '../api/client'
import { dateTime, plural } from '../lib/format'
import { impactOf } from '../lib/infra'
import { Dialog, Failure } from '../ui/parts'
import { useSensitive } from '../ui/sensitive'
import { RelaunchNote } from './manage'

type Lost = Service['lost'][number]

const KINDS: Record<Lost['kind'], string> = {
  image: 'Image',
  command: 'Commande',
  env: 'Variable',
  mount: 'Volume',
  network: 'Réseau',
  secret: 'Secret',
  config: 'Fichier',
  port: 'Port',
  replicas: 'Répliques',
  limits: 'Limites',
  fine: '',
}
const FINE: Record<string, string> = {
  reserved: 'Réservation',
  health: 'Vérification de santé',
  user: 'Compte',
  readonly: 'Écriture interdite hors des volumes',
  privileges: 'Droits bloqués',
  dropall: 'Droits système retirés',
  capadd: 'Droits système ajoutés',
  init: 'Nettoyage des programmes',
  grace: 'Délai d’arrêt',
  relaunch: 'Relance après un arrêt',
}
export const lostLabel = (l: Lost) =>
  l.kind === 'fine' ? (FINE[l.name] ?? l.name) : [KINDS[l.kind], l.name].filter(Boolean).join(' ')

/** Ce que la remise ferait à ce réglage, en quelques mots. */
function effect(l: Lost): string {
  if (l.drop) return 'à retirer de nouveau'
  if (l.kind === 'network') return 'à relier de nouveau'
  if (l.hidden) return 'valeur masquée'
  return l.now ? `${l.value} au lieu de ${l.now}` : l.value || 'vide'
}

/** Remet sur un ou plusieurs services les réglages qu'un redéploiement a fait perdre. */
export function RestoreDialog({ services, onClose }: { services: Service[]; onClose: () => void }) {
  // Figer la liste : elle se vide pendant les remises.
  const [list] = useState(services)
  const id = (s: Service, l: Lost) => `${s.id} ${l.key}`
  const [chosen, setChosen] = useState(() =>
    list.flatMap((s) => s.lost.filter((l) => !l.conflict).map((l) => id(s, l))),
  )
  const overlap = useState<string[]>([])
  const total = list.reduce((n, s) => n + s.lost.length, 0)
  const run = useSensitive({
    action: async () => {
      const failed: string[] = []
      for (const s of list) {
        const keys = s.lost.filter((l) => chosen.includes(id(s, l))).map((l) => l.key)
        try {
          await unwrap(
            api.POST('/api/services/{id}/restore', {
              params: { path: { id: s.id } },
              body: { keys, overlap: overlap[0].includes(s.id) },
            }),
          )
        } catch (e) {
          if (e instanceof ApiError && e.status === 403) throw e
          failed.push(`${s.name} : ${messageOf(e)}`)
        }
      }
      if (failed.length > 0) throw new ApiError(502, failed.join(' '))
    },
    onDone: onClose,
  })
  const moved = list.filter((s) => s.lost.some((l) => chosen.includes(id(s, l))))
  const left = total - chosen.length
  return (
    <Dialog
      title={list.length === 1 ? `Réglages de ${list[0]?.name}` : 'Réglages à remettre'}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className="btn main" disabled={run.pending}>
          {run.pending
            ? 'En cours'
            : chosen.length === 0
              ? 'Garder l’état actuel'
              : `Remettre ${plural(chosen.length, 'réglage')}`}
        </button>
      }
    >
      <p>
        Vous les aviez faits dans Nexora. Ils ont disparu, le plus souvent après un redéploiement depuis un ancien
        fichier.
      </p>
      {list.map((s) => (
        <fieldset key={s.id} className="checks">
          <legend>{s.name}</legend>
          {s.lost.map((l) => (
            <label key={l.key} className="check">
              <input
                type="checkbox"
                checked={chosen.includes(id(s, l))}
                onChange={(e) =>
                  setChosen((c) => (e.target.checked ? [...c, id(s, l)] : c.filter((x) => x !== id(s, l))))
                }
              />
              <span>
                {lostLabel(l)}
                <small className="mute">
                  {effect(l)}
                  {l.conflict && ', mais ce réglage a aussi été changé hors de Nexora'}
                </small>
              </span>
            </label>
          ))}
        </fieldset>
      ))}
      {left > 0 && (
        <p className="mute">
          {left > 1 ? 'Les réglages décochés seront oubliés' : 'Le réglage décoché sera oublié'} : Nexora gardera l’état
          actuel.
        </p>
      )}
      {moved.some((s) => impactOf(s) !== 'none') && (
        <div className="note calm">
          <RelaunchNote services={moved} overlap={overlap} />
        </div>
      )}
      {run.identity}
    </Dialog>
  )
}

type Absent = View['absent'][number]

export function AbsentDialog({
  service: a,
  forget,
  onClose,
}: {
  service: Absent
  forget: boolean
  onClose: () => void
}) {
  const params = { path: { name: a.name } }
  const run = useSensitive({
    action: () =>
      forget
        ? unwrap(api.DELETE('/api/absent/{name}', { params }))
        : unwrap(api.POST('/api/absent/{name}', { params })),
    onDone: onClose,
  })
  return (
    <Dialog
      title={forget ? `Oublier ${a.name}` : `Recréer ${a.name}`}
      onClose={onClose}
      onSubmit={run.submit}
      actions={
        <button type="submit" className={forget ? 'btn danger' : 'btn main'} disabled={run.pending}>
          {run.pending ? 'En cours' : forget ? 'Oublier ses réglages' : 'Recréer le service'}
        </button>
      }
    >
      {forget ? (
        <p>
          Ses réglages sont effacés du serveur, anciennes versions comprises. Nexora ne pourra plus recréer ce service.
          Ses volumes ne sont pas touchés.
        </p>
      ) : (
        <p>
          Le service revient avec ses réglages du {dateTime(a.at)} : image {a.image}, variables, volumes, réseaux, ports
          et secrets. Il retrouve les données de ses volumes s’ils existent encore.
        </p>
      )}
      {run.identity}
    </Dialog>
  )
}

/** Le fichier de la stack, tel que Nexora le tient à jour sur le serveur. */
export function StackFileDialog({ stack, onClose }: { stack: string; onClose: () => void }) {
  const file = useQuery({
    queryKey: ['stack-file', stack],
    queryFn: () => unwrap(api.GET('/api/stacks/{name}/file', { params: { path: { name: stack } } })),
    gcTime: 0,
  })
  const command = file.data && `docker stack deploy -c ${file.data.path} ${stack}`
  return (
    <Dialog title={`Fichier de ${stack}`} onClose={onClose} onSubmit={onClose} actions={null} cancel="Fermer">
      <Failure>{file.isError && messageOf(file.error)}</Failure>
      {file.data && (
        <>
          <p>
            Nexora garde ce fichier à jour sur votre serveur, avec tous les changements faits ici. Même sans Nexora,
            cette commande redéploie la stack :
          </p>
          <pre className="code">{command}</pre>
          <pre className="code tall">{file.data.text}</pre>
          <p className="mute">
            {file.data.masked && 'Les valeurs masquées ici sont écrites dans le fichier, que seul root peut lire. '}
            La valeur des secrets n’y est jamais.
          </p>
        </>
      )}
    </Dialog>
  )
}
