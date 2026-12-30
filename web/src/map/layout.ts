import type { Service, View } from '../api/client'
import { exposed, type Group, idleMembers, proxyOf } from '../lib/infra'

/** Disposition automatique de la carte. Fonction pure : même vue, même dessin. */

export const COL = 196
export const ROW = 154
/** Hauteur, sous le centre d'une icône, où une ligne passe entre un nom et l'icône suivante. */
const CHANNEL = 97
const PAD_X = 84
const HEAD = 34
const PAD_TOP = 48
const PAD_BOTTOM = 98
const GUTTER = 96
const GAP = 26
const FRAME_HEAD = 46
const LANE = 9
const APART = 68 // entre deux cadres, marge intérieure comprise
const NODE = 47 // du centre au bord d'une icône
const RADIUS = 14
const WIRE = 7 // écart entre deux lignes de réseau voisines

export type Placed = { id: string; x: number; y: number; hub: boolean }
export type Kind = Service['orchestrator']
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
  stack: string
  d: string
  end: [number, number]
  mid: [number, number]
}
/**
 * La ligne d'un réseau dont un service au moins ne s'en sert pas, avec une prise par service.
 * Un réseau entièrement utilisé n'en a pas : ses appels suffisent à le montrer.
 */
export type Wire = {
  name: string
  d: string
  plugs: { id: string; x: number; y: number }[]
  mid: [number, number]
}
export type Layout = {
  w: number
  h: number
  /** Un cadre par orchestrateur. */
  frames: Omit<Box, 'stack'>[]
  boxes: Box[]
  nodes: Placed[]
  edges: Edge[]
  wires: Wire[]
}

export const VISITORS = 'visiteurs'

type Pair = { from: string; to: string; port: number; via: string; host: string; entries: string[]; broken: boolean }
type Block = {
  kind: Kind
  stack: string
  w: number
  h: number
  rows: number
  cells: { id: string; col: number; row: number }[]
}
// `above` : la hauteur où une ligne peut passer au-dessus du service.
type Spot = {
  x: number
  y: number
  left: number
  right: number
  first: boolean
  last: boolean
  column: number
  above: number
}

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
    kind: services[0]?.orchestrator ?? 'swarm',
    stack: services[0]?.stack ?? '',
    cells,
    rows,
    w: PAD_X * 2 + (cols - 1) * COL,
    h: 0,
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

const span = (points: [number, number][]) =>
  points.reduce((sum, p, i) => {
    const q = points[i - 1] ?? p
    return sum + Math.abs(p[0] - q[0]) + Math.abs(p[1] - q[1])
  }, 0)

