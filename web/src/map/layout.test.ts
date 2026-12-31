import { describe, expect, it } from 'vitest'
import type { Service, View } from '../api/client'
import { groupNetworks, idleMembers, joinable, type Network, namesOn, routeOf } from '../lib/infra'
import { layout, VISITORS } from './layout'

const service = (id: string, stack: string, more: Partial<Service> = {}): Service => ({
  id,
  name: `${stack}_${id}`,
  shortName: id,
  stack,
  orchestrator: 'swarm',
  image: `${id}:1`,
  closed: '',
  hardened: false,
  privileged: false,
  undone: false,
  alone: '',
  releases: [],
  digest: '',
  mode: 'replicated',
  desired: 1,
  running: 1,
  state: 'ok',
  issue: '',
  ports: [],
  networks: [],
  mounts: [],
  env: [],
  secrets: [],
  configs: [],
  limits: { cpus: 0, memoryBytes: 0 },
  constraints: [],
  tasks: [],
  previous: '',
  lost: [],
  exposes: [],
  internet: { cut: false, allow: [], problem: '' },
  calls: [],
  relaunch: { mode: 'brief', reason: '', optional: false },
  createdAt: '',
  updatedAt: '',
  ...more,
})
const port = (n: number) => ({ target: n, published: n, protocol: 'tcp', mode: 'ingress', address: '', local: false })
const link = (from: string, to: string) => ({ from, to, port: 0, via: '', host: '', entries: [] })
const view = (services: Service[], links: View['links'] = []): View => ({
  ready: true,
  online: true,
  seenAt: '',
  problem: '',
  orchestrators: [],
  nodes: [],
  tasks: [],
  services,
  networks: [],
  volumes: [],
  secrets: [],
  configs: [],
  links,
  missed: [],
  containers: [],
  agents: [],
  absent: [],
  works: [],
  locals: [],
  doors: [],
  passages: [],
  moves: [],
  sites: [],
  joined: false,
})

