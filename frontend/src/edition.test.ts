import { describe, expect, it } from 'vitest'
import { consoleViewForEdition, isAutoDLTrainEdition } from './edition'

describe('edition', () => {
  it('treats a missing edition as the full research console', () => {
    expect(isAutoDLTrainEdition(undefined)).toBe(false)
    expect(isAutoDLTrainEdition('full')).toBe(false)
    expect(consoleViewForEdition(undefined, '')).toBe('research')
    expect(consoleViewForEdition('full', 'research')).toBe('research')
    expect(consoleViewForEdition('full', 'nodes')).toBe('nodes')
  })

  it('opens training jobs and shelves research, nodes, and image bake', () => {
    expect(isAutoDLTrainEdition('autodl-train')).toBe(true)
    expect(consoleViewForEdition('autodl-train', '')).toBe('experiments')
    expect(consoleViewForEdition('autodl-train', 'research')).toBe('experiments')
    expect(consoleViewForEdition('autodl-train', 'nodes')).toBe('experiments')
    expect(consoleViewForEdition('autodl-train', 'images')).toBe('experiments')
    expect(consoleViewForEdition('autodl-train', 'provider')).toBe('provider')
    expect(consoleViewForEdition('autodl-train', 'diagnostics')).toBe('diagnostics')
  })
})
