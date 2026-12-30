import type { Service, View } from '../api/client'

export const STATES: Record<Service['state'], { label: string; tone: 'good' | 'warn' | 'bad' | 'idle' }> = {
  ok: { label: 'En marche', tone: 'good' },
  degraded: { label: 'Dégradé', tone: 'warn' },
  down: { label: 'En panne', tone: 'bad' },
  stopped: { label: 'Arrêté', tone: 'idle' },
  updating: { label: 'Mise à jour', tone: 'warn' },
  starting: { label: 'Démarrage', tone: 'idle' },
  done: { label: 'Terminé', tone: 'good' },
}
export const MODES: Record<string, string> = {
  replicated: 'Répliques',
  global: 'Un par serveur',
  'replicated-job': 'Tâche unique',
  'global-job': 'Tâche unique par serveur',
}
export const troubled = (s: Service) => s.state === 'down' || s.state === 'degraded'

const PALETTE = [
  '#5CC3F2',
  '#F2668B',
  '#F5BE3D',
  '#A3DB78',
  '#BBA2F2',
  '#FF9259',
  '#4CD6B6',
  '#E3E86B',
  '#F7A6D8',
  '#D9A679',
]
const NEXORA = '#9AA3B5'
export const NO_STACK = '#C3C8D4'

/** Une couleur par stack, attribuée dans l'ordre alphabétique. */
export function stackColors(view: View): Map<string, string> {
  const names = [...new Set(view.services.map((s) => s.stack))].filter((n) => n && n !== 'nexora').sort()
  return new Map([
    ['nexora', NEXORA],
    ['', NO_STACK],
    ...names.map((n, i) => [n, PALETTE[i % PALETTE.length] ?? NO_STACK] as const),
  ])
}

export const published = (s: Service) => s.ports.filter((p) => p.published > 0)

/** Un reverse proxy se reconnaît à son image et au fait qu'il reçoit le web. */
export const isProxy = (s: Service) =>
  /nginx-proxy|traefik|caddy|haproxy|swag|zoraxy/.test(s.image) || published(s).some((p) => p.published === 443)

export type Stack = { name: string; services: Service[]; networks: string[]; volumes: string[] }

export function stacksOf(view: View): Stack[] {
  const byName = new Map<string, Service[]>()
  for (const s of view.services) if (s.stack) byName.set(s.stack, [...(byName.get(s.stack) ?? []), s])
  return [...byName]
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([name, services]) => ({
      name,
      services,
      networks: view.networks.filter((n) => n.stack === name).map((n) => n.name),
      volumes: view.volumes.filter((v) => v.stack === name).map((v) => v.name),
    }))
}
