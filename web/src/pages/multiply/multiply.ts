// Mental multiplication of two two-digit numbers: which shortcut fits a pair,
// its working step by step, question picking, and what a wrong answer suggests.

export const TECHNIQUES = ['eleven', 'tens', 'square', 'hundred', 'teens', 'halve', 'squares', 'round', 'split', 'cross'] as const
export type Technique = (typeof TECHNIQUES)[number]

/** The special-case shortcuts; split and cross work for every pair. */
export const TRICKS = TECHNIQUES.filter(t => t !== 'split' && t !== 'cross')
/** What can be drilled: 'split' covers the pairs with no shortcut. */
export const DRILLS = TECHNIQUES.filter(t => t !== 'cross')

export type Level = 1 | 2 | 3 | 4 | 5
export interface Pair { a: number; b: number }
/** One line of working. The last step's value is always the product. */
export interface Step { expr: string; value: number }

const ones = (n: number) => n % 10
const tens = (n: number) => Math.floor(n / 10)
/** Distance up to the next ten. */
const toTen = (n: number) => 10 - ones(n)

/** Whether a technique suits a pair (10–99 each). */
export function fits(tech: Technique, a: number, b: number): boolean {
  if (tech === 'split' || tech === 'cross') return true
  if (ones(a) === 0 || ones(b) === 0) return false // a plain ten needs no trick
  switch (tech) {
    case 'eleven': return a === 11 || b === 11
    case 'tens': return tens(a) === tens(b) && ones(a) + ones(b) === 10
    case 'square': return a === b && ones(a) !== 5
    case 'hundred': return a >= 88 && b >= 88
    case 'teens': return a < 20 && b < 20
    case 'halve': return (ones(a) === 5 && b % 2 === 0) || (ones(b) === 5 && a % 2 === 0)
    case 'squares': return a !== b && (a + b) % 20 === 0 && Math.abs(a - b) <= 18
    case 'round': return ones(a) >= 8 || ones(b) >= 8
  }
}

/** Every technique that fits, easiest first. Split and cross always do. */
export function techniquesFor(a: number, b: number): Technique[] {
  return TECHNIQUES.filter(t => fits(t, a, b))
}

export const bestTechnique = (a: number, b: number): Technique => techniquesFor(a, b)[0]

function halveSteps(a: number, b: number): Step[] {
  const [five, even] = ones(a) === 5 && b % 2 === 0 ? [a, b] : [b, a]
  if ((five === 25 || five === 75) && even % 4 === 0) {
    const q = even / 4
    return [{ expr: `${even} ÷ 4`, value: q }, { expr: `${q} × ${five * 4}`, value: a * b }]
  }
  return [
    { expr: `${five} × 2`, value: five * 2 },
    { expr: `${even} ÷ 2`, value: even / 2 },
    { expr: `${five * 2} × ${even / 2}`, value: a * b },
  ]
}

function roundSteps(a: number, b: number): Step[] {
  // Round the number closest below a ten; keep the other whole.
  const [near, other] = ones(a) >= ones(b) ? [a, b] : [b, a]
  const gap = toTen(near)
  const up = near + gap
  return [
    { expr: `${up} × ${other}`, value: up * other },
    { expr: `${gap} × ${other}`, value: gap * other },
    { expr: `${up * other} − ${gap * other}`, value: a * b },
  ]
}

function splitSteps(a: number, b: number): Step[] {
  // Split the number with the smaller ones digit, so the second product is small.
  const [part, whole] = ones(a) < ones(b) || (ones(a) === ones(b) && a < b) ? [a, b] : [b, a]
  const t = tens(part) * 10
  const o = ones(part)
  if (o === 0) {
    return [
      { expr: `${tens(part)} × ${whole}`, value: tens(part) * whole },
      { expr: `${tens(part) * whole} × 10`, value: a * b },
    ]
  }
  return [
    { expr: `${t} × ${whole}`, value: t * whole },
    { expr: `${o} × ${whole}`, value: o * whole },
    { expr: `${t * whole} + ${o * whole}`, value: a * b },
  ]
}