/** `networks` ajoute une ligne par réseau où deux services peuvent se joindre sans le faire. */
export function layout(view: View, ratio = 1.7, networks: Group[] = []): Layout {
  const pairs: Pair[] = [
    ...view.links.map((l) => ({ ...l, broken: false })),
    ...view.missed
      .filter((m) => !view.links.some((l) => l.from === m.from && l.to === m.to))
      .map((l) => ({ ...l, broken: true })),
  ]
  const hub = proxyOf(view)
  // Le proxy sort de sa stack seulement s'il y est seul, sinon elle serait coupée en deux.
  const home = (s: Service) => `${s.orchestrator}/${s.stack}`
  const hubAlone = hub && view.services.filter((s) => home(s) === home(hub)).length === 1 ? hub : undefined

  const groups = new Map<string, Service[]>()
  for (const s of view.services) if (s !== hubAlone) groups.set(home(s), [...(groups.get(home(s)) ?? []), s])
  const blocks = [...groups.values()].map((g) => arrange(g, pairs))

  // Les lignes d'un réseau passent au-dessus des services. Chaque rangée a donc
  // besoin d'autant de place que de réseaux qui la traversent.
  const nets = networks.flatMap((n) => {
    const idle = idleMembers(view, n).map((s) => s.id)
    if (idle.length === 0) return []
    // Un seul des services qui s'en servent suffit à raccrocher les autres : ses appels montrent déjà le reste.
    const busy = n.members.filter((s) => !idle.includes(s.id))
    const anchor = busy.find((s) => s === hub) ?? busy[0]
    return [{ ...n, ids: anchor ? [...idle, anchor.id] : idle }]
  })
  const rowKey = new Map<string, string>()
  for (const b of blocks) for (const c of b.cells) rowKey.set(c.id, `${b.kind}/${b.stack}/${c.row}`)
  if (hubAlone) rowKey.set(hubAlone.id, 'proxy')
  const inRow = new Map<string, string[]>()
  for (const n of nets)
    for (const key of new Set(n.ids.map((id) => rowKey.get(id) ?? '')))
      inRow.set(key, [...(inRow.get(key) ?? []), n.name])
  const thickest = Math.max(0, ...[...inRow].filter(([key]) => key !== 'proxy').map(([, names]) => names.length))
  const row = ROW + thickest * WIRE
  const head = HEAD + (thickest > 0 ? 8 + thickest * WIRE : 0)
  for (const b of blocks) b.h = head + PAD_TOP + PAD_BOTTOM + (b.rows - 1) * row

  // Nexora passe en dernier : ce sont vos services qu'on vient voir.
  blocks.sort(
    (a, b) =>
      Number(a.stack.startsWith('nexora')) - Number(b.stack.startsWith('nexora')) ||
      b.h - a.h ||
      b.w - a.w ||
      a.stack.localeCompare(b.stack),
  )

  // Chaque orchestrateur a son cadre. Celui du proxy passe en premier, près de l'extérieur.
  const present = new Set(view.services.map((s) => s.orchestrator))
  const order: Kind[] = [...(hubAlone ? [hubAlone.orchestrator] : []), 'kubernetes', 'swarm', 'compose']
  const kinds = [...new Set(order)].filter((k) => present.has(k))
  const lead = hubAlone ? 190 : 40
  type Zone = ReturnType<typeof pack>
  const score = (zones: Zone[]) =>
    Math.max(
      (zones.reduce((sum, z) => sum + z.w + GUTTER + APART, 0) + lead + 100) / ratio,
      Math.max(0, ...zones.map((z) => z.h)) + 120,
    )
  // Essayer tous les nombres de colonnes et garder ce qui remplit le mieux l'écran.
  const zones = kinds
    .map((k) => blocks.filter((b) => b.kind === k))
    .map((mine) => [1, 2, 3, 4, 5, 6].filter((n) => n <= Math.max(1, mine.length)).map((n) => pack(mine, n)))
    .reduce<Zone[][]>((all, options) => all.flatMap((head) => options.map((o) => [...head, o])), [[]])
    .reduce((a, b) => (score(b) < score(a) ? b : a))
  const columns = zones.flatMap((z, zone) => z.columns.map((blocks, i) => ({ blocks, zone, w: z.widths[i] ?? 0 })))

  const entries = view.services.filter((s) => exposed(s).length > 0)
  const frameX = 190

  // Les liens qui changent de colonne passent par des couloirs au-dessus des stacks.
  const columnOf = new Map<string, number>()
  columns.forEach(({ blocks }, i) => {
    for (const b of blocks) for (const c of b.cells) columnOf.set(c.id, i)
  })
  // Le proxy se branche dans la gouttière de la première colonne.
  const wireColumn = (id: string) => Math.max(0, columnOf.get(id) ?? 0)
  const trunks = new Map<number, string[]>()
  const wide = nets.filter((n) => new Set(n.ids.map(wireColumn)).size > 1).map((n) => n.name)
  for (const n of nets) {
    if (new Set(n.ids.map((id) => rowKey.get(id))).size < 2) continue
    for (const c of new Set(n.ids.map(wireColumn))) trunks.set(c, [...(trunks.get(c) ?? []), n.name])
  }
  const spare = Math.max(0, ...[...trunks.values()].map((t) => t.length)) * WIRE
  const gutter = GUTTER + spare
  const originX = frameX + lead + GUTTER / 2 + spare
  if (hubAlone) columnOf.set(hubAlone.id, -1)
  const all: Pair[] = [
    ...entries.map((s) => ({
      from: VISITORS,
      to: s.id,
      port: exposed(s)[0]?.published ?? 0,
      via: '',
      host: '',
      entries: [],
      broken: false,
    })),
    ...pairs,
  ]
  const homeOf = new Map(view.services.map((s) => [s.id, home(s)]))
  const far = all.filter((p) => {
    const a = p.from === VISITORS ? -1 : (columnOf.get(p.from) ?? 0)
    const b = columnOf.get(p.to) ?? 0
    return b !== a + 1 && homeOf.get(p.from) !== homeOf.get(p.to)
  }).length
  const lanes = far * LANE + wide.length * WIRE + (far + wide.length > 0 ? 14 : 0)

  const boxes: Box[] = []
  const nodes: Placed[] = []
  const spots = new Map<string, Spot>()
  const top = FRAME_HEAD + lanes
  let x = originX
  const lefts: number[] = []
  const edgesOf = zones.map((_, i) => ({ left: frameX, right: i === 0 ? frameX + lead - 10 : frameX }))
  columns.forEach(({ blocks: column, zone, w: width }, i) => {
    let y = top
    const side = edgesOf[zone]
    if (zone > 0 && columns[i - 1]?.zone !== zone) {
      x += APART
      if (side) side.left = x - spare - GUTTER / 2 - 40
    }
    if (side) side.right = x + width + GUTTER / 2
    lefts.push(x)
    for (const b of column) {
      boxes.push({ kind: b.kind, stack: b.stack, x, y, w: width, h: b.h })
      const last = Math.max(...b.cells.map((c) => c.col))
      for (const c of b.cells) {
        const at = { x: x + PAD_X + c.col * COL, y: y + head + PAD_TOP + c.row * row }
        nodes.push({ id: c.id, ...at, hub: false })
        spots.set(c.id, {
          ...at,
          left: x,
          right: x + width,
          first: c.col === 0,
          last: c.col === last,
          column: i,
          above: c.row === 0 ? y - GAP / 2 : at.y - row + CHANNEL,
        })
      }
      y += b.h + GAP
    }
    x += width + gutter
  })
  const tall = (z: Zone | undefined) => Math.max(z?.h ?? 0, 200)
  const frames = zones.map((z, i) => ({
    kind: kinds[i] ?? 'swarm',
    x: edgesOf[i]?.left ?? frameX,
    y: 0,
    w: (edgesOf[i]?.right ?? 0) - (edgesOf[i]?.left ?? 0),
    h: top + tall(z) + 28,
  }))
  const middleY = top + tall(zones[0]) / 2
  if (hubAlone) {
    const at = { x: frameX + 96, y: middleY }
    nodes.push({ id: hubAlone.id, ...at, hub: true })
    spots.set(hubAlone.id, {
      ...at,
      left: frameX + 40,
      right: frameX + lead - 14,
      first: true,
      last: true,
      column: -1,
      above: middleY - 110,
    })
  }
  if (entries.length > 0) {
    const at = { x: 60, y: middleY }
    nodes.push({ id: VISITORS, ...at, hub: false })
    spots.set(VISITORS, {
      ...at,
      left: 0,
      right: frameX - 34,
      first: true,
      last: true,
      column: -2,
      above: middleY - 110,
    })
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
  const signs: [number, number][] = []
  for (const p of all) {
    const a = spots.get(p.from)
    const b = spots.get(p.to)
    if (!a || !b || a === b) continue
    const end: [number, number] = [b.x - NODE - 6, b.y]
    const points: [number, number][] = [[a.x + NODE + 2, a.y]]
    const sameBox = a.column === b.column && homeOf.get(p.from) === homeOf.get(p.to) && p.from !== VISITORS
    if (sameBox && b.x - a.x === COL) {
      const turn = a.x + COL / 2
      if (a.y !== b.y) points.push([turn, a.y], [turn, b.y])
    } else if (sameBox) {
      const lineY = b.above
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
      const inX = b.left - spare * (b.column >= 0 ? 1 : 0) - GUTTER / 2 + slot(b.column)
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
        const over = middleY - 110 - (inRow.get('proxy') ?? []).length * WIRE - slot(-9)
        points.push([frameX - 24, y], [frameX - 24, over], [inX, over])
      } else points.push([inX, y])
      if (b.first) points.push([inX, b.y])
      else {
        points.push([inX, b.above], [b.x - COL / 2, b.above], [b.x - COL / 2, b.y])
      }
    }
    points.push(end)
    edges.push({
      id: `${p.from}>${p.to}`,
      ...p,
      stack: view.services.find((s) => s.id === p.to)?.stack ?? '',
      d: rounded(points),
      end,
      mid: p.broken ? middle(points, signs) : middle(points),
    })
  }

  type Stop = { id: string; x: number; top: number; y: number; key: string; column: number }
  const trace = (name: string, stops: Stop[]): [number, number][][] => {
    if (stops.length === 0) return []
    const lines = [...new Set(stops.map((s) => s.key))].map((key) => stops.filter((s) => s.key === key))
    const strokes: [number, number][][] = []
    if (lines.length === 1) {
      const [first, last] = [stops.reduce((a, b) => (b.x < a.x ? b : a)), stops.reduce((a, b) => (b.x > a.x ? b : a))]
      strokes.push([
        [first.x, first.top],
        [first.x, first.y],
        [last.x, last.y],
        [last.x, last.top],
      ])
    } else {
      const corridor =
        new Set(stops.map((s) => s.column)).size > 1
          ? FRAME_HEAD + 6 + far * LANE + wide.indexOf(name) * WIRE
          : undefined
      const trunkX = (column: number) => (lefts[column] ?? 0) - 10 - (trunks.get(column) ?? []).indexOf(name) * WIRE
      const columns = [...new Set(stops.map((s) => s.column))].sort((a, b) => a - b)
      const chains = columns.map((column) => {
        const x = trunkX(column)
        const rows = lines
          .filter((l) => l[0]?.column === column)
          .map((l) => l.reduce((a, b) => (Math.abs(b.x - x) > Math.abs(a.x - x) ? b : a)))
          .sort((a, b) => a.y - b.y)
        return { x, rows }
      })
      const ends: [number, number][][] = []
      for (const { x, rows } of chains) {
        const low = rows[rows.length - 1]
        const high = rows[0]
        if (!low || !high) continue
        const chain: [number, number][] = [
          [low.x, low.top],
          [low.x, low.y],
          [x, low.y],
        ]
        if (corridor !== undefined) chain.push([x, corridor])
        else chain.push([x, high.y], [high.x, high.y], [high.x, high.top])
        ends.push(chain)
        for (const r of rows)
          if (r !== low && (corridor !== undefined || r !== high))
            strokes.push([
              [x, r.y],
              [r.x, r.y],
              [r.x, r.top],
            ])
      }
      const [first, last] = [ends[0], ends[ends.length - 1]]
      if (first && last && first !== last) {
        strokes.push([...first, ...[...last].reverse()])
        for (const e of ends.slice(1, -1)) strokes.push(e)
      } else if (first) strokes.push(first)
    }
    for (const s of stops)
      strokes.push([
        [s.x, s.y],
        [s.x, s.top],
      ])
    return strokes
  }
  const wires = nets.map((n): Wire => {
    // Un service présent dans plusieurs réseaux a une prise pour chacun.
    const stops = n.ids.flatMap((id) => {
      const at = spots.get(id)
      if (!at) return []
      const mine = nets.filter((x) => x.ids.includes(id))
      const isHub = id === hubAlone?.id
      const key = rowKey.get(id) ?? ''
      const top = at.y - (isHub ? 55 : NODE)
      return {
        id,
        x: at.x + (mine.findIndex((x) => x.name === n.name) - (mine.length - 1) / 2) * Math.min(12, 70 / mine.length),
        top,
        y: top - 9 - (inRow.get(key) ?? []).indexOf(n.name) * WIRE,
        key,
        column: wireColumn(id),
      }
    })
    const strokes = trace(n.name, stops)
    return {
      name: n.name,
      d: strokes.map(rounded).join(''),
      plugs: stops.map((s) => ({ id: s.id, x: s.x, y: s.top })),
      mid: middle(
        strokes.reduce((a, b) => (span(b) > span(a) ? b : a), strokes[0] ?? []),
        signs,
      ),
    }
  })
  // Les appels impossibles passent dessous, pour ne pas cacher ceux qui marchent.
  edges.sort((a, b) => Number(b.broken) - Number(a.broken))
  return {
    w: Math.max(frameX + 420, ...frames.map((f) => f.x + f.w)) + 30,
    h: Math.max(200, ...frames.map((f) => f.h)) + 10,
    frames,
    boxes,
    nodes,
    edges,
    wires,
  }
}
