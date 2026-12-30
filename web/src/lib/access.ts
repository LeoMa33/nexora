import { create } from 'zustand'
import type { Service, View } from '../api/client'
import type { components } from '../api/schema'
import { exposed } from './infra'

export type Local = components['schemas']['Local']
export type Firewall = components['schemas']['Firewall']
export type PortRef = components['schemas']['PortRef']

const KEY = 'nexora.ssh'
const read = (): Record<string, string> => {
  try {
    return JSON.parse(localStorage.getItem(KEY) ?? '{}')
  } catch {
    return {}
  }
}

/** Comment vous joignez chaque serveur en SSH. Cela reste dans ce navigateur. */
export const useSSH = create<{ by: Record<string, string>; set: (node: string, to: string) => void }>((set) => ({
  by: read(),
  set: (node, to) =>
    set((s) => {
      const by = { ...s.by, [node]: to }
      try {
        localStorage.setItem(KEY, JSON.stringify(by))
      } catch {
        // Navigation privée : la valeur ne vaut que pour cette page.
      }
      return { by }
    }),
}))

/** La commande qui amène ces ports sur le PC. */
export const tunnel = (ports: number[], to = '') =>
  `ssh -N ${ports.map((p) => `-L ${p}:127.0.0.1:${p}`).join(' ')} ${to.trim() || 'utilisateur@serveur'}`

export const localsOf = (view: View, s: Service): Local[] =>
  view.locals.filter((l) => l.service === s.name && l.compose === (s.orchestrator === 'compose'))

/** Un port libre sur le PC et le serveur, proche de celui du service. */
export function localPort(view: View, target: number): number {
  const taken = new Set([
    7600,
    ...view.locals.map((l) => l.port),
    ...view.services.flatMap((s) => s.ports.map((p) => p.published)),
  ])
  let port = target < 1024 ? 10_000 + target : target
  while (taken.has(port)) port = port < 55_000 ? port + 10_000 : port + 1
  return port
}

export const refKey = (p: PortRef) => `${p.port}/${p.protocol}`

export type Door = PortRef & {
  services: Service[]
  program: string
  open: boolean
  closed: boolean
  ssh: boolean
}

const SWARM: Record<string, string> = {
  '2377/tcp': 'Docker Swarm, commandes entre serveurs',
  '7946/tcp': 'Docker Swarm, liaison entre serveurs',
  '7946/udp': 'Docker Swarm, liaison entre serveurs',
  '4789/udp': 'Docker Swarm, réseaux entre serveurs',
}
export const isClusterPort = (p: PortRef) => refKey(p) in SWARM

/** Les ports d'un serveur : ceux que publient ses services, ceux de ses programmes et ceux déjà fermés. */
export function doors(view: View, node: string, wall?: Firewall): Door[] {
  const all = new Map<string, Door>()
  const door = (p: PortRef) => {
    const key = refKey(p)
    const d = all.get(key) ?? {
      port: p.port,
      protocol: p.protocol,
      services: [],
      program: SWARM[key] ?? '',
      open: false,
      closed: false,
      ssh: false,
    }
    all.set(key, d)
    return d
  }
  for (const s of view.services)
    for (const p of exposed(s)) {
      if (p.protocol !== 'tcp' && p.protocol !== 'udp') continue
      if (p.mode !== 'ingress' && !s.tasks.some((t) => t.nodeId === node)) continue
      const d = door({ port: p.published, protocol: p.protocol })
      if (!d.services.includes(s)) d.services.push(s)
      d.open = true
    }
  for (const p of wall?.ports ?? []) {
    const d = door(p)
    d.open = true
    d.ssh = p.ssh
    d.program ||= p.ssh ? 'SSH' : p.docker ? 'Docker' : p.program || 'système'
  }
  for (const p of wall?.closed ?? []) door(p).closed = true
  return [...all.values()].sort((a, b) => a.port - b.port || a.protocol.localeCompare(b.protocol))
}