describe('layout', () => {
  it('accepte une infrastructure vide', () => {
    expect(layout(view([])).nodes).toEqual([])
  })

  it('place l’appelant à gauche de l’appelé et isole le proxy', () => {
    const l = layout(
      view(
        [service('proxy', 'npm', { ports: [port(443)] }), service('web', 'a'), service('db', 'a')],
        [link('web', 'db')],
      ),
    )
    const at = (id: string) => l.nodes.find((n) => n.id === id)
    expect(at('proxy')?.hub).toBe(true)
    expect(at(VISITORS)?.x).toBeLessThan(at('proxy')?.x ?? 0)
    expect(at('web')?.x).toBeLessThan(at('db')?.x ?? 0)
    expect(l.boxes.map((b) => b.stack)).toEqual(['a'])
  })

  it('ne relie pas à l’extérieur un port réservé au serveur', () => {
    const local = { ...port(9000), address: '127.0.0.1', local: true }
    const l = layout(view([service('portainer', 'admin', { ports: [local] })]))
    expect(l.edges).toEqual([])
    expect(l.nodes.map((n) => n.id)).toEqual(['portainer'])
  })

  it('montre un appel impossible, sauf si un lien existe déjà', () => {
    const v = view([service('a', 's'), service('b', 't'), service('c', 't')], [link('a', 'c')])
    v.missed = [link('a', 'b'), link('a', 'c')]
    expect(layout(v).edges.map((e) => [e.id, e.broken])).toEqual([
      ['a>b', true],
      ['a>c', false],
    ])
  })

  it('donne un cadre à chaque orchestrateur, même pour une stack du même nom', () => {
    const l = layout(
      view([
        service('proxy', 'npm', { ports: [port(443)], orchestrator: 'compose' }),
        service('a', 's'),
        service('b', 's', { orchestrator: 'compose' }),
        service('c', 't'),
      ]),
    )
    expect(l.frames.map((f) => f.kind)).toEqual(['compose', 'swarm'])
    const [first, second] = l.frames
    expect((first?.y ?? 0) + (first?.h ?? 0)).toBeLessThan(second?.y ?? 0)
    for (const b of l.boxes) {
      const f = l.frames.find((x) => x.kind === b.kind)
      expect(f && b.x > f.x && b.x + b.w < f.x + f.w && b.y > f.y && b.y + b.h < f.y + f.h).toBe(true)
    }
    expect(l.boxes.length).toBe(3)
  })

  it('termine sur une boucle de liens', () => {
    const l = layout(
      view([service('a', 's'), service('b', 's'), service('c', 's')], [link('a', 'b'), link('b', 'c'), link('c', 'a')]),
    )
    expect(new Set(l.nodes.map((n) => `${n.x},${n.y}`)).size).toBe(3)
  })

  it('relie tous les services d’un même réseau', () => {
    const v = view([
      service('proxy', 'npm', { ports: [port(443)], networks: ['web', 'b'] }),
      service('az', '', { networks: ['web', 'b'] }),
      service('ae', '', { networks: ['web', 'b'] }),
      service('blog', 'x', { networks: ['web'] }),
      service('wiki', 'y', { networks: ['web', 'seul'] }),
      service('isole', ''),
    ])
    v.networks = ['web', 'b', 'seul'].map((id) => ({
      id,
      name: id,
      stack: '',
      driver: 'overlay',
      scope: 'swarm',
      internal: false,
      attachable: false,
      ingress: false,
      encrypted: false,
    }))
    const { groups } = groupNetworks(v)
    const l = layout(v, 1.7, groups)
    // « seul » n'a qu'un membre : il n'y a rien à relier.
    expect(l.wires.map((w) => [w.name, w.ids.length])).toEqual([
      ['web', 5],
      ['b', 3],
    ])
    for (const w of l.wires) expect(w.d).not.toMatch(/NaN|Infinity/)
    v.links = [link('proxy', 'blog')]
    const idle = Object.fromEntries(groups.map((g) => [g.name, idleMembers(v, g).map((s) => s.id)]))
    // Des services qui se servent du réseau, un seul reste raccroché au pointillé.
    expect(layout(v, 1.7, groups).wires[0]?.ids).toEqual(['az', 'ae', 'wiki', 'proxy'])
    expect(idle).toEqual({ web: ['az', 'ae', 'wiki'], b: ['proxy', 'az', 'ae'], seul: [] })
    // Un réseau dont tous les services s'appellent n'a plus de ligne : ses flèches suffisent.
    v.links = [link('proxy', 'az'), link('proxy', 'ae')]
    expect(layout(v, 1.7, groups).wires.map((w) => w.name)).toEqual(['web'])
    // Un appel prend la couleur du réseau le plus précis, ou de celui qu'on regarde.
    const at = (id: string) => v.services.find((s) => s.id === id) ?? service(id, '')
    expect(routeOf(v, at('proxy'), at('az'))?.name).toBe('b')
    expect(routeOf(v, at('proxy'), at('az'), 'web')?.name).toBe('web')
    expect(routeOf(v, at('proxy'), service('loin', 'z'))).toBeUndefined()
  })

  it('ne superpose jamais deux services ni deux stacks', () => {
    const services = Array.from({ length: 60 }, (_, i) =>
      service(`s${i}`, `stack${i % 13}`, i % 7 ? {} : { ports: [port(8000 + i)] }),
    )
    const links = Array.from({ length: 50 }, (_, i) => link(`s${i}`, `s${(i * 7 + 13) % 60}`))
    const l = layout(view(services, links))
    expect(l.nodes.length).toBe(61)
    for (const [i, a] of l.nodes.entries())
      for (const b of l.nodes.slice(i + 1)) expect(Math.abs(a.x - b.x) > 90 || Math.abs(a.y - b.y) > 90).toBe(true)
    for (const [i, a] of l.boxes.entries())
      for (const b of l.boxes.slice(i + 1))
        expect(a.x + a.w <= b.x || b.x + b.w <= a.x || a.y + a.h <= b.y || b.y + b.h <= a.y).toBe(true)
    for (const e of l.edges) expect(e.d).not.toContain('NaN')
  })

  // Les segments d'un tracé, coins arrondis ramenés à leur angle.
  const segments = (d: string) => {
    const out: { x1: number; y1: number; x2: number; y2: number }[] = []
    for (const part of d.split('M').filter(Boolean)) {
      const pts = part.split(/[LQ]/).map((p) => p.trim().split(/ /).slice(0, 2).map(Number))
      for (let i = 1; i < pts.length; i++) {
        const [a, b] = [pts[i - 1] ?? [], pts[i] ?? []]
        out.push({ x1: a[0] ?? 0, y1: a[1] ?? 0, x2: b[0] ?? 0, y2: b[1] ?? 0 })
      }
    }
    return out
  }
  const busy = () => {
    const services = Array.from({ length: 24 }, (_, i) =>
      service(`s${i}`, `stack${i % 9}`, i % 6 ? {} : { ports: [port(8000 + i)] }),
    )
    return view(
      services,
      Array.from({ length: 20 }, (_, i) => link(`s${i}`, `s${(i * 5 + 7) % 24}`)),
    )
  }

  it('ne fait passer aucune ligne sur une icône', () => {
    const l = layout(busy())
    for (const e of l.edges)
      for (const s of segments(e.d))
        for (const n of l.nodes) {
          const clear =
            Math.max(s.x1, s.x2) <= n.x - 45 ||
            Math.min(s.x1, s.x2) >= n.x + 45 ||
            Math.max(s.y1, s.y2) <= n.y - 45 ||
            Math.min(s.y1, s.y2) >= n.y + 45
          expect(clear, `${e.id} sur ${n.id}`).toBe(true)
        }
  })

  it('donne sa voie à chaque lien', () => {
    const l = layout(busy())
    const all = l.edges.flatMap((e) => segments(e.d).map((s) => ({ ...s, id: e.id })))
    for (const [i, a] of all.entries())
      for (const b of all.slice(i + 1)) {
        if (a.id === b.id) continue
        const flat = a.y1 === a.y2 && b.y1 === b.y2 && Math.abs(a.y1 - b.y1) < 3
        const tall = a.x1 === a.x2 && b.x1 === b.x2 && Math.abs(a.x1 - b.x1) < 3
        const over = (p: number, q: number, r: number, t: number) =>
          Math.min(Math.max(p, q), Math.max(r, t)) - Math.max(Math.min(p, q), Math.min(r, t)) > 4
        expect(flat && over(a.x1, a.x2, b.x1, b.x2), `${a.id} et ${b.id}`).toBe(false)
        expect(tall && over(a.y1, a.y2, b.y1, b.y2), `${a.id} et ${b.id}`).toBe(false)
      }
  })

  it('ne déplace aucun service quand seul un lien change', () => {
    const v = busy()
    const before = layout(v)
    v.links = [...v.links.slice(3), link('s2', 's20')]
    const after = layout(v, 1.7, [], before.placement, [['s1', 's4']])
    expect(after.placement).toBe(before.placement)
    expect(after.drafts.map((d) => d.id)).toEqual(['s1>s4'])
    v.services = v.services.slice(1)
    expect(layout(v, 1.7, [], before.placement).placement).not.toBe(before.placement)
  })
})

