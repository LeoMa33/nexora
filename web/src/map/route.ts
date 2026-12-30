/**
 * Trace les lignes entre les cases de la grille. Elles passent par les couloirs
 * laissés entre les cases, chacune dans sa voie : deux lignes ne se confondent
 * jamais, et un couloir s'élargit avec ce qui y passe.
 */

export type Want = {
  id: string
  from: string
  to: string /** Sans flèche, les deux côtés se valent. */
  plain: boolean
}
export type Slot = { id: string; col: number; row: number }
export type Zone = { col: number; row: number; cols: number; rows: number }
export type Line = { id: string; points: [number, number][] /** Sens de l'arrivée : 1 vers la droite. */; dir: 1 | -1 }
export type Metrics = {
  /** Largeur d'une case, et d'un couloir sans ligne. */
  cell: number
  aisle: number
  /** Du haut d'une rangée au centre de ses icônes, puis de ce centre au bas. */
  above: number[]
  below: number
  gap: number
  /** Espace ajouté avant certains couloirs, après eux, et avant certaines colonnes. */
  rowGap: number[]
  rowPad: number[]
  colPad: number[]
  /** Du centre d'une case au bord de son icône. */
  reach: (id: string) => number
}

// Un couloir vertical `v` précède la colonne v. Un horizontal pair, 2j, précède
// la rangée j ; un impair, 2j+1, traverse le milieu de la rangée j.
type Seg = { line: number; flat: boolean; lane: number; at: number; ends: [End, End] }
type End = { pos: number; turn: -1 | 0 | 1 }
type Trip = { want: Want; segs: Seg[]; a: Slot; b: Slot; out: 1 | -1; into: 1 | -1 }

const STEP = 11
const PORT = 15

