import type { Service, View } from '../api/client'
import { proxyOf, published } from '../lib/infra'

/** Disposition automatique de la carte. Fonction pure : même vue, même dessin. */

export const COL = 196
export const ROW = 148
/** Hauteur, sous le centre d'une icône, où une ligne passe entre un nom et l'icône suivante. */
const CHANNEL = 92
const PAD_X = 84
const HEAD = 34
const PAD_TOP = 48
const PAD_BOTTOM = 98
const GUTTER = 96
const GAP = 26
const FRAME_HEAD = 46
const LANE = 9
const NODE = 47 // du centre au bord d'une icône
const RADIUS = 14

export type Placed = { id: string; x: number; y: number; hub: boolean }
export type Box = { stack: string; x: number; y: number; w: number; h: number }
export type Edge = {
  id: string
  from: string
  to: string
  port: number
  via: string
  stack: string
  d: string
  end: [number, number]
  mid: [number, number]
}
export type Layout = { w: number; h: number; frame: Box; boxes: Box[]; nodes: Placed[]; edges: Edge[] }

export const VISITORS = 'visiteurs'

type Pair = { from: string; to: string; port: number; via: string }
type Block = { stack: string; w: number; h: number; cells: { id: string; col: number; row: number }[] }
type Spot = { x: number; y: number; left: number; right: number; first: boolean; last: boolean; column: number }

/** Place les services d'une stack : à gauche ceux qui appellent, à droite ceux qui sont appelés. */
export function arrange(services: Service[], pairs: Pair[]): Block {
  const ids = services.map((s) => s.id)
  const inside = pairs.filter((p) => p.from !== p.to && ids.includes(p.from) && ids.includes(p.to))
  const linked = new Set(inside.flatMap((p) => [p.from, p.to]))

  const depth = new Map<string, number>()
  const visit = (id: string, trail: string[]): number => {
    const known = depth.get(id)
    if (known !== undefined) return known
    const parents = inside.filter((p) => p.to === id && !trail.includes(p.from))
    const d = Math.max(-1, ...parents.map((p) => visit(p.from, [...trail, id]))) + 1
    if (trail.length === 0) depth.set(id, d)
    return d
  }
  for (const id of linked) visit(id, [])

  const cells: Block['cells'] = []
  const rowOf = new Map<string, number>()
  const columns = Math.max(0, ...[...depth.values()].map((d) => d + 1))
  for (let col = 0; col < columns; col++) {
    let free = 0
    const members = ids.filter((id) => depth.get(id) === col)
    const wish = (id: string) =>
      Math.min(...inside.filter((p) => p.to === id).map((p) => rowOf.get(p.from) ?? 0), Infinity)
    members.sort((a, b) => (wish(a) === wish(b) ? 0 : wish(a) - wish(b)))
    for (const id of members) {
      const want = wish(id)
      const row = Math.max(free, Number.isFinite(want) ? want : 0)
      free = row + 1
      rowOf.set(id, row)
      cells.push({ id, col, row })
    }
  }

  const alone = ids.filter((id) => !linked.has(id))
  const start = Math.max(0, ...cells.map((c) => c.row + 1))
  const across = Math.max(columns, Math.min(3, Math.ceil(Math.sqrt(alone.length))))
  alone.forEach((id, i) => {
    cells.push({ id, col: i % across, row: start + Math.floor(i / across) })
  })

  const cols = Math.max(...cells.map((c) => c.col + 1))
  const rows = Math.max(...cells.map((c) => c.row + 1))
  return {
    stack: services[0]?.stack ?? '',
    cells,
    w: PAD_X * 2 + (cols - 1) * COL,
    h: HEAD + PAD_TOP + PAD_BOTTOM + (rows - 1) * ROW,
  }
}

