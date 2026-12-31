import type { LinkUsage, Request, Traffic } from '../api/client'
import { VISITORS } from '../map/layout'

/** Range les éléments par clé, dans leur ordre d'arrivée. */
export function groupBy<T>(list: T[], key: (x: T) => string): Map<string, T[]> {
  const out = new Map<string, T[]>()
  for (const x of list) {
    const k = key(x)
    const there = out.get(k)
    if (there) there.push(x)
    else out.set(k, [x])
  }
  return out
}

/** Ce que la carte nomme « visiteurs », la mesure le laisse vide. */
const end = (id: string) => (id === VISITORS ? '' : id)
export const edgeOf = (l: { from: string; to: string }) => `${l.from || VISITORS}>${l.to}`

export type Flux = {
  perMinute: number
  bytes: number
  requests: number
  errors: number
  median: number
  slow: number
  protocols: LinkUsage['protocol'][]
}

const EMPTY: Flux = { perMinute: 0, bytes: 0, requests: 0, errors: 0, median: 0, slow: 0, protocols: [] }

/** Réunit plusieurs mesures. Les durées suivent celle qui a vu passer le plus de requêtes. */
export function sum(list: LinkUsage[]): Flux {
  const main = list.reduce<LinkUsage | undefined>((a, b) => (!a || b.requests > a.requests ? b : a), undefined)
  const out: Flux = { ...EMPTY, median: main?.median ?? 0, slow: main?.slow ?? 0, protocols: [] }
  for (const l of list) {
    out.perMinute += l.perMinute
    out.bytes += l.bytes
    out.requests += l.requests
    out.errors += l.errors
    if (!out.protocols.includes(l.protocol)) out.protocols.push(l.protocol)
  }
  // L'ouverture d'une connexion se voit avant qu'on sache ce qu'elle porte.
  if (out.protocols.some(Boolean)) out.protocols = out.protocols.filter(Boolean)
  return out
}

/** Ce qui passe sur un lien de la carte, ou rien si la mesure est arrêtée. */
export function fluxOf(live: Traffic | null, from: string, to: string): Flux | undefined {
  if (!live?.on) return undefined
  return sum(live.links.filter((l) => l.from === end(from) && l.to === end(to)))
}

const nf = (digits: number) => new Intl.NumberFormat('fr-FR', { maximumFractionDigits: digits })

export function rateText(perMinute: number): string {
  if (perMinute === 0) return 'aucune requête'
  if (perMinute < 1) return 'moins d’une requête par minute'
  if (perMinute < 600) {
    const n = Math.round(perMinute)
    return `${nf(0).format(n)} ${n > 1 ? 'requêtes' : 'requête'} par minute`
  }
  return `${nf(perMinute < 6000 ? 1 : 0).format(perMinute / 60)} requêtes par seconde`
}

export function delayText(ms: number): string {
  if (ms < 1) return 'moins de 1 ms'
  if (ms < 1000) return `${nf(ms < 10 ? 1 : 0).format(ms)} ms`
  return `${nf(ms < 10_000 ? 1 : 0).format(ms / 1000)} s`
}

export function errorText({ requests, errors }: Flux): string {
  if (requests === 0 || errors === 0) return 'aucune'
  const part = (errors / requests) * 100
  return `${nf(0).format(errors)}, soit ${part < 0.1 ? 'moins de 0,1' : nf(part < 10 ? 1 : 0).format(part)} %`
}

export const PROTOCOLS: Record<LinkUsage['protocol'], string> = {
  http: 'HTTP',
  postgres: 'PostgreSQL',
  mysql: 'MySQL ou MariaDB',
  redis: 'Redis',
  '': 'autre ou chiffré',
}

const SCALES = [1, 5, 10, 40, 100, 500, 1000, 5000, 10_000]
/** Au plus tant de traits lancés par seconde, sur toute la carte et sur un seul lien. */
const MOST = 24
const MOST_EACH = 5

/** Combien de requêtes un trait représente, pour que la carte reste lisible. */
export function scaleFor(perMinute: number[]): number {
  const all = perMinute.reduce((a, b) => a + b, 0) / 60
  const top = Math.max(0, ...perMinute) / 60
  return SCALES.find((n) => all / n <= MOST && top / n <= MOST_EACH) ?? SCALES.at(-1) ?? 1
}

/** Ce qu'une requête a obtenu, en un mot. Une requête SQL ou Redis n'a pas de code. */
export const outcome = (r: Request) =>
  r.protocol === 'http' ? (r.code ? String(r.code) : 'coupée') : r.failed ? 'erreur' : 'réussie'

export const toneOf = (r: Request) => (r.failed || r.code >= 500 ? 'bad' : r.code >= 400 ? 'warn' : '')

/** Place une étape dans la durée totale du parcours, en pourcentage. */
export function barOf(step: Request, root: Request): { left: string; width: string } {
  const total = Math.max(root.took, 0.001)
  const left = Math.min(98, Math.max(0, ((Date.parse(step.at) - Date.parse(root.at)) / total) * 100))
  return { left: `${left}%`, width: `${Math.max(2, Math.min(100 - left, (step.took / total) * 100))}%` }
}
