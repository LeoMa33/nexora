import { expect, it } from 'vitest'
import type { Service, View } from '../api/client'
import { doors, localPort, tunnel } from './access'

const service = (name: string, port: object, node = 'n1') =>
  ({
    name,
    tasks: [{ nodeId: node }],
    ports: [{ protocol: 'tcp', address: '', local: false, ...port }],
  }) as unknown as Service
const view = {
  locals: [{ port: 9000 }],
  services: [
    service('web', { published: 443, mode: 'ingress' }, 'n2'),
    service('jeu', { published: 25565, mode: 'host' }),
    service('ailleurs', { published: 8080, mode: 'host' }, 'n2'),
    service('base', { published: 5432, mode: 'host', local: true }),
  ],
} as unknown as View

it('réunit les ports des services, des programmes et ceux déjà fermés', () => {
  const all = doors(view, 'n1', {
    active: true,
    interfaces: [],
    problem: '',
    ports: [
      { port: 22, protocol: 'tcp', program: 'sshd', docker: false, ssh: true },
      { port: 443, protocol: 'tcp', program: 'docker-proxy', docker: true, ssh: false },
    ],
    closed: [
      { port: 443, protocol: 'tcp' },
      { port: 9999, protocol: 'udp' },
    ],
  })
  expect(all.map((d) => [d.port, d.services[0]?.name, d.program, d.open, d.closed])).toEqual([
    [22, undefined, 'SSH', true, false],
    [443, 'web', 'Docker', true, true],
    [9999, undefined, '', false, true],
    [25565, 'jeu', '', true, false],
  ])
})

it('propose un port libre et une commande complète', () => {
  expect(localPort(view, 9000)).toBe(19000)
  expect(localPort(view, 80)).toBe(10080)
  expect(tunnel([10080, 3000], 'moi@exemple.cloud')).toBe(
    'ssh -N -L 10080:127.0.0.1:10080 -L 3000:127.0.0.1:3000 moi@exemple.cloud',
  )
})
