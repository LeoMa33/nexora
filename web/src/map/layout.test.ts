import { describe, expect, it } from 'vitest'
import type { Service, View } from '../api/client'
import { groupServices } from '../lib/infra'
import { layout, VISITORS } from './layout'

const service = (id: string, stack: string, more: Partial<Service> = {}): Service => ({
  id,
  name: `${stack}_${id}`,
  shortName: id,
  stack,
  orchestrator: 'swarm',
  image: `${id}:1`,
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
  createdAt: '',
  updatedAt: '',
  ...more,
})
const port = (n: number) => ({ target: n, published: n, protocol: 'tcp', mode: 'ingress', address: '', local: false })
const link = (from: string, to: string) => ({ from, to, port: 0, via: '' })
const view = (services: Service[], links: View['links'] = []): View => ({
  ready: true,
  online: true,
  seenAt: '',
  problem: '',
  orchestrators: [],
  nodes: [],
  services,
  networks: [],
  volumes: [],
  secrets: [],
  configs: [],
  links,
  missed: [],
  containers: [],
  agents: [],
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
    const { groups } = groupServices(v, 'networks')
    const l = layout(v, 1.7, groups)
    // « seul » n'a qu'un membre : il n'y a rien à relier.
    expect(l.wires.map((w) => [w.name, w.plugs.length])).toEqual([
      ['web', 5],
      ['b', 3],
    ])
    for (const w of l.wires) expect(w.d).not.toMatch(/NaN|Infinity/)
    const plugs = l.wires.flatMap((w) => w.plugs.map(String))
    expect(new Set(plugs).size).toBe(plugs.length)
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
})
