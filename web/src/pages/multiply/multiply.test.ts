import { describe, expect, it } from 'vitest'
import {
  DRILLS, TECHNIQUES, bestTechnique, diagnose, fits, pairsFor, randomPair, stepsFor, techniqueOptions, techniquesFor, type Level,
} from './multiply'

/** Works out a step's expression the way it reads (× and ÷ before + and −). */
function evaluate(expr: string): number {
  const sum = (s: string) => s.split(' + ').reduce((n, part) => n + product(part), 0)
  const product = (s: string) => s.split(' × ').reduce((n, part) => n * quotient(part), 1)
  const quotient = (s: string) => { const [x, y] = s.split(' ÷ ').map(Number); return y ? x / y : x }
  const [first, ...rest] = expr.split(' − ')
  return rest.reduce((n, part) => n - sum(part), sum(first))
}

describe('techniques', () => {
  it('every step of every fitting technique is right, for all pairs 10–99', () => {
    const bad: string[] = []
    for (let a = 10; a < 100; a++) {
      for (let b = 10; b < 100; b++) {
        for (const tech of techniquesFor(a, b)) {
          const steps = stepsFor(tech, a, b)
          if (steps.at(-1)!.value !== a * b || steps.some(s => evaluate(s.expr) !== s.value || !Number.isInteger(s.value))) bad.push(`${tech} ${a}×${b}`)
        }
      }
    }
    expect(bad).toEqual([])
  })

  it('picks the easiest shortcut', () => {
    const cases: [number, number, string][] = [
      [63, 11, 'eleven'], [43, 47, 'tens'], [35, 35, 'tens'], [38, 38, 'square'], [96, 93, 'hundred'], [13, 17, 'tens'],
      [13, 16, 'teens'], [35, 18, 'halve'], [25, 36, 'halve'], [47, 53, 'squares'], [49, 37, 'round'], [47, 36, 'split'], [40, 40, 'split'],
    ]
    for (const [a, b, want] of cases) {
      expect(`${a}×${b} ${bestTechnique(a, b)}`).toBe(`${a}×${b} ${want}`)
      expect(bestTechnique(b, a)).toBe(want)
    }
  })

  it('has plenty of pairs to drill for each', () => {
    for (const d of DRILLS) expect(pairsFor(d).length, d).toBeGreaterThan(30)
  })
})

describe('questions', () => {
  it('stay within 11–99 without plain tens, and drills give their own trick', () => {
    for (const level of [1, 2, 3, 4, 5] as Level[]) {
      for (let i = 0; i < 300; i++) {
        const { a, b } = randomPair(level, 'round')
        for (const n of [a, b]) expect(n > 10 && n < 100 && n % 10 !== 0).toBe(true)
        if (level === 2) expect(bestTechnique(a, b)).toBe('round')
        if (level === 3) expect(bestTechnique(a, b)).not.toBe('split')
      }
    }
  })

  it('offers the best trick among three that do not fit', () => {
    const opts = techniqueOptions(47, 53)
    expect(opts).toHaveLength(4)
    expect(opts.filter(o => fits(o, 47, 53))).toEqual(['squares'])
    expect(opts).toEqual(TECHNIQUES.filter(t => opts.includes(t)))
  })
})

describe('diagnose', () => {
  it('names the likely slip', () => {
    expect(diagnose(47, 36, 16920)).toBe('place')
    expect(diagnose(49, 37, 1887)).toBe('sign') // 1850 + 37
    expect(diagnose(47, 53, 2509)).toBe('sign') // 2500 + 9
    expect(diagnose(47, 36, 1242)).toBe('cross') // 1200 + 42
    expect(diagnose(47, 36, 1645)).toBe('group') // one 47 short
    expect(diagnose(47, 36, 1592)).toBe('carry')
    expect(diagnose(47, 36, 1694)).toBe('ones')
    expect(diagnose(47, 36, 1732)).toBe('unknown')
  })
})
