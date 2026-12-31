import { type RefObject, useEffect, useRef } from 'react'
import type { Request, Traffic } from '../api/client'
import { edgeOf, groupBy, scaleFor, sum } from '../lib/traffic'
import { type Edge, VISITORS } from './layout'

type Camera = { x: number; y: number; k: number }
type Track = { points: [number, number][]; length: number; color: string }
type Dash = { track: string; born: number; bad: boolean; request?: string }

const SPEED = 230 // unités de la carte par seconde
const LENGTH = 15 // un trait
const STEP = 4 // écart entre deux points relevés sur une ligne
const BATCH = 2000 // la mesure écrit toutes les 2 secondes
const BAD = '#FF6A5C'

export const still = () => matchMedia('(prefers-reduced-motion: reduce)').matches

/** Relève des points réguliers sur une ligne : la suivre ne coûte ensuite presque rien. */
function follow(d: string, color: string): Track {
  const path = document.createElementNS('http://www.w3.org/2000/svg', 'path')
  path.setAttribute('d', d)
  const length = path.getTotalLength()
  const points: [number, number][] = []
  for (let at = 0; at <= length + STEP; at += STEP) {
    const p = path.getPointAtLength(Math.min(at, length))
    points.push([p.x, p.y])
  }
  return { points, length, color }
}

const travel = (t: Track) => (t.length / SPEED) * 1000

/**
 * Les requêtes qui circulent. Peu nombreuses, chacune a son trait, qu'un clic
 * ouvre. Au-delà, un trait en représente plusieurs.
 */
