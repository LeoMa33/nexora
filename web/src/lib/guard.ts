import type { Service, Traffic, View } from '../api/client'
import type { components } from '../api/schema'
import { exposed, isKube, portsOf } from './infra'

export type Outlet = components['schemas']['Outlet']
export type Caller = components['schemas']['Caller']

export const outletText = (o: Outlet) => (o.port ? `${o.host}:${o.port}` : o.host)

/** Lit « api.exemple.com:443 », « 203.0.113.4 » ou une adresse complète copiée du navigateur. */
export function readOutlet(text: string): Outlet | undefined {
  const web = /^(https?):\/\//i.exec(text.trim())
  const bare = text
    .trim()
    .replace(/^[a-z]+:\/\//i, '')
    .replace(/[/?#].*$/, '')
  const six =
    /^\[([0-9a-f:]+)\](?::(\d+))?$/i.exec(bare) ?? (/^[0-9a-f]*:[0-9a-f:]+:[0-9a-f:]*$/i.test(bare) && ['', bare])
  const [, host, port] = six || (/^([^:\s]+)(?::(\d+))?$/.exec(bare) ?? [])
  if (!host || !/[.:]/.test(host) || Number(port ?? 0) > 65535) return
  return { host: host.toLowerCase(), port: Number(port ?? (web ? (web[1]?.toLowerCase() === 'http' ? 80 : 443) : 0)) }
}

/** Une adresse sans port les permet tous. */
export const covers = (list: Outlet[], o: Outlet) =>
  list.some((x) => x.host === o.host && (x.port === 0 || x.port === o.port))

export type Call = Outlet & { /** Vue dans le trafic, et pas seulement écrite dans une variable. */ seen: boolean }

/** Les adresses d'Internet qu'un service appelle, d'après ses variables et le trafic mesuré. */
export function callsOf(s: Service, live: Traffic | null): Call[] {
  const out: Call[] = s.calls.map((c) => ({ ...c, seen: false }))
  for (const l of live?.links ?? []) {
    if (l.from !== s.id || l.to !== '' || !l.host) continue
    const known = out.find((c) => c.host === l.host && (c.port === l.port || c.port === 0))
    if (known) known.seen = true
    else out.push({ host: l.host, port: l.port, seen: true })
  }
  return out
}

/** Les ports sur lesquels un service Kubernetes écoute, côté conteneur. */
export const kubePorts = (view: View, s: Service) =>
  [...new Set([...view.doors.filter((d) => d.service === s.id).map((d) => d.target), ...portsOf(s)])]
    .filter((p) => p > 0)
    .sort((a, b) => a - b)

/** Ceux qui appellent déjà ce service : le choix de départ, pour ne rien casser. */
export function callersNow(view: View, s: Service, live: Traffic | null): Caller[] {
  const out = new Map<string, Set<number>>()
  const add = (from: string, port: number) => {
    const target = view.doors.find((d) => d.service === s.id && d.port === port)?.target ?? port
    out.set(from, (out.get(from) ?? new Set<number>()).add(target))
  }
  const name = (id: string) => {
    const x = view.services.find((y) => y.id === id)
    return x && isKube(x) ? x.name : ''
  }
  for (const l of view.links) if (l.to === s.id && l.from !== s.id) add(name(l.from), l.port)
  for (const l of live?.links ?? []) if (l.to === s.id && l.from !== s.id) add(name(l.from), l.port)
  for (const p of exposed(s)) add('', p.target)
  const all = kubePorts(view, s)
  return [...out]
    .map(([service, ports]) => ({
      service,
      // Un port inconnu : mieux vaut les permettre tous que d'en oublier un.
      ports: [...ports].every((p) => all.includes(p)) ? [...ports].sort((a, b) => a - b) : [],
    }))
    .sort((a, b) => (a.service < b.service ? -1 : 1))
}

/** Lit « 80, 443 ». Rien veut dire tous les ports. */
export function readPorts(text: string): number[] | undefined {
  const list = text.split(/[\s,;]+/).filter(Boolean)
  const ports = list.map(Number)
  return ports.every((p) => Number.isInteger(p) && p > 0 && p < 65536) ? [...new Set(ports)] : undefined
}

export const callerText = (c: Caller) =>
  `${c.service || 'hors du cluster'}${c.ports.length ? ` (${c.ports.join(', ')})` : ''}`

/** Ajoute aux appelants permis celui d'un appel refusé. */
export function letIn(view: View, to: Service, from: Service, port: number): Caller[] {
  const target = view.doors.find((d) => d.service === to.id && d.port === port)?.target ?? port
  const service = isKube(from) ? from.name.replace(/-suivante$/, '') : ''
  const list = to.callers?.list ?? []
  const old = list.find((c) => c.service === service)
  const ports = target && (!old || old.ports.length > 0) ? [...new Set([...(old?.ports ?? []), target])] : []
  return [...list.filter((c) => c !== old), { service, ports }]
}
