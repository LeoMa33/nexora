import { expect, test } from 'vitest'
import { isRegistry } from './images'

test('reconnaît un registre d’images', () => {
  for (const x of [
    'registry',
    'registry:3',
    'docker.io/library/registry:2.8@sha256:abc',
    '10.0.0.1:5000/registry:3',
    'ghcr.io/distribution/distribution:3',
  ])
    expect(isRegistry(x), x).toBe(true)
  for (const x of ['joxit/docker-registry-ui:2', 'equipe/registry:3', 'registry-ui', 'nginx'])
    expect(isRegistry(x), x).toBe(false)
})
