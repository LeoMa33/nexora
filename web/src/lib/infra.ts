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
  stateful: 'Répliques à identité fixe',
  pod: 'Pod seul',
}
export const troubled = (s: Service) => s.state === 'down' || s.state === 'degraded'

const PALETTE = [
  '#5CC3F2',
  '#F5BE3D',
  '#A3DB78',
  '#BBA2F2',
  '#4CD6B6',
  '#E3E86B',
  '#F7A6D8',
  '#D9A679',
  '#FF9259',
  '#F2668B',
]
const NEXORA = '#9AA3B5'
export const NO_STACK = '#C3C8D4'

/** Une couleur par nom, attribuée dans l'ordre alphabétique. */
/** Les noms passent par `rank` d'abord : la palette se répète, autant que ce soit sur les moins visibles. */
function colorsOf(all: Iterable<string>, rank: (name: string) => number = () => 0): Map<string, string> {
  const names = [...new Set(all)].sort().sort((a, b) => rank(a) - rank(b))
  const own = names.filter(ownName)
  const others = names.filter((n) => n && !ownName(n))
  return new Map([
    ['', NO_STACK],
    ...own.map((n) => [n, NEXORA] as const),
    ...others.map((n, i) => [n, PALETTE[i % PALETTE.length] ?? NO_STACK] as const),
  ])
}
const ownName = (name: string) => name === 'nexora' || name.startsWith('nexora_')
/** Ce qui fait marcher Nexora ne se modifie pas depuis Nexora. */
export const isOwn = (x: { name: string; stack: string }) => x.stack === 'nexora' || ownName(x.name)
/** Les services, puis les tâches : tout ce qui se sert d'un volume, d'un secret ou d'un réseau. */
export const everyone = (view: View) => [...view.services, ...view.tasks]
export const isKube = (s: Service) => s.orchestrator === 'kubernetes'
/** Ce qui se relie ou se publie depuis Nexora. */
export const linkable = (s: Service) => !isOwn(s)
/** Un appel entre Docker et Kubernetes, ou dans Kubernetes : aucun réseau n'est à régler. */
export const bridged = (a: Service, b: Service) => isKube(a) || isKube(b)
/** L'espace de noms d'un service Kubernetes. */
export const spaceOf = (s: Service) => s.name.split('/')[0] ?? ''
/** Les ports où un service écoute dans son conteneur, d'après ses réglages puis son image. */
export const portsOf = (s?: Service) => [
  ...new Set([...(s?.ports ?? []).map((p) => p.target), ...(s?.exposes ?? [])].filter(Boolean)),
]
export const isDatabase = (s: Service) => /postgres|mariadb|mysql|mongo|timescale|pgvector/.test(s.image)
export const stackColors = (view: View) => colorsOf(view.services.map((s) => s.stack))

export const published = (s: Service) => s.ports.filter((p) => p.published > 0)
/** Les ports joignables de l'extérieur, donc sans ceux réservés au serveur. */
export const exposed = (s: Service) => published(s).filter((p) => !p.local)
export const portLabel = (p: Service['ports'][number]) =>
  `${p.published}${p.protocol === 'tcp' ? '' : `/${p.protocol}`}${p.local ? ' (serveur seul)' : ''}`

export const isTool = (x: unknown): x is Service['orchestrator'] => typeof x === 'string' && x in TOOLS
export const TOOLS: Record<Service['orchestrator'], { name: string; short: string; tone: string }> = {
  swarm: { name: 'Docker Swarm', short: 'Swarm', tone: 'swarm' },
  compose: { name: 'Docker Compose', short: 'Compose', tone: 'compose' },
  kubernetes: { name: 'Kubernetes', short: 'Kubernetes', tone: 'kubernetes' },
}

/** Un reverse proxy se reconnaît à son image et au fait qu'il reçoit le web. */
export const isProxy = (s: Service) =>
  /nginx-proxy|npmplus|traefik|caddy|haproxy|swag|zoraxy/.test(s.image) || exposed(s).some((p) => p.published === 443)

export type Impact = 'none' | 'smooth' | 'brief' | 'cut'
/** Ce que la relance d'un service provoque, avec l'accord éventuel sur son volume. */
export const impactOf = (s: Service, overlap: string[] = []): Impact =>
  s.orchestrator === 'compose' || s.running === 0
    ? 'none'
    : s.relaunch.mode === 'cut' && s.relaunch.optional && overlap.includes(s.id)
      ? 'brief'
      : s.relaunch.mode

export type Stack = {
  name: string
  kind: Service['orchestrator']
  services: Service[]
  networks: string[]
  volumes: string[]
}

export function stacksOf(view: View): Stack[] {
  // Une stack et un espace de noms de Kubernetes peuvent porter le même nom.
  const groups = new Map<string, Service[]>()
  for (const s of view.services)
    if (s.stack) groups.set(`${s.stack}/${s.orchestrator}`, [...(groups.get(`${s.stack}/${s.orchestrator}`) ?? []), s])
  return [...groups]
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([, services]) => {
      const { stack: name, orchestrator: kind } = services[0] as Service
      const inside = (x: { stack: string }) => x.stack === name
      return {
        name,
        kind,
        services,
        networks: view.networks.filter((n) => inside(n) && kind !== 'kubernetes').map((n) => n.name),
        volumes: view.volumes.filter((v) => inside(v) && v.kube === (kind === 'kubernetes')).map((v) => v.name),
      }
    })
}

export type Group = { name: string; members: Service[] }

