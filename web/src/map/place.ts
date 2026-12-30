import type { Service } from '../api/client'

/**
 * Range les stacks sur une grille commune à toute la carte : les services
 * s'alignent d'une stack à l'autre et chaque cadre a la taille de son contenu.
 */

export type Kind = Service['orchestrator']
export type Tie = { from: string; to: string; weight: number }
type Cell = { id: string; col: number; row: number }
export type Block = { kind: Kind; stack: string; cols: number; rows: number; cells: Cell[] }
export type Spot = Block & { col: number; row: number }
export type Placement = {
  /** Colonnes de la grille, celles de l'extérieur et du proxy comprises. */
  cols: number
  rows: number
  spots: Spot[]
  frames: { kind: Kind; row: number; rows: number }[]
  hub?: { id: string; row: number }
}

/** La première colonne des stacks : l'extérieur puis le proxy les précèdent. */
export const FIRST = 2

/** Place les services d'une stack : à gauche ceux qui appellent, à droite ceux qui sont appelés. */
export function arrange(services: Service[], pairs: { from: string; to: string }[]): Block {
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

  const cells: Cell[] = []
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

  // Les isolés se suivent sur une ligne, en commençant par ceux que l'extérieur appelle.
  const called = (id: string) => Number(!pairs.some((p) => p.to === id)) + Number(pairs.some((p) => p.from === id))
  const alone = ids.filter((id) => !linked.has(id)).sort((a, b) => called(a) - called(b))
  const start = Math.max(0, ...cells.map((c) => c.row + 1))
  const across = Math.max(columns, alone.length <= 3 ? alone.length : Math.ceil(Math.sqrt(alone.length * 1.6)))
  alone.forEach((id, i) => {
    cells.push({ id, col: i % across, row: start + Math.floor(i / across) })
  })
  return {
    kind: services[0]?.orchestrator ?? 'swarm',
    stack: services[0]?.stack ?? '',
    cells,
    cols: Math.max(...cells.map((c) => c.col + 1)),
    rows: Math.max(...cells.map((c) => c.row + 1)),
  }
}

type At = Map<string, { col: number; row: number }>

/** Le prix d'un lien : sa longueur, et un peu plus s'il revient en arrière. */
function price(t: Tie, at: At): number {
  const [a, b] = [at.get(t.from), at.get(t.to)]
  if (!a || !b) return 0
  const across = b.col - a.col
  return t.weight * (Math.max(0, Math.abs(across) - 1) + Math.abs(b.row - a.row) * 0.9 + (across <= 0 ? 0.7 : 0))
}

function fill(order: Block[], width: number, top: number, ties: Map<string, Tie[]>, fixed: At) {
  const heights = Array.from({ length: width }, () => top)
  const at: At = new Map(fixed)
  const spots: Spot[] = []
  let cost = 0
  for (const b of order) {
    let best = { score: Infinity, col: 0, row: 0 }
    for (let col = 0; col + b.cols <= width; col++) {
      const row = Math.max(...heights.slice(col, col + b.cols))
      for (const c of b.cells) at.set(c.id, { col: FIRST + col + c.col, row: row + c.row })
      // Les blocs déjà posés attirent ceux qui leur sont liés.
      const pull = b.cells.reduce((sum, c) => sum + (ties.get(c.id) ?? []).reduce((s, t) => s + price(t, at), 0), 0)
      const hole = heights.slice(col, col + b.cols).reduce((s, h) => s + row - h, 0)
      const score = pull + (row + b.rows) * 1.6 + hole * 0.8 + col * 0.05
      if (score < best.score - 1e-9) best = { score, col, row }
    }
    for (const c of b.cells) at.set(c.id, { col: FIRST + best.col + c.col, row: best.row + c.row })
    heights.fill(best.row + b.rows, best.col, best.col + b.cols)
    spots.push({ ...b, col: FIRST + best.col, row: best.row })
    cost += best.score
  }
  return { spots, at, cost, bottom: Math.max(top, ...heights) }
}

/**
 * `ratio` est la forme de l'écran, `shape` celle d'une case. Même entrée, même
 * rangement : rien n'est tiré au hasard.
 */
export function place(blocks: Block[], kinds: Kind[], ties: Tie[], hub: string | undefined, ratio: number): Placement {
  const near = new Map<string, Tie[]>()
  for (const t of ties) for (const id of [t.from, t.to]) near.set(id, [...(near.get(id) ?? []), t])
  const own = (b: Block) => Number(b.stack.startsWith('nexora'))
  const widest = Math.max(1, ...blocks.map((b) => b.cols))
  const cells = blocks.reduce((sum, b) => sum + b.cols * b.rows, 0)
  let best: (Placement & { score: number }) | undefined
  for (let width = widest; width <= Math.max(widest, Math.min(9, cells)); width++) {
    let at: At = new Map()
    if (hub) at.set(hub, { col: 1, row: 1 })
    let top = 0
    let cost = 0
    const spots: Spot[] = []
    const frames: Placement['frames'] = []
    for (const kind of kinds) {
      // Nexora passe en dernier : ce sont vos services qu'on vient voir.
      let order = blocks
        .filter((b) => b.kind === kind)
        .sort((a, b) => own(a) - own(b) || b.rows - a.rows || b.cols - a.cols || a.stack.localeCompare(b.stack))
      let now = fill(order, width, top, near, at)
      const passes = order.length > 40 ? 1 : 4
      for (let pass = 0, better = true; better && pass < passes; pass++) {
        better = false
        for (let i = 0; i < order.length; i++)
          for (let j = 0; j < order.length; j++) {
            const [a, b] = [order[i], order[j]]
            if (!a || !b || i === j || own(a) || own(b)) continue
            const next = order.filter((_, k) => k !== i)
            next.splice(j, 0, a)
            const tried = fill(next, width, top, near, at)
            if (tried.cost < now.cost - 1e-6) {
              order = next
              now = tried
              better = true
            }
          }
      }
      const bottom = Math.max(now.bottom, top + 1)
      frames.push({ kind, row: top, rows: bottom - top })
      spots.push(...now.spots)
      at = now.at
      top = bottom
      cost += now.cost
    }
    // Remplir l'écran compte autant que rapprocher ce qui est lié.
    const [w, h] = [(width + FIRST) * 200 + 60, top * 205 + frames.length * 50]
    const score = (Math.max(w / ratio, h) / 200) * (4 + blocks.length * 0.5) + cost * 0.25
    if (!best || score < best.score - 1e-9) {
      const frame = frames[0]
      let row = 0
      if (hub && frame) {
        // Le proxy se met en face de ce qu'il dessert.
        const rows = (near.get(hub) ?? [])
          .map((t) => at.get(t.from === hub ? t.to : t.from)?.row ?? 0)
          .sort((a, b) => a - b)
        const middle = rows[Math.floor((rows.length - 1) / 2)] ?? Math.floor((frame.rows - 1) / 2)
        row = Math.min(frame.rows - 1, Math.max(0, middle))
      }
      best = { score, cols: width + FIRST, rows: top, spots, frames, hub: hub ? { id: hub, row } : undefined }
    }
  }
  return best ?? { cols: FIRST, rows: 0, spots: [], frames: [] }
}