/** The working for a pair with a technique that fits it. */
export function stepsFor(tech: Technique, a: number, b: number): Step[] {
  const product = a * b
  switch (tech) {
    case 'eleven': {
      const n = a === 11 ? b : a
      const sum = tens(n) + ones(n)
      return [
        { expr: `${tens(n)} + ${ones(n)}`, value: sum },
        { expr: `${tens(n) * 100} + ${sum * 10} + ${ones(n)}`, value: product },
      ]
    }
    case 'tens': {
      const head = tens(a) * (tens(a) + 1)
      const tail = ones(a) * ones(b)
      return [
        { expr: `${tens(a)} × ${tens(a) + 1}`, value: head },
        { expr: `${ones(a)} × ${ones(b)}`, value: tail },
        { expr: `${head * 100} + ${tail}`, value: product },
      ]
    }
    case 'square': {
      const d = ones(a) < 5 ? ones(a) : toTen(a)
      const lo = a - d
      const hi = a + d
      return [
        { expr: `${a} − ${d}`, value: lo },
        { expr: `${a} + ${d}`, value: hi },
        { expr: `${lo} × ${hi}`, value: lo * hi },
        { expr: `${lo * hi} + ${d} × ${d}`, value: product },
      ]
    }
    case 'hundred': {
      const da = 100 - a
      const db = 100 - b
      return [
        { expr: `100 − ${a}`, value: da },
        { expr: `100 − ${b}`, value: db },
        { expr: `${a} − ${db}`, value: a - db },
        { expr: `${da} × ${db}`, value: da * db },
        { expr: `${(a - db) * 100} + ${da * db}`, value: product },
      ]
    }
    case 'teens': {
      const sum = a + ones(b)
      const tail = ones(a) * ones(b)
      return [
        { expr: `${a} + ${ones(b)}`, value: sum },
        { expr: `${ones(a)} × ${ones(b)}`, value: tail },
        { expr: `${sum * 10} + ${tail}`, value: product },
      ]
    }
    case 'squares': {
      const mid = (a + b) / 2
      const d = Math.abs(a - b) / 2
      return [
        { expr: `${mid} × ${mid}`, value: mid * mid },
        { expr: `${d} × ${d}`, value: d * d },
        { expr: `${mid * mid} − ${d * d}`, value: product },
      ]
    }
    case 'cross': {
      const head = tens(a) * tens(b)
      const mid = tens(a) * ones(b) + ones(a) * tens(b)
      const tail = ones(a) * ones(b)
      return [
        { expr: `${tens(a)} × ${tens(b)}`, value: head },
        { expr: `${tens(a)} × ${ones(b)} + ${ones(a)} × ${tens(b)}`, value: mid },
        { expr: `${ones(a)} × ${ones(b)}`, value: tail },
        { expr: `${head * 100} + ${mid * 10} + ${tail}`, value: product },
      ]
    }
    case 'halve': return halveSteps(a, b)
    case 'round': return roundSteps(a, b)
    case 'split': return splitSteps(a, b)
  }
}

let byBest: Map<Technique, Pair[]> | null = null

/** All pairs 11–99 (no plain tens) whose easiest technique is the given one. */
export function pairsFor(tech: Technique): Pair[] {
  if (!byBest) {
    byBest = new Map()
    for (let a = 11; a < 100; a++) {
      for (let b = 11; b < 100; b++) {
        if (ones(a) === 0 || ones(b) === 0) continue
        const best = bestTechnique(a, b)
        const list = byBest.get(best)
        if (list) list.push({ a, b })
        else byBest.set(best, [{ a, b }])
      }
    }
  }
  return byBest.get(tech) ?? []
}

const pick = <T,>(list: readonly T[], rand: () => number): T => list[Math.floor(rand() * list.length)]

/** A pair for a level: 1 and 3 give every trick the same chance (1 also has
 * plain splits), 2 drills one, 4 and 5 are any two numbers 11–99. */
export function randomPair(level: Level, drill: Technique, rand: () => number = Math.random): Pair {
  if (level === 1) return pick(pairsFor(pick(DRILLS, rand)), rand)
  if (level === 2) return pick(pairsFor(drill), rand)
  if (level === 3) return pick(pairsFor(pick(TRICKS, rand)), rand)
  const num = () => (1 + Math.floor(rand() * 9)) * 10 + 1 + Math.floor(rand() * 9)
  return { a: num(), b: num() }
}

/** The best technique among three that don't fit the pair, in fixed order. */
export function techniqueOptions(a: number, b: number, rand: () => number = Math.random): Technique[] {
  const best = bestTechnique(a, b)
  const wrong = TRICKS.filter(t => !fits(t, a, b))
  const chosen: Technique[] = [best]
  while (chosen.length < 4 && wrong.length > 0) {
    chosen.push(wrong.splice(Math.floor(rand() * wrong.length), 1)[0])
  }
  return TECHNIQUES.filter(t => chosen.includes(t))
}

export type Slip = 'place' | 'sign' | 'cross' | 'group' | 'carry' | 'ones' | 'unknown'

/** The likeliest reason for a wrong product. */
export function diagnose(a: number, b: number, answer: number): Slip {
  const p = a * b
  const off = Math.abs(answer - p)
  if (answer * 10 === p || answer === p * 10) return 'place'
  // Added the correction that should have been subtracted.
  const last = (tech: Technique) => stepsFor(tech, a, b).at(-2)!.value
  if ((fits('round', a, b) && answer === p + 2 * last('round')) || (fits('squares', a, b) && answer === p + 2 * last('squares'))) return 'sign'
  // Only tens × tens and ones × ones, the cross products forgotten.
  if (answer === tens(a) * tens(b) * 100 + ones(a) * ones(b)) return 'cross'
  if (off === a || off === b) return 'group'
  if (off === 10 || off === 100 || off === 1000) return 'carry'
  if (answer % 10 !== p % 10) return 'ones'
  return 'unknown'
}