describe('relier deux services', () => {
  const net = (id: string, scope: string, attachable = false) =>
    ({ id, name: id, stack: '', scope, attachable, internal: false, ingress: false }) as Network
  const compose = service('kuma', 'suivi', { orchestrator: 'compose' })

  it('refuse les réseaux que Docker ne saurait pas relier', () => {
    expect(joinable(net('a', 'local'), service('api', 'x'))).not.toBe('')
    expect(joinable(net('a', 'swarm'), compose)).not.toBe('')
    expect(joinable(net('a', 'swarm', true), compose)).toBe('')
    expect(joinable(net('a', 'swarm'), service('serveur', 'nexora'))).not.toBe('')
  })

  it('donne le nom attendu par la variable, jamais un nom déjà pris', () => {
    const [db, other] = [service('db', 'a'), service('db2', 'b', { shortName: 'db', networks: ['n'] })]
    const v = view([db, other])
    expect(namesOn(v, undefined, [db], db, 'base')).toEqual(['db', 'base'])
    expect(namesOn(v, net('n', 'swarm'), [db], db, 'a_db')).toEqual([])
    expect(namesOn(v, undefined, [db, other], db, 'a_db')).toEqual([])
    expect(namesOn(v, undefined, [db], db, '10.0.0.4')).toEqual(['db'])
  })
})
