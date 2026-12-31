import {
  type MouseEvent,
  type PointerEvent,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import type { LinkWork, Metrics, Service, Traffic, View } from '../api/client'
import { localsOf } from '../lib/access'
import { bytes, percent, plural } from '../lib/format'
import {
  entryLabel,
  exposed,
  groupNetworks,
  idleMembers,
  linkable,
  portLabel,
  routeOf,
  STATES,
  TOOLS,
  troubled,
} from '../lib/infra'
import { special } from '../lib/logos'
import { delayText, errorText, type Flux, fluxOf, rateText } from '../lib/traffic'
import { ServiceLogo } from '../ui/parts'
import { workWords } from '../ui/Works'
import { type Edge, type Layout, layout, type Placed, VISITORS, type Wire } from './layout'
import { Particles, still } from './Particles'

type Camera = { x: number; y: number; k: number }
type Props = {
  view: View
  metrics: Metrics | null
  selected: string | undefined
  /** La stack ou le réseau mis en avant. */
  stack: string | undefined
  network: string | undefined
  onSelect: (id: string | undefined) => void
  onStack: (name: string | undefined) => void
  /** N'afficher qu'un orchestrateur, ou tous. */
  onTool: (kind: Service['orchestrator'] | undefined) => void
  onNetwork: (name: string | undefined) => void
  /** Ouvrir le détail d'un lien. */
  onEdge: (id: string) => void
  onOutside: () => void
  /** Relier deux points de la carte. */
  onLink: (pair: { from: string; to?: string }) => void
  /** Clic droit sur un élément de la carte. */
  onMenu: (e: MouseEvent, on: Target) => void
  /** Le trafic à dessiner, s'il est mesuré et montré. */
  live: Traffic | null
  onRequest: (id: string) => void
}
export type Target =
  | { kind: 'service'; id: string }
  | { kind: 'outside' }
  | { kind: 'edge'; id: string; from: string; to: string }
  | { kind: 'network'; name: string }
  | { kind: 'stack'; tool: Service['orchestrator']; name: string }
  | { kind: 'frame'; tool: Service['orchestrator'] }
  | { kind: 'map'; fit: () => void }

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

export function InfraMap({
  view,
  metrics,
  selected,
  stack,
  network,
  onSelect,
  onStack,
  onTool,
  onNetwork,
  onEdge,
  onOutside,
  onLink,
  onMenu,
  live,
  onRequest,
}: Props) {
  const box = useRef<HTMLDivElement>(null)
  const [size, setSize] = useState({ w: 0, h: 0 })
  const [cam, setCam] = useState<Camera>({ x: 0, y: 0, k: 1 })
  const [hover, setHover] = useState<string>()
  const [draw, setDraw] = useState<{ from: string; x: number; y: number; over?: string }>()
  const moved = useRef(false)
  const drag = useRef<{ x: number; y: number; cam: Camera } | null>(null)

  const ratio = size.h > 0 ? Math.round((size.w / size.h) * 5) / 5 : 1.7
  // La disposition ne dépend pas de l'état des services : une panne ne fait rien bouger.
  const shape =
    view.services
      .map((s) => `${s.id}${s.name}${s.orchestrator}${s.stack}${s.image}${exposed(s).map((p) => p.published)}`)
      .join() +
    [...view.links, ...view.missed, ...view.passages].map((l) => l.from + l.to).join() +
    view.links.length +
    view.sites.map((x) => x.service + x.host + x.open).join()
  const { groups: nets, colors } = useMemo(() => groupNetworks(view), [view])
  const idle = useMemo(() => new Map(nets.map((g) => [g.name, idleMembers(view, g)])), [view, nets])
  const wiring = nets
    .filter((g) => idle.get(g.name)?.length)
    .map((g) => g.name + g.members.map((s) => s.id))
    .join()
  // Un lien en cours de création se dessine déjà, là où aucun appel n'existe encore.
  const works = view.works.filter((w) => w.from && w.to)
  const drafts = works
    .filter((w) => w.state !== 'done' && !linked(view, w))
    .map((w): [string, string] => [w.from, w.to])
    .filter(([a, b], i, all) => all.findIndex(([c, d]) => a === c && b === d) === i)
  // Les services gardent leur place quand un lien change : la carte ne bouge pas sous les yeux.
  const last = useRef<{ map: Layout; ratio: number }>(undefined)
  const map = useMemo(() => {
    const kept = last.current && Math.abs(Math.log(ratio / last.current.ratio)) < 0.4 ? last.current : undefined
    const next = layout(view, ratio, nets, kept?.map.placement, drafts)
    last.current = { map: next, ratio: kept && next.placement === kept.map.placement ? kept.ratio : ratio }
    return next
  }, [shape, wiring, ratio, drafts.join()])
  const services = useMemo(() => new Map(view.services.map((s) => [s.id, s])), [view])

  const fit = useCallback(() => {
    if (size.w === 0) return
    const k = clamp(Math.min((size.w - 24) / map.w, (size.h - 68) / map.h, 1.25))
    // Le bas reste libre pour la légende.
    setCam({ k, x: (size.w - map.w * k) / 2, y: (size.h - 44 - map.h * k) / 2 })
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
  // Un clic droit dans le vide désigne la stack ou l'orchestrateur qui se trouve dessous.
  const menu = (e: MouseEvent) => {
    const r = box.current?.getBoundingClientRect()
    if (!r) return
    const x = (e.clientX - r.left - cam.x) / cam.k
    const y = (e.clientY - r.top - cam.y) / cam.k
    const under = (b: { x: number; y: number; w: number; h: number }) =>
      x >= b.x && x <= b.x + b.w && y >= b.y && y <= b.y + b.h
    const stack = map.boxes.find((b) => b.stack && under(b))
    const frame = map.frames.find(under)
    onMenu(
      e,
      stack
        ? { kind: 'stack', tool: stack.kind, name: stack.stack }
        : frame
          ? { kind: 'frame', tool: frame.kind }
          : { kind: 'map', fit: seeAll },
    )
  }
  const seeAll = () => {
    moved.current = false
    fit()
  }
  const up = (e: PointerEvent) => {
    const d = drag.current
    drag.current = null
    if (d && Math.abs(e.clientX - d.x) + Math.abs(e.clientY - d.y) <= 4) onSelect(undefined)
  }

  // Tirer un trait d'un service vers un autre pour les relier.
  const pull = (from: string) => (e: PointerEvent) => {
    if (e.type === 'pointerdown') {
      e.stopPropagation()
      e.currentTarget.setPointerCapture(e.pointerId)
    } else if (!draw) return
    const r = box.current?.getBoundingClientRect()
    if (!r) return
    const x = (e.clientX - r.left - cam.x) / cam.k
    const y = (e.clientY - r.top - cam.y) / cam.k
    const over = map.nodes.find((n) => {
      const s = services.get(n.id)
      return (n.id === VISITORS || (s && linkable(s))) && n.id !== from && Math.hypot(n.x - x, n.y - y) < 60
    })?.id
    setDraw({ from, x, y, over })
  }
  const release = () => {
    if (draw?.over) onLink({ from: draw.from, to: draw.over })
    setDraw(undefined)
  }

  const grip = (id: string, title: string, label: string) => (
    <button
      type="button"
      className="grip"
      aria-label={label}
      title={title}
      onPointerDown={pull(id)}
      onPointerMove={pull(id)}
      onPointerUp={release}
      onPointerCancel={() => setDraw(undefined)}
      onClick={(e) => e.detail === 0 && onLink({ from: id })}
    />
  )

  const joins = (name: string, id: string) => nets.some((g) => g.name === name && g.members.some((s) => s.id === id))
  const routes = useMemo(() => {
    const at = (id: string) => view.services.find((s) => s.id === id)
    return new Map(
      [...view.links, ...view.passages].map((l) => {
        const [from, to] = [at(l.from), at(l.to)]
        return [`${l.from}>${l.to}`, from && to && routeOf(view, from, to, network)?.name]
      }),
    )
  }, [view, network])
  // Les couleurs désignent les réseaux, et l'extérieur reste en retrait.
  const tint = (e: Edge) =>
    e.from === VISITORS ? OUTSIDE : e.broken ? BROKEN : (colors.get(routes.get(e.id) ?? '') ?? CALL)
  const focused = network ?? stack
  const member = (id: string) => (network ? joins(network, id) : services.get(id)?.stack === stack)
  // Un réseau ne montre que ses membres. Une stack montre aussi ce qui l'entoure.
  const inFocus = (id: string) =>
    !focused || member(id) || (!network && map.edges.some((e) => touches(e, id) && (member(e.from) || member(e.to))))
  const seen = (e: Edge) => !focused || (network ? routes.get(e.id) === network : member(e.from) || member(e.to))
  const wireSeen = (w: Wire) => !focused || (network ? w.name === network : w.ids.some(member))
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
  const workOf = (e: { from: string; to: string }) => works.find((w) => sameEnds(w, e))
  const busy = new Set(view.works.filter((w) => w.state === 'running').flatMap((w) => w.services))
  const chips = works.flatMap((w) => {
    const line = map.edges.find((e) => sameEnds(w, e)) ?? map.drafts.find((d) => d.id === `${w.from}>${w.to}`)
    return line ? [{ work: w, mid: line.mid }] : []
  })
  // Un trait qui passe se choisit avant la ligne sur laquelle il circule.
  const pick = useRef<((x: number, y: number) => string | undefined) | null>(null)
  const onLine = (e: MouseEvent, id: string) => {
    const r = box.current?.getBoundingClientRect()
    const found = r && pick.current?.((e.clientX - r.left - cam.x) / cam.k, (e.clientY - r.top - cam.y) / cam.k)
    if (found) onRequest(found)
    else onEdge(id)
  }
  // Plus un lien sert, plus il s'épaissit, sans jamais prendre le dessus.
  const weight = (e: Edge) => {
    const n = fluxOf(live, e.from, e.to)?.perMinute ?? 0
    return n > 600 ? Math.min(5, Math.log10(n / 600) * 1.6) : 0
  }
  const text = Math.min(1.6, Math.max(1, 0.8 / cam.k))

  return (
    // biome-ignore lint/a11y/noStaticElementInteractions: les mêmes actions existent dans les pages
    <div
      className="map"
      ref={box}
      onContextMenu={menu}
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
        {map.frames.map((f) => (
          <div key={f.kind} className={`frame ${f.kind}`} style={place(f)} />
        ))}
        {map.boxes.map((b) => {
          const on = b.stack !== '' && stack === b.stack
          return (
            <div
              key={`${b.kind}/${b.stack}`}
              className={`stack${on ? ' on' : ''}`}
              style={{ ...place(b), opacity: stack && !on ? 0.5 : 1 }}
            />
          )
        })}
        <svg width={map.w} height={map.h} aria-hidden="true">
          {map.wires.map((w) => {
            const strong = target !== undefined && wireLit(w.name)
            const on = network === w.name
            return (
              <g key={w.name} opacity={!wireSeen(w) ? 0.07 : wireLit(w.name) ? 1 : 0.15}>
                <path d={w.d} fill="none" stroke="#0F1013" strokeWidth={strong || on ? 8 : 6} />
                <path
                  d={w.d}
                  fill="none"
                  stroke={colors.get(w.name)}
                  strokeWidth={strong || on ? 4 : 2.8}
                  strokeLinecap="round"
                  strokeDasharray="0.1 7"
                />
                {/* biome-ignore lint/a11y/noStaticElementInteractions: le même choix existe dans la liste au-dessus de la carte */}
                <path
                  className="hit"
                  d={w.d}
                  fill="none"
                  stroke="transparent"
                  strokeWidth="9"
                  onPointerEnter={() => setHover(w.name)}
                  onPointerLeave={() => setHover(undefined)}
                  onClick={() => onNetwork(on ? undefined : w.name)}
                  onContextMenu={(e) => onMenu(e, { kind: 'network', name: w.name })}
                />
              </g>
            )
          })}
          {map.edges.map((e) => {
            const running = workOf(e)?.state === 'running'
            const c = running ? WORKING : tint(e)
            const line = (e.from === VISITORS ? 1.4 : 2.4) + weight(e)
            const strong = target !== undefined && near(e)
            return (
              <g key={e.id} opacity={seen(e) ? (near(e) ? 1 : 0.18) : 0.07}>
                <path d={e.d} fill="none" stroke="#0F1013" strokeWidth={strong ? 9 : 7} />
                <path
                  d={e.d}
                  fill="none"
                  stroke={c}
                  strokeWidth={strong ? line * 1.5 : line}
                  strokeDasharray={running ? undefined : e.broken ? '11 7' : e.idle ? '0.1 7' : undefined}
                  strokeLinecap={e.idle ? 'round' : undefined}
                  className={running ? 'flow' : undefined}
                />
                <path d={`M${e.end[0] + 5 * e.dir} ${e.end[1]}l${-13 * e.dir} -6.500v13z`} fill={c} />
                {/* biome-ignore lint/a11y/noStaticElementInteractions: le même détail s'ouvre depuis la fiche du service */}
                <path
                  className="hit"
                  onClick={(x) => onLine(x, e.id)}
                  onContextMenu={(x) => onMenu(x, { kind: 'edge', id: e.id, from: e.from, to: e.to })}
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
          {map.wires.map((w) => {
            return (
              <g
                key={w.name}
                className="caution"
                transform={`translate(${w.mid[0]} ${w.mid[1]}) scale(${text})`}
                opacity={!wireSeen(w) ? 0.07 : wireLit(w.name) ? 1 : 0.15}
              >
                <path d="M0 -8.500L9 7H-9z" />
                <path d="M0 -3v5M0 4.200v.6" />
              </g>
            )
          })}
          {map.drafts.map((d) => (
            <g key={d.id}>
              <path d={d.d} fill="none" stroke="#0F1013" strokeWidth="7" />
              <path
                className={
                  works.some((w) => w.state === 'running' && `${w.from}>${w.to}` === d.id) ? 'flow' : undefined
                }
                d={d.d}
                fill="none"
                stroke={works.some((w) => w.state === 'running' && `${w.from}>${w.to}` === d.id) ? WORKING : BROKEN}
                strokeWidth="2.400"
                strokeDasharray="4 7"
              />
            </g>
          ))}
          {map.edges
            .filter((e) => (e.broken || e.idle) && !workOf(e))
            .map((e) => (
              <g
                key={e.id}
                className={e.broken ? 'caution broken' : 'caution'}
                transform={`translate(${e.mid[0]} ${e.mid[1]}) scale(${e.broken ? text * 1.5 : text})`}
                opacity={seen(e) ? (near(e) ? 1 : 0.18) : 0.07}
              >
                <path d="M0 -8.500L9 7H-9z" />
                <path d="M0 -3v5M0 4.200v.6" />
              </g>
            ))}
        </svg>
        {live && (
          <Particles
            live={live}
            edges={map.edges}
            tint={tint}
            seen={(e) => seen(e) && !e.broken}
            cam={cam}
            size={size}
            pick={pick}
          />
        )}
        {/* Les noms passent au-dessus des lignes, sinon elles les barrent. */}
        {map.frames.map((f, i) => (
          <button
            key={f.kind}
            type="button"
            className={`name ${f.kind}`}
            style={{ left: f.x + 12, top: f.y + 8 }}
            title={map.frames.length > 1 ? `Voir ${TOOLS[f.kind].name} seul` : 'Revoir toute la carte'}
            onClick={() => onTool(map.frames.length > 1 ? f.kind : undefined)}
          >
            <b>{TOOLS[f.kind].name}</b>
            {i === 0 && <span>{clusterTitle(view, metrics)}</span>}
          </button>
        ))}
        {map.boxes.map((b) => {
          const on = b.stack !== '' && stack === b.stack
          return (
            <button
              key={`${b.kind}/${b.stack}`}
              type="button"
              className="name"
              style={{ left: b.x + 8, top: b.y + 5, maxWidth: b.w - 16, opacity: stack && !on ? 0.5 : 1 }}
              title={b.stack}
              disabled={!b.stack}
              aria-pressed={on}
              onClick={() => onStack(on ? undefined : b.stack)}
            >
              {b.stack || (b.kind === 'kubernetes' ? 'Espace par défaut' : 'Sans stack')}
            </button>
          )
        })}
        {map.nodes.map((n) => {
          const s = services.get(n.id)
          if (n.id !== VISITORS && !s) return null
          return (
            // biome-ignore lint/a11y/noStaticElementInteractions: le clic droit part aussi de son bouton
            <div
              key={n.id}
              onContextMenu={(e) => onMenu(e, s ? { kind: 'service', id: s.id } : { kind: 'outside' })}
              className={`node${n.hub ? ' hub' : ''}${selected === n.id ? ' sel' : ''}${s?.state === 'stopped' ? ' off' : ''}${draw?.over === n.id ? ' aim' : ''}${busy.has(n.id) ? ' busy' : ''}`}
              style={{
                left: n.x,
                top: n.y,
                opacity: n.id === VISITORS || inFocus(n.id) ? (lit(n.id) ? 1 : 0.35) : 0.12,
              }}
            >
              {s ? (
                <>
                  <ServiceNode
                    service={s}
                    title={s.shortName}
                    usage={metrics?.services[s.id]}
                    local={localsOf(view, s).length > 0}
                    open={() => onSelect(s.id)}
                    hover={setHover}
                  />
                  {linkable(s) &&
                    grip(
                      s.id,
                      'Tirez vers un service pour les relier, ou vers l’extérieur pour le publier',
                      `Relier ${s.name} à un autre service`,
                    )}
                </>
              ) : (
                <>
                  <VisitorNode open={onOutside} hover={setHover} />
                  {grip(VISITORS, 'Tirez vers un service pour le publier', 'Publier un service')}
                </>
              )}
            </div>
          )
        })}
        {chips.map(({ work: w, mid }) => (
          <span key={w.id} className={`progress ${w.state}`} style={{ left: mid[0], top: mid[1] }}>
            {workWords(w)}
          </span>
        ))}
        {draw && <Draw draw={draw} nodes={map.nodes} />}
        {isWire && (
          <div className="tip" style={{ left: isWire.mid[0], top: isWire.mid[1] }}>
            <b>Réseau {isWire.name}</b>
            <span>
              {nets
                .find((g) => g.name === isWire.name)
                ?.members.map((s) => s.shortName)
                .join(', ')}
            </span>
            <Unused all={isWire.ids.length} idle={idle.get(isWire.name) ?? []} />
          </div>
        )}
        {isEdge && (
          <Tip
            edge={isEdge}
            services={services}
            network={routes.get(isEdge.id)}
            flux={fluxOf(live, isEdge.from, isEdge.to)}
          />
        )}
      </div>
      <div className="zoom">
        <button type="button" aria-label="Zoomer" onClick={() => zoom(1.25, size.w / 2, size.h / 2)}>
          +
        </button>
        <button type="button" aria-label="Dézoomer" onClick={() => zoom(0.8, size.w / 2, size.h / 2)}>
          −
        </button>
        <button type="button" onClick={seeAll}>
          Tout voir
        </button>
      </div>
      <p className="legend">
        {[
          ...(live && !still() ? [{ name: 'requêtes', color: '#FFFFFF', dash: '7 7' }] : []),
          { name: 'appel' },
          { name: 'possible, sans usage repéré', dash: '0.1 6' },
          { name: 'depuis l’extérieur', color: OUTSIDE },
          { name: 'appel impossible', color: BROKEN, dash: '9 5' },
        ].map(({ name, ...key }) => (
          <span key={name}>
            <Key {...key} /> {name}
          </span>
        ))}
        <span>la couleur désigne le réseau</span>
      </p>
    </div>
  )
}

const sameEnds = (a: { from: string; to: string }, b: { from: string; to: string }) =>
  (a.from === b.from && a.to === b.to) || (a.from === b.to && a.to === b.from)
const linked = (view: View, w: LinkWork) => [...view.links, ...view.missed].some((l) => sameEnds(l, w))
const touches = (e: Edge, id: string) => e.from === id || e.to === id
const place = (b: { x: number; y: number; w: number; h: number }) => ({ left: b.x, top: b.y, width: b.w, height: b.h })

function ServiceNode({
  service: s,
  title,
  usage,
  local,
  open,
  hover,
}: {
  service: Service
  title: string
  local: boolean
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
      {local && (
        <svg className="lock" viewBox="0 0 24 24" role="img" aria-label="Ouvert sur votre PC seulement">
          <circle cx="12" cy="12" r="12" fill="#101114" />
          <path d="M7 11h10v7H7zM9 11V8.500a3 3 0 0 1 6 0V11" fill="none" stroke="#ECEEF2" strokeWidth="1.800" />
        </svg>
      )}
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

function VisitorNode({ open, hover }: { open: () => void; hover: (id?: string) => void }) {
  return (
    <>
      <button
        type="button"
        aria-label="Extérieur, ports ouverts et domaines"
        onClick={open}
        onPointerEnter={() => hover(VISITORS)}
        onPointerLeave={() => hover(undefined)}
        onFocus={() => hover(VISITORS)}
        onBlur={() => hover(undefined)}
      >
        <span className="tile" style={{ width: 112, height: 112 }}>
          <img src={special('visiteurs')} width={112} height={112} alt="" draggable={false} />
        </span>
      </button>
      <div className="label">
        <b>Extérieur</b>
        <span>ports ouverts</span>
      </div>
    </>
  )
}

const WORKING = '#5CC3F2'
const BROKEN = '#FF6A5C'
const CALL = '#D8DCE6'
const OUTSIDE = '#5D6370'

function Draw({ draw, nodes }: { draw: { from: string; x: number; y: number; over?: string }; nodes: Placed[] }) {
  const a = nodes.find((n) => n.id === draw.from)
  const b = nodes.find((n) => n.id === draw.over)
  if (!a) return null
  return (
    <svg className="draw" width="1" height="1" aria-hidden="true">
      <path
        d={`M${a.x} ${a.y}L${b?.x ?? draw.x} ${b?.y ?? draw.y}`}
        stroke="#5CC3F2"
        strokeWidth="3"
        strokeDasharray={b ? undefined : '8 6'}
      />
    </svg>
  )
}

function Key({ color = '#5CC3F2', dash }: { color?: string; dash?: string }) {
  return (
    <svg width="30" height="6" aria-hidden="true">
      <path
        d="M2 3h26"
        stroke={color}
        strokeWidth="2.800"
        strokeDasharray={dash}
        strokeLinecap={dash === '9 5' ? 'butt' : 'round'}
      />
    </svg>
  )
}

function Unused({ all, idle }: { all: number; idle: Service[] }) {
  if (idle.length === 0) return null
  return (
    <span className="warn">
      Aucun usage repéré dans les variables ni dans NPM
      {idle.length < all && ` pour ${idle.map((s) => s.shortName).join(', ')}`}
    </span>
  )
}

function Tip({
  edge,
  services,
  network,
  flux,
}: {
  edge: Edge
  services: Map<string, Service>
  network: string | undefined
  flux: Flux | undefined
}) {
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
          ? ports.length > 0
            ? `${ports.length > 1 ? 'ports' : 'port'} ${ports.join(', ')}`
            : 'par les domaines de Kubernetes'
          : edge.idle
            ? `possible à l’adresse ${edge.host}:${edge.port}, aucun usage repéré`
            : `${edge.port ? `port ${edge.port}, ` : ''}d’après ${edge.via ? `la variable ${edge.via}` : edge.measured && edge.entries.length === 0 ? 'le trafic mesuré' : 'la configuration de NPM'}`}
      </span>
      {network && !outside && !(services.get(edge.from)?.orchestrator !== to?.orchestrator) && (
        <span>Passe par le réseau {network}</span>
      )}
      {flux && (flux.requests > 0 || flux.bytes > 0) && (
        <span className={flux.errors > 0 ? 'warn' : undefined}>
          {flux.requests > 0
            ? `${rateText(flux.perMinute)}${flux.median ? `, ${delayText(flux.median)}` : ''}${flux.errors > 0 ? `, erreurs : ${errorText(flux)}` : ''}`
            : `${bytes(flux.bytes)}/s`}
        </span>
      )}
      {edge.broken && <span className="bad">Appel impossible : ces deux services ne peuvent pas se joindre</span>}
      {edge.entries.length > 0 && <span>{edge.entries.map(entryLabel).join(', ')}</span>}
      <span>Cliquez pour voir ou modifier</span>
    </div>
  )
}
