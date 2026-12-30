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

/** Une couleur par nom, attribuée dans l'ordre alphabétique. */
function colorsOf(all: Iterable<string>): Map<string, string> {
  const names = [...new Set(all)].sort()
  const own = names.filter(isOwn)
  const others = names.filter((n) => n && !isOwn(n))
  return new Map([
    ['', NO_STACK],
    ...own.map((n) => [n, NEXORA] as const),
    ...others.map((n, i) => [n, PALETTE[i % PALETTE.length] ?? NO_STACK] as const),
  ])
}
const isOwn = (name: string) => name === 'nexora' || name.startsWith('nexora_')
export const stackColors = (view: View) => colorsOf(view.services.map((s) => s.stack))

export const published = (s: Service) => s.ports.filter((p) => p.published > 0)
/** Les ports joignables de l'extérieur, donc sans ceux réservés au serveur. */
export const exposed = (s: Service) => published(s).filter((p) => !p.local)
export const portLabel = (p: Service['ports'][number]) =>
  `${p.published}${p.protocol === 'tcp' ? '' : `/${p.protocol}`}${p.local ? ' (serveur seul)' : ''}`

export const TOOLS: Record<Service['orchestrator'], { name: string; short: string; tone: string }> = {
  swarm: { name: 'Docker Swarm', short: 'Swarm', tone: 'swarm' },
  compose: { name: 'Docker Compose', short: 'Compose', tone: 'compose' },
  kubernetes: { name: 'Kubernetes', short: 'Kubernetes', tone: 'kubernetes' },
}

/** Un reverse proxy se reconnaît à son image et au fait qu'il reçoit le web. */
export const isProxy = (s: Service) =>
  /nginx-proxy|traefik|caddy|haproxy|swag|zoraxy/.test(s.image) || exposed(s).some((p) => p.published === 443)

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

export type Grouping = 'networks' | 'stacks'
export type Group = { name: string; members: Service[] }

/** Les réseaux ou les stacks, avec leurs services et une couleur chacun. */
export function groupServices(view: View, by: Grouping): { groups: Group[]; colors: Map<string, string> } {
  const groups: Group[] =
    by === 'stacks'
      ? stacksOf(view).map((s) => ({ name: s.name, members: s.services }))
      : view.networks
          .filter((n) => !n.ingress)
          .map((n) => ({ name: n.name, members: view.services.filter((s) => s.networks.includes(n.id)) }))
          .filter((g) => g.members.length > 0)
  return { groups, colors: colorsOf(groups.map((g) => g.name)) }
}

/** Les membres d'un réseau dont ni les variables ni NPM ne montrent d'usage. */
export function idleMembers(view: View, group: Group): Service[] {
  const ids = new Set(group.members.map((s) => s.id))
  const used = new Set(view.links.filter((l) => ids.has(l.from) && ids.has(l.to)).flatMap((l) => [l.from, l.to]))
  return ids.size < 2 ? [] : group.members.filter((s) => !used.has(s.id))
}
/** Un domaine tel quel, ou le port d'un flux. */
export const entryLabel = (entry: string) => (entry.startsWith(':') ? `port ${entry.slice(1)}` : entry)

/** Le reverse proxy principal, dessiné à part car il relie tout le reste. */
export const proxyOf = (view: View): Service | undefined =>
  view.services.filter(isProxy).sort((a, b) => exposed(b).length - exposed(a).length)[0]
