import { expect, test } from 'vitest'
import { levelOf } from './logs'

test('le niveau se lit dans la ligne', () => {
  expect(levelOf('2026/12/31 [error] 12#12: connect() failed')).toBe('error')
  expect(levelOf('level=warning msg="lent"')).toBe('warn')
  expect(levelOf('LOG:  database system is ready')).toBe('')
  expect(levelOf('terminé, 0 errors')).toBe('')
  expect(levelOf('1.2.3.4 - - [31/Dec/2026] "GET /error HTTP/1.1" 200 12')).toBe('')
  expect(levelOf('1.2.3.4 - - [31/Dec/2026] "GET / HTTP/1.1" 502 12')).toBe('error')
})