export function route(wants: Want[], slots: Slot[], zones: Zone[], cols: number, rows: number, m: Metrics) {
  const at = new Map(slots.map((s) => [s.id, s]))
  const taken = new Set(slots.map((s) => `${s.col},${s.row}`))
  const tall = 2 * rows + 1
  const zoneAt = new Map<string, number>()
  zones.forEach((z, i) => {
    for (let c = z.col; c < z.col + z.cols; c++) for (let r = z.row; r < z.row + z.rows; r++) zoneAt.set(`${c},${r}`, i)
  })
  const zoneOf = (c: number, r: number) => zoneAt.get(`${c},${r}`)
  const busy = new Map<string, number>()

  /** Le plus court chemin, en évitant les virages, les cadres des autres et les couloirs chargés. */
  const find = (w: Want): Trip | undefined => {
    const [a, b] = [at.get(w.from), at.get(w.to)]
    if (!a || !b || a === b) return undefined
    const mine = new Set([zoneOf(a.col, a.row), zoneOf(b.col, b.row)])
    const foreign = (z: number | undefined) => z !== undefined && !mine.has(z)
    const key = (v: number, t: number, flat: number) => (v * tall + t) * 2 + flat
    const cost = new Map<number, number>()
    const back = new Map<number, number>()
    const open: [number, number][] = []
    const push = (k: number, c: number, from: number) => {
      if (c >= (cost.get(k) ?? Infinity) - 1e-9) return
      cost.set(k, c)
      back.set(k, from)
      open.push([c, k])
    }
    push(key(a.col + 1, 2 * a.row + 1, 1), 0, -1)
    if (a.col > 1) push(key(a.col, 2 * a.row + 1, 1), w.plain ? 0.05 : 1.6, -2)
    const goals = new Map<number, number>()
    for (const flat of [0, 1]) {
      goals.set(key(b.col, 2 * b.row + 1, flat), flat ? 0 : 0.7)
      goals.set(key(b.col + 1, 2 * b.row + 1, flat), (flat ? 0 : 0.7) + (w.plain ? 0.05 : 1.6))
    }
    let end = -1
    let least = Infinity
    while (open.length > 0) {
      let i = 0
      for (let k = 1; k < open.length; k++) if ((open[k]?.[0] ?? 0) < (open[i]?.[0] ?? 0)) i = k
      const [c, k] = open.splice(i, 1)[0] ?? [0, 0]
      if (c > (cost.get(k) ?? Infinity)) continue
      if (c >= least) break
      const extra = goals.get(k)
      if (extra !== undefined && c + extra < least) {
        least = c + extra
        end = k
      }
      const flat = k % 2
      const t = Math.floor(k / 2) % tall
      const v = Math.floor(k / 2 / tall)
      const row = Math.floor((t - 1) / 2)
      for (const d of [-1, 1]) {
        const nv = v + d
        const cell = d > 0 ? v : v - 1
        if (nv >= 1 && nv <= cols && cell >= 1 && (t % 2 === 0 || !taken.has(`${cell},${row}`))) {
          const z = t % 2 === 1 ? zoneOf(cell, row) : zoneOf(cell, t / 2 - 1)
          const crossed = t % 2 === 1 ? foreign(z) : foreign(z) && z === zoneOf(cell, t / 2)
          const load = busy.get(`h${t},${cell}`) ?? 0
          push(key(nv, t, 1), c + 1 + (flat ? 0 : 0.7) + (crossed ? 1.5 : 0) + load * 0.12 + (t === 0 ? 0.2 : 0), k)
        }
        const nt = t + d
        if (nt >= 0 && nt < tall) {
          const r = Math.floor((Math.min(t, nt) + (Math.min(t, nt) % 2 ? 0 : 1)) / 2)
          const [l, q] = [zoneOf(v - 1, Math.min(r, rows - 1)), zoneOf(v, Math.min(r, rows - 1))]
          const load = busy.get(`v${v},${Math.min(t, nt)}`) ?? 0
          push(key(v, nt, 0), c + 0.5 + (flat ? 0.7 : 0) + (l === q && foreign(l) ? 0.8 : 0) + load * 0.08, k)
        }
      }
    }
    if (end < 0) return undefined
    const path: [number, number][] = []
    let first = -1
    for (let k = end; k >= 0; k = back.get(k) ?? -1) {
      path.unshift([Math.floor(k / 2 / tall), Math.floor(k / 2) % tall])
      first = back.get(k) ?? -1
    }
    const last = path[path.length - 1] ?? [0, 0]
    for (let i = 1; i < path.length; i++) {
      const [p, q] = [path[i - 1], path[i]]
      if (!p || !q) continue
      const name = p[0] === q[0] ? `v${p[0]},${Math.min(p[1], q[1])}` : `h${p[1]},${Math.min(p[0], q[0])}`
      busy.set(name, (busy.get(name) ?? 0) + 1)
    }
    // Garder les seuls virages.
    const turns = path.filter((p, i) => {
      const [q, r] = [path[i - 1], path[i + 1]]
      return q && r && !((q[0] === p[0] && r[0] === p[0]) || (q[1] === p[1] && r[1] === p[1]))
    })
    const corners = path.length > 1 ? [path[0], ...turns, last] : [path[0]]
    const segs: Seg[] = []
    const seg = (flat: boolean, lane: number): Seg => ({
      line: 0,
      flat,
      lane,
      at: 0,
      ends: [
        { pos: 0, turn: 0 },
        { pos: 0, turn: 0 },
      ],
    })
    segs.push(seg(true, 2 * a.row + 1))
    for (let i = 1; i < corners.length; i++) {
      const [p, q] = [corners[i - 1], corners[i]]
      if (!p || !q) continue
      const flat = p[1] === q[1]
      if (segs[segs.length - 1]?.flat !== flat) segs.push(seg(flat, flat ? q[1] : q[0]))
    }
    if (!segs[segs.length - 1]?.flat) segs.push(seg(true, 2 * b.row + 1))
    return { want: w, segs, a, b, out: first === -2 ? -1 : 1, into: last[0] === b.col ? 1 : -1 }
  }

  const far = (w: Want) => {
    const [a, b] = [at.get(w.from), at.get(w.to)]
    return a && b ? Math.abs(a.col - b.col) + Math.abs(a.row - b.row) + (w.plain ? 0.5 : 0) : 0
  }
  const trips = [...wants]
    .map((w, i) => ({ w, i }))
    .sort((x, y) => far(x.w) - far(y.w) || x.i - y.i)
    .map(({ w }) => find(w))
    .filter((t) => t !== undefined)
  trips.forEach((t, i) => {
    for (const s of t.segs) s.line = i
  })

  // Donner sa voie à chaque ligne, puis sa taille à chaque couloir. Les deux
  // dépendent l'un de l'autre : quelques tours suffisent à les accorder.
  const lanesV = Array.from({ length: cols + 1 }, () => 0)
  const lanesH = Array.from({ length: rows + 1 }, () => 0)
  const xs: number[] = [] // centre de chaque couloir vertical
  const cx: number[] = [] // centre de chaque colonne
  const ys: number[] = [] // centre de chaque couloir horizontal, pairs et impairs
  const band: number[] = [] // hauteur de chaque couloir horizontal
  const size = { w: 0, h: 0 }
  const measure = () => {
    let x = 0
    for (let v = 0; v <= cols; v++) {
      const wide = m.aisle + Math.max(0, (lanesV[v] ?? 0) - 1) * STEP
      x += m.colPad[v] ?? 0
      xs[v] = x + wide / 2
      x += wide
      if (v < cols) {
        cx[v] = x + m.cell / 2
        x += m.cell
      }
    }
    size.w = x
    let y = 0
    for (let r = 0; r <= rows; r++) {
      const wide = m.gap + Math.max(0, (lanesH[r] ?? 0) - 1) * STEP
      y += m.rowGap[r] ?? 0
      ys[2 * r] = y + wide / 2
      band[r] = wide
      y += wide + (m.rowPad[r] ?? 0)
      if (r < rows) {
        ys[2 * r + 1] = y + (m.above[r] ?? 0)
        y += (m.above[r] ?? 0) + m.below
      }
    }
    size.h = y
  }
  const base = (s: Seg) => (s.flat ? ys[s.lane] : xs[s.lane]) ?? 0
  const connect = () => {
    for (const t of trips)
      t.segs.forEach((s, i) => {
        const [prev, next] = [t.segs[i - 1], t.segs[i + 1]]
        const side = (o: Seg, first: boolean): -1 | 0 | 1 => {
          const other = first ? o.ends[0].pos : o.ends[1].pos
          const d = other - (base(s) + s.at)
          return Math.abs(d) < 0.01 ? 0 : d < 0 ? -1 : 1
        }
        const nodeA = (cx[t.a.col] ?? 0) + t.out * m.reach(t.a.id)
        const nodeB = (cx[t.b.col] ?? 0) - t.into * m.reach(t.b.id)
        s.ends[0] = prev ? { pos: base(prev) + prev.at, turn: side(prev, true) } : { pos: nodeA, turn: 0 }
        s.ends[1] = next ? { pos: base(next) + next.at, turn: side(next, false) } : { pos: nodeB, turn: 0 }
      })
  }
  const groups = new Map<string, Seg[]>()
  for (const t of trips)
    for (const s of t.segs) {
      const k = `${s.flat ? 'h' : 'v'}${s.lane}`
      groups.set(k, [...(groups.get(k) ?? []), s])
    }
  const lo = (s: Seg) => Math.min(s.ends[0].pos, s.ends[1].pos)
  const hi = (s: Seg) => Math.max(s.ends[0].pos, s.ends[1].pos)
  const clash = (a: Seg, b: Seg) => lo(a) < hi(b) + 12 && lo(b) < hi(a) + 12
  /** Les croisements créés en mettant a avant b. */
  const crossings = (a: Seg, b: Seg) => {
    const inside = (e: End, s: Seg) => e.pos > lo(s) - 0.5 && e.pos < hi(s) + 0.5
    return (
      b.ends.filter((e) => e.turn < 0 && inside(e, a)).length + a.ends.filter((e) => e.turn > 0 && inside(e, b)).length
    )
  }
  const spread = () => {
    for (const list of groups.values()) {
      list.sort((a, b) => a.at - b.at || a.line - b.line)
      // Chaque ligne cherche la place où elle en croise le moins d'autres.
      for (let pass = 0; pass < 4; pass++) {
        let moved = false
        for (let i = 0; i < list.length; i++) {
          const s = list[i]
          if (!s) continue
          let best = { cost: 0, k: i }
          for (const d of [-1, 1]) {
            let cost = 0
            for (let k = i + d; k >= 0 && k < list.length; k += d) {
              const o = list[k]
              if (!o || !clash(o, s)) continue
              cost += d < 0 ? crossings(s, o) - crossings(o, s) : crossings(o, s) - crossings(s, o)
              if (cost < best.cost) best = { cost, k }
            }
          }
          if (best.k !== i) {
            list.splice(i, 1)
            list.splice(best.k, 0, s)
            moved = true
          }
        }
        if (!moved) break
      }
      const lane: number[] = []
      const team: number[] = []
      list.forEach((s, i) => {
        lane[i] = 0
        team[i] = i
        for (let k = 0; k < i; k++) {
          const o = list[k]
          if (!o || !clash(o, s)) continue
          lane[i] = Math.max(lane[i] ?? 0, (lane[k] ?? 0) + 1)
          const [x, y] = [team[k], team[i]]
          for (let q = 0; q <= i; q++) if (team[q] === y) team[q] = x ?? 0
        }
      })
      let most = 0
      const first = list[0]
      list.forEach((s, i) => {
        const n = Math.max(...lane.filter((_, k) => team[k] === team[i])) + 1
        most = Math.max(most, n)
        const step = s.flat && s.lane % 2 === 1 ? Math.min(PORT, 74 / n) : STEP
        s.at = ((lane[i] ?? 0) - (n - 1) / 2) * step
      })
      if (first && !first.flat) lanesV[first.lane] = most
      else if (first && first.lane % 2 === 0) lanesH[first.lane / 2] = most
    }
  }
  measure()
  for (let i = 0; i < 6; i++) {
    connect()
    connect()
    spread()
    measure()
  }
  connect()

  const lines = trips.map((t): Line => {
    const points: [number, number][] = []
    t.segs.forEach((s, i) => {
      const here = base(s) + s.at
      if (i === 0) points.push([s.ends[0].pos, here])
      const next = t.segs[i + 1]
      const there = next ? base(next) + next.at : s.ends[1].pos
      points.push(s.flat ? [there, here] : [here, there])
    })
    return { id: t.want.id, points, dir: t.into }
  })
  return { lines, cx, ys, band, size }
}