export function Particles({
  live,
  edges,
  tint,
  seen,
  cam,
  size,
  pick,
}: {
  live: Traffic
  edges: Edge[]
  tint: (e: Edge) => string
  /** Un lien mis en retrait ne montre pas ses requêtes. */
  seen: (e: Edge) => boolean
  cam: Camera
  size: { w: number; h: number }
  /** Rend la requête dessinée sous un point de la carte. */
  pick: RefObject<((x: number, y: number) => string | undefined) | null>
}) {
  const canvas = useRef<HTMLCanvasElement>(null)
  const dashes = useRef<Dash[]>([])
  const tracks = useRef(new Map<string, Track>())
  const due = useRef(new Map<string, number>())
  const now = useRef({ live, cam })
  now.current = { live, cam }

  const lines = edges.map((e) => [e.id, e.d, tint(e), seen(e)] as const)
  const shape = lines.flat().join()
  useEffect(() => {
    tracks.current = new Map(lines.filter(([, , , on]) => on).map(([id, d, color]) => [id, follow(d, color)]))
  }, [shape])

  useEffect(() => {
    if (still()) return
    const t = performance.now()
    // Un onglet caché ne dessine pas : ne pas y empiler des heures de trafic.
    if (document.hidden) return
    const byEdge = groupBy(live.links, edgeOf)
    const rates = [...byEdge].map(([id, l]) => ({ id, ...sum(l) }))
    const scale = scaleFor(rates.map((r) => r.perMinute))
    const single = scale === 1 && live.kept === 1
    if (single) {
      const first = Math.min(...live.fresh.map((r) => Date.parse(r.at)))
      const start = new Map<string, number>()
      const launch = (r: Request) => {
        const own = t + Math.min(BATCH, Date.parse(r.at) - first)
        let born = Math.max(own, (r.parent && start.get(r.parent)) || 0)
        const entry = tracks.current.get(`${VISITORS}>${r.from}`)
        if (r.public && !r.parent && entry) {
          dashes.current.push({ track: `${VISITORS}>${r.from}`, born, bad: r.failed ?? false, request: r.id })
          born += travel(entry)
        }
        const track = tracks.current.get(edgeOf(r))
        if (track) dashes.current.push({ track: edgeOf(r), born, bad: r.failed ?? false, request: r.id })
        // La suite d'une requête part quand elle arrive.
        start.set(r.id, born + (track ? travel(track) : 0))
      }
      const wait = [...live.fresh].sort((a, b) => Date.parse(a.at) - Date.parse(b.at))
      for (const r of wait) launch(r)
    }
    for (const r of rates) {
      const kinds = byEdge.get(r.id) ?? []
      // En mode détaillé, seules les requêtes web ont leur propre trait.
      const rest = single ? sum(kinds.filter((l) => l.protocol !== 'http' && !(l.from === '' && l.requests > 0))) : r
      // Un échange illisible montre seulement qu'il a lieu.
      const each = rest.perMinute / 60 / scale || (rest.bytes > 20 ? 0.25 : 0)
      if (each === 0 || !tracks.current.has(r.id)) continue
      const gap = 1000 / Math.min(each, 6)
      let next = Math.max(due.current.get(r.id) ?? t + Math.random() * Math.min(gap, BATCH), t)
      const part = rest.requests ? rest.errors / rest.requests : 0
      for (; next < t + BATCH; next += gap * (0.7 + Math.random() * 0.6))
        dashes.current.push({ track: r.id, born: next, bad: Math.random() < part })
      due.current.set(r.id, next)
    }
    dashes.current = dashes.current.slice(-600)
  }, [live])

  useEffect(() => {
    const at = (d: Dash, t: number): [Track, number] | undefined => {
      const track = tracks.current.get(d.track)
      const done = ((t - d.born) / 1000) * SPEED
      return track && done >= 0 && done <= track.length + LENGTH ? [track, done] : undefined
    }
    pick.current = (x, y) => {
      const t = performance.now()
      let best: { id: string; far: number } | undefined
      for (const d of dashes.current) {
        const found = d.request && at(d, t)
        if (!d.request || !found) continue
        const p = found[0].points[Math.min(found[0].points.length - 1, Math.round(found[1] / STEP))]
        const far = p ? Math.hypot(p[0] - x, p[1] - y) : Infinity
        if (far < 26 && (!best || far < best.far)) best = { id: d.request, far }
      }
      return best?.id
    }
    let frame = 0
    const paint = () => {
      frame = requestAnimationFrame(paint)
      const el = canvas.current
      const g = el?.getContext('2d')
      if (!el || !g) return
      const t = performance.now()
      const dpr = devicePixelRatio || 1
      g.setTransform(1, 0, 0, 1, 0, 0)
      g.clearRect(0, 0, el.width, el.height)
      dashes.current = dashes.current.filter((d) => {
        const track = tracks.current.get(d.track)
        return track && t < d.born + travel(track) + 200
      })
      if (dashes.current.length === 0) return
      const c = now.current.cam
      g.setTransform(c.k * dpr, 0, 0, c.k * dpr, c.x * dpr, c.y * dpr)
      g.lineCap = 'round'
      g.lineJoin = 'round'
      for (const d of dashes.current) {
        const found = at(d, t)
        if (!found) continue
        const [track, done] = found
        const a = Math.max(0, Math.floor((done - LENGTH) / STEP))
        const b = Math.min(track.points.length - 1, Math.ceil(done / STEP))
        if (b <= a) continue
        g.beginPath()
        track.points.slice(a, b + 1).forEach(([x, y], i) => {
          if (i === 0) g.moveTo(x, y)
          else g.lineTo(x, y)
        })
        g.strokeStyle = d.bad ? BAD : track.color
        g.globalAlpha = 0.45
        g.lineWidth = 8
        g.stroke()
        g.globalAlpha = 1
        g.strokeStyle = d.bad ? '#FFD9D4' : '#FFFFFF'
        g.lineWidth = 3.2
        g.stroke()
      }
    }
    if (!still()) paint()
    return () => {
      cancelAnimationFrame(frame)
      pick.current = null
    }
  }, [pick])

  const dpr = globalThis.devicePixelRatio || 1
  return (
    <canvas
      ref={canvas}
      className="flows"
      width={size.w * dpr}
      height={size.h * dpr}
      // Entre les lignes et les icônes, mais dessinée à la taille de l'écran.
      style={{ width: size.w, height: size.h, transform: `scale(${1 / cam.k}) translate(${-cam.x}px,${-cam.y}px)` }}
    />
  )
}
