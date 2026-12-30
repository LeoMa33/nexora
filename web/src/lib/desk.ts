import { useQuery } from '@tanstack/react-query'
import { api, type Schemas, unwrap } from '../api/client'

export type Desk = Schemas['KubeDesk']
export type Chart = Schemas['KubeChart']
export type Entry = Schemas['KubeEntry']
export type Space = Schemas['KubeSpace']
export type Kind = Schemas['KubeKind']

/** Ce qui n'existe que dans Kubernetes. Relu souvent : une application Helm s'installe en quelques minutes. */
export const useDesk = (on = true) =>
  useQuery({
    queryKey: ['desk'],
    queryFn: () => unwrap(api.GET('/api/desk')),
    enabled: on,
    refetchInterval: (q) => (q.state.data?.charts.some((c) => c.state === 'working') ? 3000 : 10_000),
  })

/** « 512 Mo » ou « 2 Go » vers des octets, avec 0 pour un champ vide. */
export const GIGA = 1024 ** 3
export const giga = (n: number) => (n ? String(Math.round((n / GIGA) * 1000) / 1000) : '')
export const fromGiga = (t: string) => Math.round(Number(t.replace(',', '.') || 0) * GIGA)
export const decimal = (t: string) => Number(t.replace(',', '.') || 0)

/** Les types que l'on ouvre le plus souvent, avec un nom clair. */
export const COMMON: Record<string, string> = {
  Deployment: 'Services (Deployment)',
  StatefulSet: 'Services avec un volume chacun (StatefulSet)',
  DaemonSet: 'Services présents sur chaque serveur (DaemonSet)',
  CronJob: 'Tâches planifiées (CronJob)',
  Job: 'Tâches (Job)',
  Pod: 'Pods (Pod)',
  Service: 'Adresses internes (Service)',
  Ingress: 'Domaines (Ingress)',
  ConfigMap: 'Fichiers de configuration (ConfigMap)',
  Secret: 'Secrets (Secret)',
  PersistentVolumeClaim: 'Volumes (PersistentVolumeClaim)',
  NetworkPolicy: 'Règles de réseau (NetworkPolicy)',
  Namespace: 'Espaces de noms (Namespace)',
}

const CORE = new Set(['', 'apps', 'batch', 'networking.k8s.io'])
export const kindLabel = (k: Kind, all: Kind[]) =>
  (CORE.has(k.group) && COMMON[k.kind]) ||
  (all.filter((x) => x.kind === k.kind).length > 1 && k.group ? `${k.kind}, ${k.group}` : k.kind)

/** Les types courants d'abord, dans l'ordre ci-dessus. */
export function sortKinds(all: Kind[]): Kind[] {
  const names = Object.keys(COMMON)
  const rank = (k: Kind) => (CORE.has(k.group) && names.includes(k.kind) ? names.indexOf(k.kind) : names.length)
  return [...all].sort((a, b) => rank(a) - rank(b) || a.kind.localeCompare(b.kind))
}
