import type { TFunction } from 'i18next'
import type { Slip, Technique } from './multiply'

type T = TFunction<'multiply'>

export function techniqueName(t: T, tech: Technique): string {
  switch (tech) {
    case 'eleven': return t('technique.eleven.name')
    case 'tens': return t('technique.tens.name')
    case 'square': return t('technique.square.name')
    case 'hundred': return t('technique.hundred.name')
    case 'teens': return t('technique.teens.name')
    case 'halve': return t('technique.halve.name')
    case 'squares': return t('technique.squares.name')
    case 'round': return t('technique.round.name')
    case 'split': return t('technique.split.name')
    case 'cross': return t('technique.cross.name')
  }
}

export function techniqueRule(t: T, tech: Technique): string {
  switch (tech) {
    case 'eleven': return t('technique.eleven.rule')
    case 'tens': return t('technique.tens.rule')
    case 'square': return t('technique.square.rule')
    case 'hundred': return t('technique.hundred.rule')
    case 'teens': return t('technique.teens.rule')
    case 'halve': return t('technique.halve.rule')
    case 'squares': return t('technique.squares.rule')
    case 'round': return t('technique.round.rule')
    case 'split': return t('technique.split.rule')
    case 'cross': return t('technique.cross.rule')
  }
}

export function slipText(t: T, slip: Slip | 'timeout'): string {
  switch (slip) {
    case 'place': return t('practice.slip.place')
    case 'sign': return t('practice.slip.sign')
    case 'cross': return t('practice.slip.cross')
    case 'group': return t('practice.slip.group')
    case 'carry': return t('practice.slip.carry')
    case 'ones': return t('practice.slip.ones')
    case 'timeout': return t('practice.slip.timeout')
    case 'unknown': return t('practice.slip.unknown')
  }
}
