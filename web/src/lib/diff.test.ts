import { describe, expect, it } from 'vitest'
import { diffLines } from './diff'

const show = (a: string, b: string) => diffLines(a, b).map((l) => l.sign + l.text)

describe('diffLines', () => {
  it('ne montre que le voisinage d’un changement', () => {
    const a = 'a\nb\nc\nd\ne\nf\ng\nh\n'
    expect(show(a, a.replace('e', 'x'))).toEqual(['…', ' b', ' c', ' d', '-e', '+x', ' f', ' g', ' h'])
  })
  it('garde les lignes communes entre deux changements', () => {
    expect(show('un\ndeux\ntrois', 'deux\ntrois\nquatre')).toEqual(['-un', ' deux', ' trois', '+quatre'])
  })
  it('montre un texte entièrement nouveau', () => expect(show('', 'a\nb\n')).toEqual(['+a', '+b']))
})