function pack(blocks: Block[], count: number) {
  const heights = Array.from({ length: count }, () => 0)
  const columns: Block[][] = heights.map(() => [])
  for (const b of blocks) {
    const i = heights.indexOf(Math.min(...heights))
    columns[i]?.push(b)
    heights[i] = (heights[i] ?? 0) + b.h + GAP
  }
  const filled = columns.filter((c) => c.length > 0)
  const widths = filled.map((c) => Math.max(...c.map((b) => b.w)))
  return {
    columns: filled,
    widths,
    h: Math.max(0, ...heights) - GAP,
    w: widths.reduce((a, b) => a + b, 0) + GUTTER * (filled.length - 1),
  }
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

/** Le milieu du plus long segment : l'endroit le plus lisible pour une étiquette. */
function middle(points: [number, number][]): [number, number] {
  let best: [number, number] = points[0] ?? [0, 0]
  let longest = -1
  for (let i = 1; i < points.length; i++) {
    const [a, b] = [points[i - 1], points[i]]
    if (!a || !b) continue
    const len = Math.hypot(a[0] - b[0], a[1] - b[1])
    if (len > longest) {
      longest = len
      best = [(a[0] + b[0]) / 2, (a[1] + b[1]) / 2]
    }
  }
  return best
}

/** `homes` donne le cadre de chaque service. Sans lui, c'est sa stack. */
export function layout(source: View, ratio = 1.7, homes?: Map<string, string>): Layout {
  const view = homes
    ? { ...source, services: source.services.map((s) => ({ ...s, stack: homes.get(s.id) ?? '' })) }
    : source
  const pairs: Pair[] = view.links.map((l) => ({ ...l }))
  const hub = proxyOf(view)
  // Le proxy sort de sa stack seulement s'il y est seul, sinon elle serait coupée en deux.
  // Entre réseaux il sort toujours, car il appartient à presque tous.
  const hubAlone =
    hub && homes ? hub : hub && view.services.filter((s) => s.stack === hub.stack).length === 1 ? hub : undefined

  const groups = new Map<string, Service[]>()
  for (const s of view.services) if (s !== hubAlone) groups.set(s.stack, [...(groups.get(s.stack) ?? []), s])
  const blocks = [...groups.values()].map((g) => arrange(g, pairs))
  // Nexora passe en dernier : ce sont vos services qu'on vient voir.
  blocks.sort(
    (a, b) =>
      Number(a.stack.startsWith('nexora')) - Number(b.stack.startsWith('nexora')) ||
      b.h - a.h ||
      b.w - a.w ||
      a.stack.localeCompare(b.stack),
  )

  const candidates = [1, 2, 3, 4, 5, 6].filter((n) => n <= Math.max(1, blocks.length)).map((n) => pack(blocks, n))
  const lead = hubAlone ? 190 : 40
  const score = (p: { w: number; h: number }) => Math.max((p.w + lead + 260) / ratio, p.h + 120)
  const packed = candidates.reduce((a, b) => (score(b) < score(a) ? b : a), candidates[0] ?? pack([], 1))

  const entries = view.services.filter((s) => published(s).length > 0)
  const frameX = 190
  const originX = frameX + lead + GUTTER / 2

  // Les liens qui changent de colonne passent par des couloirs au-dessus des stacks.
  const columnOf = new Map<string, number>()
  packed.columns.forEach((blocks, i) => {
    for (const b of blocks) for (const c of b.cells) columnOf.set(c.id, i)
  })
  if (hubAlone) columnOf.set(hubAlone.id, -1)
  const all: Pair[] = [
    ...entries.map((s) => ({ from: VISITORS, to: s.id, port: published(s)[0]?.published ?? 0, via: '' })),
    ...pairs,
  ]
  const stackOf = new Map(view.services.map((s) => [s.id, s.stack]))
  const far = all.filter((p) => {
    const a = p.from === VISITORS ? -1 : (columnOf.get(p.from) ?? 0)
    const b = columnOf.get(p.to) ?? 0
    return b !== a + 1 && stackOf.get(p.from) !== stackOf.get(p.to)
  }).length
  const lanes = far * LANE + (far > 0 ? 14 : 0)

  const boxes: Box[] = []
  const nodes: Placed[] = []
  const spots = new Map<string, Spot>()
  const top = FRAME_HEAD + lanes
  let x = originX
  packed.columns.forEach((column, i) => {
    let y = top
    const width = packed.widths[i] ?? 0
    for (const b of column) {
      boxes.push({ stack: b.stack, x, y, w: width, h: b.h })
      const last = Math.max(...b.cells.map((c) => c.col))
      for (const c of b.cells) {
        const at = { x: x + PAD_X + c.col * COL, y: y + HEAD + PAD_TOP + c.row * ROW }
        nodes.push({ id: c.id, ...at, hub: false })
        spots.set(c.id, { ...at, left: x, right: x + width, first: c.col === 0, last: c.col === last, column: i })
      }
      y += b.h + GAP
    }
    x += width + GUTTER
  })
  const contentH = Math.max(packed.h, 200)
  const frame: Box = {
    stack: '',
    x: frameX,
    y: 0,
    w: Math.max(420, originX + packed.w + GUTTER / 2 - frameX),
    h: top + contentH + 28,
  }
  const middleY = top + contentH / 2
  if (hubAlone) {
    const at = { x: frameX + 96, y: middleY }
    nodes.push({ id: hubAlone.id, ...at, hub: true })
    spots.set(hubAlone.id, { ...at, left: frameX + 40, right: frameX + lead - 14, first: true, last: true, column: -1 })
  }
  if (entries.length > 0) {
    const at = { x: 60, y: middleY }
    nodes.push({ id: VISITORS, ...at, hub: false })
    spots.set(VISITORS, { ...at, left: 0, right: frameX - 34, first: true, last: true, column: -2 })
  }

  let lane = 0
  const used = new Map<number, number>()
  /** Écarte les lignes parallèles d'une même gouttière. */
  const slot = (key: number) => {
    const n = used.get(key) ?? 0
    used.set(key, n + 1)
    return ((n % 9) - 4) * LANE
  }
  const edges: Edge[] = []
  for (const p of all) {
    const a = spots.get(p.from)
    const b = spots.get(p.to)
    if (!a || !b || a === b) continue
    const end: [number, number] = [b.x - NODE - 6, b.y]
    const points: [number, number][] = [[a.x + NODE + 2, a.y]]
    const sameBox = a.column === b.column && stackOf.get(p.from) === stackOf.get(p.to) && p.from !== VISITORS
    if (sameBox && b.x - a.x === COL) {
      const turn = a.x + COL / 2
      if (a.y !== b.y) points.push([turn, a.y], [turn, b.y])
    } else if (sameBox) {
      const lineY = b.y - ROW + CHANNEL
      points.push([a.x + COL / 2, a.y], [a.x + COL / 2, lineY], [b.x - COL / 2 + 12, lineY], [b.x - COL / 2 + 12, b.y])
    } else {
      // Sortir de la stack d'origine sous le nom du service, sans traverser ses voisins.
      let y = a.y
      if (!a.last) {
        y = a.y + CHANNEL
        points.push([a.x + COL / 2, a.y], [a.x + COL / 2, y])
      }
      // Visiteurs et proxy partagent la gouttière placée avant la première colonne.
      const from = Math.max(a.column, -1)
      const direct = b.column === from + 1 || b.column === a.column + 1
      const inX = b.left - GUTTER / 2 + slot(b.column)
      if (!direct) {
        const outX = a.right + GUTTER / 2 + slot(a.column + 1)
        const laneY = FRAME_HEAD + 6 + lane++ * LANE
        points.push(
          [p.from === VISITORS ? frameX - 24 : outX, y],
          [p.from === VISITORS ? frameX - 24 : outX, laneY],
          [inX, laneY],
        )
        y = laneY
      } else if (p.from === VISITORS && hubAlone && b.column === 0) {
        // Contourner le proxy, qui est sur la même ligne que les visiteurs.
        const over = middleY - 90 - slot(-9)
        points.push([frameX - 24, y], [frameX - 24, over], [inX, over])
      } else points.push([inX, y])
      if (b.first) points.push([inX, b.y])
      else {
        const above = b.y - ROW + CHANNEL
        points.push([inX, above], [b.x - COL / 2, above], [b.x - COL / 2, b.y])
      }
    }
    points.push(end)
    edges.push({
      id: `${p.from}>${p.to}`,
      ...p,
      stack: stackOf.get(p.to) ?? '',
      d: rounded(points),
      end,
      mid: middle(points),
    })
  }
  return { w: frame.x + frame.w + 30, h: frame.h + 10, frame, boxes, nodes, edges }
}
