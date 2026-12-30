import { type PointerEvent, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type { Metrics, Service, View } from '../api/client'
import { bytes, percent, plural } from '../lib/format'
import { exposed, type Grouping, groupServices, portLabel, STATES, TOOLS, troubled } from '../lib/infra'
import { special } from '../lib/logos'
import { ServiceLogo } from '../ui/parts'
import { type Edge, layout, VISITORS } from './layout'

type Camera = { x: number; y: number; k: number }
type Props = {
  view: View
  metrics: Metrics | null
  by: Grouping
  selected: string | undefined
  focus: string | undefined
  onSelect: (id: string | undefined) => void
  onFocus: (stack: string | undefined) => void
}

const MIN = 0.2
const MAX = 2
const clamp = (k: number) => Math.min(MAX, Math.max(MIN, k))

function clusterTitle(view: View, metrics: Metrics | null): string {
  const node = view.nodes[0]
  if (view.nodes.length > 1) return plural(view.nodes.length, 'serveur')
  const use = node && metrics?.nodes[node.id]
  if (!node) return ''
  return use
    ? `${node.name}, processeur ${percent(use.cpu)}, mémoire ${bytes(use.memoryUsed)} sur ${bytes(use.memoryTotal)}`
    : node.name
}

export function InfraMap({ view, metrics, by, selected, focus, onSelect, onFocus }: Props) {
  const box = useRef<HTMLDivElement>(null)
  const [size, setSize] = useState({ w: 0, h: 0 })
  const [cam, setCam] = useState<Camera>({ x: 0, y: 0, k: 1 })
  const [hover, setHover] = useState<string>()
  const moved = useRef(false)
  const drag = useRef<{ x: number; y: number; cam: Camera } | null>(null)

  const ratio = size.h > 0 ? Math.round((size.w / size.h) * 5) / 5 : 1.7
  // La disposition ne dépend pas de l'état des services : une panne ne fait rien bouger.
  const shape =
    view.services.map((s) => `${s.id}${s.name}${s.stack}${s.image}${exposed(s).map((p) => p.published)}`).join() +
    view.links.map((l) => l.from + l.to).join()
  const { groups, colors } = useMemo(() => groupServices(view, by), [view, by])
  const wired = by === 'networks'
  const wiring = wired ? groups.map((g) => g.name + g.members.map((s) => s.id)).join() : ''
  const map = useMemo(() => layout(view, ratio, wired ? groups : []), [shape, wiring, ratio])
  const services = useMemo(() => new Map(view.services.map((s) => [s.id, s])), [view])

  const fit = useCallback(() => {
    if (size.w === 0) return
    const k = clamp(Math.min((size.w - 24) / map.w, (size.h - 24) / map.h, 1.25))
    setCam({ k, x: (size.w - map.w * k) / 2, y: (size.h - map.h * k) / 2 })
  }, [size, map])

  useLayoutEffect(() => {
    const el = box.current
    if (!el) return
    const watch = new ResizeObserver(() => setSize({ w: el.clientWidth, h: el.clientHeight }))
    watch.observe(el)
    return () => watch.disconnect()
  }, [])
  useLayoutEffect(() => {
    if (!moved.current) fit()
  }, [fit])

  const zoom = useCallback((factor: number, cx: number, cy: number) => {
    moved.current = true
    setCam((c) => {
      const k = clamp(c.k * factor)
      return { k, x: cx - ((cx - c.x) * k) / c.k, y: cy - ((cy - c.y) * k) / c.k }
    })
  }, [])
  useEffect(() => {
    const el = box.current
    if (!el) return
    // React pose un écouteur passif, qui ne peut pas empêcher la page de défiler.
    const wheel = (e: WheelEvent) => {
      e.preventDefault()
      const r = el.getBoundingClientRect()
      zoom(Math.exp(-e.deltaY * (e.deltaMode === 1 ? 0.05 : 0.0015)), e.clientX - r.left, e.clientY - r.top)
    }
    el.addEventListener('wheel', wheel, { passive: false })
    return () => el.removeEventListener('wheel', wheel)
  }, [zoom])

  const down = (e: PointerEvent) => {
    if (e.button !== 0 || (e.target as Element).closest('button, .hit')) return
    drag.current = { x: e.clientX, y: e.clientY, cam }
    e.currentTarget.setPointerCapture(e.pointerId)
  }
  const move = (e: PointerEvent) => {
    const d = drag.current
    if (!d) return
    if (Math.abs(e.clientX - d.x) + Math.abs(e.clientY - d.y) > 4) moved.current = true
    setCam({ ...d.cam, x: d.cam.x + e.clientX - d.x, y: d.cam.y + e.clientY - d.y })
  }
  const up = (e: PointerEvent) => {
    const d = drag.current
    drag.current = null
    if (d && Math.abs(e.clientX - d.x) + Math.abs(e.clientY - d.y) <= 4) onSelect(undefined)
  }

  const focused = groups.find((g) => g.name === focus)
  const member = (id: string) => focused?.members.some((s) => s.id === id) ?? false
  // Un réseau ne montre que ses membres. Une stack montre aussi ce qui l'entoure.
  const inFocus = (id: string) =>
    !focused || member(id) || (!wired && map.edges.some((e) => touches(e, id) && (member(e.from) || member(e.to))))
  const joins = (name: string, id: string) => groups.some((g) => g.name === name && g.members.some((s) => s.id === id))
  const target = hover ?? selected
  const near = (e: Edge) => !target || e.id === target || touches(e, target)
  const wireLit = (name: string) => !target || name === target || joins(name, target)
  const lit = (id: string) =>
    !target ||
    id === target ||
    joins(target, id) ||
    map.wires.some((w) => joins(w.name, target) && joins(w.name, id)) ||
    map.edges.some((e) => (e.id === target || touches(e, target)) && touches(e, id))
  const isWire = map.wires.find((w) => w.name === hover)
  const isEdge = map.edges.find((e) => e.id === hover)
  const text = Math.min(1.6, Math.max(1, 0.8 / cam.k))

  return (
    <div
      className="map"
      ref={box}
      onPointerDown={down}
      onPointerMove={move}
      onPointerUp={up}
      onPointerCancel={() => {
        drag.current = null
      }}
    >
      <div
        className="world"
        style={
          {
            width: map.w,
            height: map.h,
            transform: `translate(${cam.x}px,${cam.y}px) scale(${cam.k})`,
            '--u': text,
          } as React.CSSProperties
        }
      >
        <div className="frame" style={place(map.frame)}>
          <b>{view.orchestrators.map((o) => o.name).join(' et ')}</b>
          <span>{clusterTitle(view, metrics)}</span>
        </div>
        {map.boxes.map((b) => {
          const c = wired ? '#9CA1AD' : (colors.get(b.stack) ?? '#C3C8D4')
          const on = !wired && focus === b.stack
          return (
            <div
              key={b.stack || 'sans'}
              className="stack"
              style={{
                ...place(b),
                borderColor: on ? c : `${c}${wired ? '40' : '26'}`,
                background: `${c}${on ? '14' : '08'}`,
                opacity: focused && !on && !wired ? 0.35 : 1,
              }}
            >
              <button
                type="button"
                style={{ color: c }}
                disabled={!b.stack || wired}
                aria-pressed={on}
                onClick={() => onFocus(on ? undefined : b.stack)}
              >
                {b.stack || 'Sans stack'}
              </button>
            </div>
          )
        })}
        <svg width={map.w} height={map.h} aria-hidden="true">
          {map.wires.map((w) => {
            const strong = target !== undefined && wireLit(w.name)
            const on = focus === w.name
            return (
              <g key={w.name} opacity={focused && !on ? 0.07 : wireLit(w.name) ? 1 : 0.15}>
                <path d={w.d} fill="none" stroke="#0F1013" strokeWidth={strong || on ? 8 : 6} />
                <path
                  d={w.d}
                  fill="none"
                  stroke={colors.get(w.name)}
                  strokeWidth={strong || on ? 4 : 2.8}
                  strokeLinecap="round"
                />
                {w.plugs.map(([x, y]) => (
                  <rect key={x + y} x={x - 4} y={y - 3} width="8" height="7" rx="2" fill={colors.get(w.name)} />
                ))}
                {/* biome-ignore lint/a11y/noStaticElementInteractions: le même choix existe dans la liste au-dessus de la carte */}
                <path
                  className="hit"
                  d={w.d}
                  fill="none"
                  stroke="transparent"
                  strokeWidth="9"
                  onPointerEnter={() => setHover(w.name)}
                  onPointerLeave={() => setHover(undefined)}
                  onClick={() => onFocus(on ? undefined : w.name)}
                />
              </g>
            )
          })}
          {map.edges.map((e) => {
            // Les couleurs désignent les réseaux : les appels restent gris.
            const c = wired ? '#8A909E' : (colors.get(e.stack) ?? '#ECEEF2')
            const line = wired ? 1.6 : 2.4
            const strong = target !== undefined && near(e)
            return (
              <g key={e.id} opacity={inFocus(e.from) && inFocus(e.to) ? (near(e) ? 1 : 0.18) : 0.07}>
                <path d={e.d} fill="none" stroke="#0F1013" strokeWidth={strong ? 9 : 7} />
                <path d={e.d} fill="none" stroke={c} strokeWidth={strong ? line * 1.5 : line} strokeLinecap="round" />
                <path d={`M${e.end[0] + 5} ${e.end[1]}l-13 -6.500v13z`} fill={c} />
                <path
                  className="hit"
                  d={e.d}
                  fill="none"
                  stroke="transparent"
                  strokeWidth="18"
                  onPointerEnter={() => setHover(e.id)}
                  onPointerLeave={() => setHover(undefined)}
                />
              </g>
            )
          })}
        </svg>
        {map.nodes.map((n) => {
          const s = services.get(n.id)
          if (n.id !== VISITORS && !s) return null
          return (
            <div
              key={n.id}
              className={`node${n.hub ? ' hub' : ''}${selected === n.id ? ' sel' : ''}${s?.state === 'stopped' ? ' off' : ''}`}
              style={{
                left: n.x,
                top: n.y,
                opacity: n.id === VISITORS || inFocus(n.id) ? (lit(n.id) ? 1 : 0.35) : 0.12,
              }}
            >
              {s ? (
                <ServiceNode
                  service={s}
                  title={s.shortName}
                  usage={metrics?.services[s.id]}
                  open={() => onSelect(s.id)}
                  hover={setHover}
                />
              ) : (
                <VisitorNode />
              )}
            </div>
          )
        })}
        {isWire && (
          <div className="tip" style={{ left: isWire.mid[0], top: isWire.mid[1] }}>
            <b>Réseau {isWire.name}</b>
            <span>
              {groups
                .find((g) => g.name === isWire.name)
                ?.members.map((s) => s.shortName)
                .join(', ')}
            </span>
          </div>
        )}
        {isEdge && <Tip edge={isEdge} services={services} />}
      </div>
      <div className="zoom">
        <button type="button" aria-label="Zoomer" onClick={() => zoom(1.25, size.w / 2, size.h / 2)}>
          +
        </button>
        <button type="button" aria-label="Dézoomer" onClick={() => zoom(0.8, size.w / 2, size.h / 2)}>
          −
        </button>
        <button
          type="button"
          onClick={() => {
            moved.current = false
            fit()
          }}
        >
          Tout voir
        </button>
      </div>
      <p className="legend">
        {wired
          ? 'Ligne de couleur : réseau partagé. Flèche grise : un service en appelle un autre.'
          : 'Liens lus dans la configuration des services'}
      </p>
    </div>
  )
}

const touches = (e: Edge, id: string) => e.from === id || e.to === id
const place = (b: { x: number; y: number; w: number; h: number }) => ({ left: b.x, top: b.y, width: b.w, height: b.h })

function ServiceNode({
  service: s,
  title,
  usage,
  open,
  hover,
}: {
  service: Service
  title: string
  usage: { cpu: number; memory: number } | undefined
  open: () => void
  hover: (id?: string) => void
}) {
  const state = STATES[s.state]
  const detail = s.state === 'ok' ? (usage ? `${percent(usage.cpu)}, ${bytes(usage.memory)}` : '') : state.label
  return (
    <>
      <button
        type="button"
        aria-label={`${s.name}, ${state.label}`}
        onClick={open}
        onPointerEnter={() => hover(s.id)}
        onPointerLeave={() => hover(undefined)}
        onFocus={() => hover(s.id)}
        onBlur={() => hover(undefined)}
      >
        <ServiceLogo service={s} size={112} />
      </button>
      <div className="label">
        <b>{title}</b>
        <span className={state.tone}>{detail}</span>
      </div>
      {s.orchestrator !== 'swarm' && <span className={`kind ${s.orchestrator}`}>{TOOLS[s.orchestrator].short}</span>}
      {s.desired > 1 && (
        <span className="count">×{s.running === s.desired ? s.desired : `${s.running}/${s.desired}`}</span>
      )}
      {troubled(s) && (
        <svg className="warn" viewBox="0 0 24 24" aria-hidden="true">
          <path
            d="M12 2.500L23 21.500H1z"
            fill={s.state === 'down' ? '#FF6A5C' : '#FFC845'}
            stroke="#101114"
            strokeWidth="1.500"
          />
          <path d="M12 9v6M12 17.200v1.600" stroke="#2A2106" strokeWidth="2.200" />
        </svg>
      )}
    </>
  )
}

function VisitorNode() {
  return (
    <>
      <span className="tile still" style={{ width: 112, height: 112 }}>
        <img src={special('visiteurs')} width={112} height={112} alt="" draggable={false} />
      </span>
      <div className="label">
        <b>Extérieur</b>
        <span>ports ouverts</span>
      </div>
    </>
  )
}

function Tip({ edge, services }: { edge: Edge; services: Map<string, Service> }) {
  const to = services.get(edge.to)
  const outside = edge.from === VISITORS
  const ports = to ? exposed(to).map(portLabel) : []
  return (
    <div className="tip" style={{ left: edge.mid[0], top: edge.mid[1] }}>
      <b>
        {outside ? 'Extérieur' : services.get(edge.from)?.name} vers {to?.name}
      </b>
      <span>
        {outside
          ? `${ports.length > 1 ? 'ports' : 'port'} ${ports.join(', ')}`
          : `${edge.port ? `port ${edge.port}, ` : ''}d’après la variable ${edge.via}`}
      </span>
    </div>
  )
}
