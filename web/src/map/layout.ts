import type { Service, View } from '../api/client'
import { exposed, type Group, idleMembers, proxyOf, sitesOf } from '../lib/infra'
import { arrange, FIRST, type Kind, type Placement, place, type Tie } from './place'
import { route, type Slot, type Want } from './route'

/** Disposition automatique de la carte. Fonction pure : même vue, même dessin. */

const CELL = 150
const NODE = 47 // du centre au bord d'une icône
const TITLE = 34 // hauteur du nom d'une stack
const FRAME_HEAD = 40
const RADIUS = 14

export type Placed = { id: string; x: number; y: number; hub: boolean }
export type Box = { kind: Kind; stack: string; x: number; y: number; w: number; h: number }
export type Edge = {
  id: string
  from: string
  to: string
  port: number
  via: string
  host: string
  entries: string[]
  /** L'appel est configuré, mais aucun réseau commun ne le permet. */
  broken: boolean
  /** Le passage est ouvert, mais aucun appel n'y est repéré. */
  idle?: boolean
  /** La mesure du trafic l’a vu servir. */
  measured?: boolean
  stack: string
  d: string
  end: [number, number]
  /** Sens de la flèche : 1 vers la droite, -1 vers la gauche. */
  dir: 1 | -1
  mid: [number, number]
}
/**
 * La ligne d'un réseau dont un service au moins ne s'en sert pas. Elle passe de
 * proche en proche. Un réseau entièrement utilisé n'en a pas : ses appels
 * suffisent à le montrer.
 */
export type Wire = { name: string; ids: string[]; d: string; mid: [number, number] }
/** Un lien en cours de création, là où aucune ligne n'existe encore. */
export type Draft = { id: string; d: string; mid: [number, number] }
export type Layout = {
  w: number
  h: number
  /** Un cadre par orchestrateur. */
  frames: Omit<Box, 'stack'>[]
  boxes: Box[]
  nodes: Placed[]
  edges: Edge[]
  wires: Wire[]
  drafts: Draft[]
  placement: Placement
}

export const VISITORS = 'visiteurs'

type Pair = {
  from: string
  to: string
  port: number
  via: string
  host: string
  entries: string[]
  broken: boolean
  idle?: boolean
  /** La mesure du trafic l’a vu servir. */
  measured?: boolean
}

/** Trace une ligne à angles droits, avec des coins arrondis. */
export function rounded(points: [number, number][]): string {
  const pts = points.filter((p, i) => i === 0 || p[0] !== points[i - 1]?.[0] || p[1] !== points[i - 1]?.[1])
  let d = ''
  pts.forEach((p, i) => {
    const before = pts[i - 1]
    const after = pts[i + 1]
    if (!before) d += `M${p[0]} ${p[1]}`
    else if (!after) d += `L${p[0]} ${p[1]}`
    else {
      const toward = (q: [number, number]): [number, number] => {
        const len = Math.hypot(q[0] - p[0], q[1] - p[1])
        const r = Math.min(RADIUS, len / 2) / len
        return [p[0] + (q[0] - p[0]) * r, p[1] + (q[1] - p[1]) * r]
      }
      const a = toward(before)
      const b = toward(after)
      d += `L${a[0]} ${a[1]}Q${p[0]} ${p[1]} ${b[0]} ${b[1]}`
    }
  })
  return d
}

/** Le milieu du plus long segment, décalé si une autre étiquette s'y trouve déjà. */
function middle(points: [number, number][], taken: [number, number][] = []): [number, number] {
  let from: [number, number] = points[0] ?? [0, 0]
  let to = from
  for (let i = 1; i < points.length; i++) {
    const [a, b] = [points[i - 1], points[i]]
    if (a && b && Math.hypot(a[0] - b[0], a[1] - b[1]) > Math.hypot(from[0] - to[0], from[1] - to[1]))
      [from, to] = [a, b]
  }
  const at = (t: number): [number, number] => [from[0] + (to[0] - from[0]) * t, from[1] + (to[1] - from[1]) * t]
  const free = [0.5, 0.35, 0.65, 0.2, 0.8, 0.1, 0.9]
    .map(at)
    .find((p) => taken.every((q) => Math.hypot(p[0] - q[0], p[1] - q[1]) > 44))
  const best = free ?? at(0.5)
  taken.push(best)
  return best
}

/** Relie de proche en proche les membres d'un réseau, au plus court. */
function chain(ids: string[], at: Map<string, Slot>): [string, string][] {
  const [first, ...rest] = ids.filter((id) => at.has(id))
  if (!first) return []
  const done = [first]
  const out: [string, string][] = []
  const gap = (a: string, b: string) => {
    const [p, q] = [at.get(a), at.get(b)]
    return p && q ? Math.abs(p.col - q.col) + Math.abs(p.row - q.row) * 1.1 : Infinity
  }
  while (rest.length > 0) {
    let best: [string, string] = [first, rest[0] ?? first]
    for (const a of done) for (const b of rest) if (gap(a, b) < gap(...best) - 1e-9) best = [a, b]
    rest.splice(rest.indexOf(best[1]), 1)
    done.push(best[1])
    const [p, q] = [at.get(best[0]), at.get(best[1])]
    out.push(p && q && q.col < p.col ? [best[1], best[0]] : best)
  }
  return out
}

