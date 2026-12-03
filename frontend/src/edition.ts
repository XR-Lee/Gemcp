export const autodlTrainEdition = 'autodl-train'

export function isAutoDLTrainEdition(edition?: string | null): boolean {
  return edition === autodlTrainEdition
}

// consoleViewForEdition keeps the research home in the full edition and
// opens Training jobs when the AutoDL training edition is asked for a
// shelved view.
export function consoleViewForEdition(edition: string | undefined, requested: string): string {
  if (!isAutoDLTrainEdition(edition)) return requested || 'research'
  if (!requested || requested === 'research' || requested === 'nodes' || requested === 'images') return 'experiments'
  return requested
}
