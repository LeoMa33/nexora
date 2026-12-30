export type Line = { sign: ' ' | '+' | '-' | '…'; text: string }

const CONTEXT = 3
const MOST = 3000

/** Compare deux textes ligne à ligne et ne garde que le voisinage des changements. */
export function diffLines(before: string, after: string): Line[] {
  const a = before ? before.replace(/\n$/, '').split('\n') : []
  const b = after ? after.replace(/\n$/, '').split('\n') : []
  let head = 0
  while (head < a.length && head < b.length && a[head] === b[head]) head++
  let tail = 0
  while (tail < a.length - head && tail < b.length - head && a[a.length - 1 - tail] === b[b.length - 1 - tail]) tail++
  const x = a.slice(head, a.length - tail)
  const y = b.slice(head, b.length - tail)
  const out: Line[] = a.slice(0, head).map((text) => ({ sign: ' ', text }))
  if (x.length > MOST || y.length > MOST) {
    out.push(...x.map((text): Line => ({ sign: '-', text })), ...y.map((text): Line => ({ sign: '+', text })))
  } else {
    // La plus longue suite commune, calculée depuis la fin.
    const wide = y.length + 1
    const best = new Uint16Array((x.length + 1) * wide)
    const at = (i: number, j: number) => best[i * wide + j] ?? 0
    for (let i = x.length - 1; i >= 0; i--)
      for (let j = y.length - 1; j >= 0; j--)
        best[i * wide + j] = x[i] === y[j] ? at(i + 1, j + 1) + 1 : Math.max(at(i + 1, j), at(i, j + 1))
    let i = 0
    let j = 0
    while (i < x.length || j < y.length) {
      if (i < x.length && j < y.length && x[i] === y[j]) {
        out.push({ sign: ' ', text: x[i] ?? '' })
        i++
        j++
      } else if (i < x.length && (j >= y.length || at(i + 1, j) >= at(i, j + 1)))
        out.push({ sign: '-', text: x[i++] ?? '' })
      else out.push({ sign: '+', text: y[j++] ?? '' })
    }
  }
  out.push(...a.slice(a.length - tail).map((text): Line => ({ sign: ' ', text })))
  return shorten(out)
}

function shorten(lines: Line[]): Line[] {
  const near = new Set<number>()
  lines.forEach((l, i) => {
    if (l.sign !== ' ') for (let k = i - CONTEXT; k <= i + CONTEXT; k++) near.add(k)
  })
  const out: Line[] = []
  lines.forEach((l, i) => {
    if (near.has(i)) out.push(l)
    else if (out.at(-1)?.sign !== '…') out.push({ sign: '…', text: '' })
  })
  return out
}