/** Les services d'un même ensemble gardent leur place quand seuls leurs liens changent. */
const same = (p: Placement, services: Service[], hub: string | undefined) => {
  const cells = new Map(p.spots.flatMap((s) => s.cells.map((c) => [c.id, `${s.kind}/${s.stack}`] as const)))
  const mine = services.filter((s) => s.id !== hub)
  return (
    p.hub?.id === hub &&
    cells.size === mine.length &&
    mine.every((s) => cells.get(s.id) === `${s.orchestrator}/${s.stack}`)
  )
}

/**
 * `networks` ajoute une ligne par réseau où deux services peuvent se joindre
 * sans le faire. `kept` est le rangement précédent, `drafts` les liens en cours
 * de création.
 */
export function layout(
  view: View,
  ratio = 1.7,
  networks: Group[] = [],
  kept?: Placement,
  drafts: [string, string][] = [],
): Layout {
  const pairs: Pair[] = [
    ...view.links.map((l) => ({ ...l, broken: false })),
    ...view.missed
      .filter((m) => !view.links.some((l) => l.from === m.from && l.to === m.to))
      .map((l) => ({ ...l, broken: true })),
    ...view.passages
      .filter((p) => p.to && ![...view.links, ...view.missed].some((l) => l.from === p.from && l.to === p.to))
      .map((p) => ({
        from: p.from,
        to: p.to,
        port: p.target,
        via: '',
        host: p.name,
        entries: [],
        broken: false,
        idle: true,
      })),
  ]
  const proxy = proxyOf(view)
  // Le proxy sort de sa stack seulement s'il y est seul, sinon elle serait coupée en deux.
  const home = (s: Service) => `${s.orchestrator}/${s.stack}`
  const hub = proxy && view.services.filter((s) => home(s) === home(proxy)).length === 1 ? proxy : undefined

  const nets = networks.flatMap((n) => {
    const idle = idleMembers(view, n).map((s) => s.id)
    if (idle.length === 0) return []
    // Un seul des services qui s'en servent suffit à raccrocher les autres : ses appels montrent déjà le reste.
    const busy = n.members.filter((s) => !idle.includes(s.id))
    const anchor = busy.find((s) => s === proxy) ?? busy[0]
    return [{ name: n.name, ids: anchor ? [...idle, anchor.id] : idle }]
  })

  let placement = kept && same(kept, view.services, hub?.id) ? kept : undefined
  if (!placement) {
    const groups = new Map<string, Service[]>()
    for (const s of view.services) if (s !== hub) groups.set(home(s), [...(groups.get(home(s)) ?? []), s])
    const blocks = [...groups.values()].map((g) => arrange(g, pairs))
    // Chaque orchestrateur a son cadre. Celui du proxy passe en premier.
    const present = new Set(view.services.map((s) => s.orchestrator))
    const order: Kind[] = [...(hub ? [hub.orchestrator] : []), 'kubernetes', 'swarm', 'compose']
    const ties: Tie[] = [
      ...pairs.map((p) => ({ from: p.from, to: p.to, weight: p.from === hub?.id ? 0.35 : 1 })),
      ...nets.flatMap((n) =>
        n.ids.flatMap((a, i) =>
          n.ids.slice(i + 1).map((b) => ({ from: a, to: b, weight: 1.2 / Math.max(2, n.ids.length) })),
        ),
      ),
    ]
    placement = place(
      blocks,
      [...new Set(order)].filter((k) => present.has(k)),
      ties,
      hub?.id,
      ratio,
    )
  }
  const { cols, rows, spots, frames: kinds } = placement

  const slots: Slot[] = spots.flatMap((s) => s.cells.map((c) => ({ id: c.id, col: s.col + c.col, row: s.row + c.row })))
  const entries = view.services.filter((s) => exposed(s).length > 0 || sitesOf(view, s).length > 0)
  const row = placement.hub?.row ?? Math.floor(((kinds[0]?.rows ?? 1) - 1) / 2)
  if (placement.hub) slots.push({ id: placement.hub.id, col: 1, row })
  if (entries.length > 0) slots.push({ id: VISITORS, col: 0, row })
  const at = new Map(slots.map((s) => [s.id, s]))

  const all: Pair[] = [
    ...entries.map((s) => ({
      from: VISITORS,
      to: s.id,
      port: exposed(s)[0]?.published ?? 0,
      via: '',
      host: '',
      entries: sitesOf(view, s),
      broken: false,
    })),
    ...pairs,
  ].filter((p) => p.from !== p.to && at.has(p.from) && at.has(p.to))
  const wires = nets.map((n) => ({ ...n, legs: chain(n.ids, at) }))
  const wants: Want[] = [
    ...all.map((p) => ({ id: `${p.from}>${p.to}`, from: p.from, to: p.to, plain: false })),
    ...wires.flatMap((n) => n.legs.map(([from, to], i) => ({ id: `${n.name}#${i}`, from, to, plain: true }))),
    ...drafts.map(([from, to]) => ({ id: `~${from}>${to}`, from, to, plain: true })),
  ]

  const starts = new Set(spots.map((s) => s.row))
  const heads = new Set(kinds.map((f) => f.row))
  const lead = placement.hub ? 0 : -CELL + 30 // sans proxy, sa colonne se replie
  const drawn = route(wants, slots, spots, cols, rows, {
    cell: CELL,
    aisle: 40,
    gap: 18,
    above: Array.from({ length: rows }, (_, r) => (starts.has(r) ? TITLE : 4) + NODE + 8),
    below: NODE + 50,
    rowGap: Array.from({ length: rows + 1 }, (_, r) => (r > 0 && heads.has(r) ? 22 : 0)),
    rowPad: Array.from({ length: rows + 1 }, (_, r) => (heads.has(r) ? FRAME_HEAD : 0)),
    colPad: [entries.length > 0 ? 0 : -CELL, 0, lead],
    reach: (id) => (id === placement?.hub?.id ? NODE + 10 : id === VISITORS ? NODE + 8 : NODE + 3),
  })
  const lineOf = new Map(drawn.lines.map((l) => [l.id, l]))
  const { cx, ys, band, size } = drawn

  const boxes = spots.map((s): Box => {
    const [left, right] = [cx[s.col] ?? 0, cx[s.col + s.cols - 1] ?? 0]
    const y = (ys[2 * s.row + 1] ?? 0) - TITLE - NODE - 4
    const bottom = (ys[2 * (s.row + s.rows - 1) + 1] ?? 0) + NODE + 50
    return {
      kind: s.kind,
      stack: s.stack,
      x: left - CELL / 2 - 6,
      y,
      w: right - left + CELL + 12,
      h: bottom - y,
    }
  })
  // Sans proxy ni extérieur, les deux premières colonnes sont repliées : le cadre suit ses stacks.
  const left = Math.min(
    (cx[FIRST - 1] ?? 0) + (placement.hub ? -CELL / 2 - 14 : CELL / 2 - 4),
    ...boxes.map((b) => b.x - 20),
  )
  const frames = kinds.map((f) => {
    const y = f.row === 0 ? 0 : (ys[2 * f.row] ?? 0) + (band[f.row] ?? 0) / 2
    const last = ys[2 * (f.row + f.rows - 1) + 1] ?? 0
    return { kind: f.kind, x: left, y, w: size.w - left - 4, h: last + NODE + 64 - y }
  })
  const signs: [number, number][] = []
  const edges = all.flatMap((p): Edge[] => {
    const l = lineOf.get(`${p.from}>${p.to}`)
    const end = l?.points[l.points.length - 1]
    if (!l || !end) return []
    return [
      {
        id: l.id,
        ...p,
        stack: view.services.find((s) => s.id === p.to)?.stack ?? '',
        d: rounded(l.points),
        end,
        dir: l.dir,
        mid: p.broken || p.idle ? middle(l.points, signs) : middle(l.points),
      },
    ]
  })
  // Les appels impossibles passent dessous, pour ne pas cacher ceux qui marchent.
  edges.sort((a, b) => Number(b.broken) - Number(a.broken))
  const long = (p: [number, number][]) =>
    p.reduce((sum, q, i) => sum + Math.abs(q[0] - (p[i - 1] ?? q)[0]) + Math.abs(q[1] - (p[i - 1] ?? q)[1]), 0)
  return {
    w: size.w + 10,
    h: Math.max(200, ...frames.map((f) => f.y + f.h)) + 10,
    frames,
    boxes,
    nodes: slots.map((s) => ({
      id: s.id,
      x: cx[s.col] ?? 0,
      y: ys[2 * s.row + 1] ?? 0,
      hub: s.id === placement?.hub?.id,
    })),
    edges,
    wires: wires.map((n) => {
      const parts = n.legs.flatMap((_, i) => {
        const l = lineOf.get(`${n.name}#${i}`)
        return l ? [l.points] : []
      })
      return {
        name: n.name,
        ids: n.ids,
        d: parts.map(rounded).join(''),
        mid: middle(
          parts.reduce((a, b) => (long(b) > long(a) ? b : a), parts[0] ?? []),
          signs,
        ),
      }
    }),
    drafts: drafts.flatMap(([from, to]) => {
      const l = lineOf.get(`~${from}>${to}`)
      return l ? [{ id: `${from}>${to}`, d: rounded(l.points), mid: middle(l.points) }] : []
    }),
    placement,
  }
}
