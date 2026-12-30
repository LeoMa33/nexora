import { expect, test } from 'vitest'
import { topFor } from '../pages/trends'

test('le haut d’une échelle est un nombre rond au-dessus du maximum', () => {
  expect(topFor(0, 5)).toBe(5)
  expect(topFor(7, 5)).toBe(10)
  expect(topFor(43, 5)).toBe(50)
  expect(topFor(300 * 1024 * 1024, 1)).toBe(500 * 1024 * 1024)
})