/** Les réseaux, avec leurs services et une couleur chacun. */
export function groupNetworks(view: View): { groups: Group[]; colors: Map<string, string> } {
  const groups = view.networks
    .filter((n) => !n.ingress)
    .map((n) => ({ name: n.name, members: view.services.filter((s) => s.networks.includes(n.id)) }))
    .filter((g) => g.members.length > 0)
  // Un réseau d'un seul service ne trace aucun lien.
  const lonely = new Set(groups.filter((g) => g.members.length < 2).map((g) => g.name))
  const names = groups.map((g) => g.name)
  return { groups, colors: colorsOf(names, (name) => Number(lonely.has(name))) }
}

/** Les membres d'un réseau dont ni les variables ni NPM ne montrent d'usage. */
export function idleMembers(view: View, group: Group): Service[] {
  // Dans Kubernetes, tout le monde peut joindre tout le monde : le dessiner n'apprendrait rien.
  if (group.members.some(isKube)) return []
  const ids = new Set(group.members.map((s) => s.id))
  const used = new Set(view.links.filter((l) => ids.has(l.from) && ids.has(l.to)).flatMap((l) => [l.from, l.to]))
  return ids.size < 2 ? [] : group.members.filter((s) => !used.has(s.id))
}
/** La carte réduite à une seule stack : ses services et ce qui les relie entre eux. */
export function only(view: View, keep: (s: Service) => boolean): View {
  const services = view.services.filter(keep)
  const ids = new Set(services.map((s) => s.id))
  const inside = (l: { from: string; to: string }) => ids.has(l.from) && ids.has(l.to)
  return {
    ...view,
    services,
    links: view.links.filter(inside),
    missed: view.missed.filter(inside),
    passages: view.passages.filter(inside),
    works: view.works.filter(inside),
    sites: view.sites.filter((x) => ids.has(x.service)),
  }
}

export type Network = View['networks'][number]
/** Pourquoi un service ne peut pas rejoindre un réseau. Vide s'il le peut. */
export function joinable(n: Network, s: Service): string {
  if (isOwn(s)) return 'Ce service fait marcher Nexora'
  if (s.closed) return s.closed
  if (isKube(s) || n.driver === 'kubernetes') return 'Le réseau de Kubernetes est à part de ceux de Docker'
  if (s.orchestrator === 'swarm' && n.scope !== 'swarm') return 'Réseau local, fermé aux services Swarm'
  if (s.orchestrator === 'compose' && n.scope === 'swarm' && !n.attachable) return 'Réservé aux services Swarm'
  return ''
}

/** Les réseaux par lesquels deux services se joignent. L'entrée de Swarm n'en est pas un. */
export const sharedNetworks = (view: View, a: Service, b: Service): Network[] =>
  view.networks.filter((n) => !n.ingress && a.networks.includes(n.id) && b.networks.includes(n.id))

/** Le réseau qu'un appel emprunte : le moins peuplé, qui est le plus souvent celui créé pour lui. */
export function routeOf(view: View, from: Service, to: Service, prefer?: string): Network | undefined {
  const crowd = (n: Network) => view.services.filter((s) => s.networks.includes(n.id)).length
  if (bridged(from, to)) return view.networks.find((n) => n.driver === 'kubernetes')
  const shared = sharedNetworks(view, from, to)
  return shared.find((n) => n.name === prefer) ?? shared.sort((a, b) => crowd(a) - crowd(b))[0]
}

/** Les noms à donner à un service sur un réseau, en plus de son nom complet. `joining` y entre en même temps. */
export function namesOn(view: View, n: Network | undefined, joining: Service[], s: Service, host?: string): string[] {
  const others = view.services.filter((x) => x.id !== s.id && (joining.includes(x) || (n && x.networks.includes(n.id))))
  const free = !others.some((x) => x.shortName === s.shortName || x.name === s.shortName)
  const asked = host?.replace(/^tasks\./, '')
  const names = [free ? s.shortName : '', asked && !/^[\d.]+$|:/.test(asked) ? asked : '']
  return [...new Set(names)].filter((x) => x && x !== s.name)
}

/** Un réseau de `proxy` que `guest` peut rejoindre, pour ne pas relancer le reverse proxy. Le moins peuplé d'abord. */
export function calmNetwork(view: View, proxy: Service, guest: Service): Network | undefined {
  const crowd = (n: Network) => view.services.filter((s) => s.networks.includes(n.id)).length
  return view.networks
    .filter((n) => !isOwn(n) && !n.ingress && proxy.networks.includes(n.id) && !guest.networks.includes(n.id))
    .filter((n) => joinable(n, guest) === '')
    .sort((a, b) => crowd(a) - crowd(b))[0]
}

/** Nexora sait régler les domaines de Nginx Proxy Manager. */
export const isNPM = (s: Service) => /nginx-proxy-manager/.test(s.image)

/** Un certificat couvre un domaine, au besoin par un joker qui ne vaut que pour un niveau. */
export const covers = (names: string[], domain: string) =>
  names.some((n) => n === domain || (n.startsWith('*.') && domain.split('.').slice(1).join('.') === n.slice(2)))

/** Un domaine tel quel, ou le port d'un flux. */
export const entryLabel = (entry: string) => (entry.startsWith(':') ? `port ${entry.slice(1)}` : entry)

/** Le reverse proxy principal, dessiné à part car il relie tout le reste. */
export const proxyOf = (view: View): Service | undefined =>
  view.services.filter(isProxy).sort((a, b) => exposed(b).length - exposed(a).length)[0]

/** Les domaines auxquels Kubernetes répond lui-même pour ce service, ouverts à Internet. */
export const sitesOf = (view: View, s: Service) =>
  view.sites.filter((x) => x.open && x.service === s.id).map((x) => x.host)
