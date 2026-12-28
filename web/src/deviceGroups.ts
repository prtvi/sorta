import type { BurstGroup, Photo } from './api'

/** Preserve scan order within each model. Missing metadata sorts last. */
export function groupByDevice<T>(items: T[], photoOf: (item: T) => Photo) {
  const groups = new Map<string, { key: string; name: string; items: T[] }>()
  for (const item of items) {
    const name = photoOf(item).camera?.trim().replace(/\s+/g, ' ') ?? ''
    const key = name.toLowerCase()
    let group = groups.get(key)
    if (!group) {
      group = { key, name: name || 'Unknown device', items: [] }
      groups.set(key, group)
    }
    group.items.push(item)
  }
  return [...groups.values()].sort((a, b) =>
    Number(!a.key) - Number(!b.key) || a.key.localeCompare(b.key, undefined, { numeric: true }),
  )
}

type DisplayBurst = BurstGroup & { partial: boolean }

export function deviceLayout(photos: Photo[], bursts: BurstGroup[], collapsed?: ReadonlySet<string>) {
  const byFile = new Map<string, BurstGroup>()
  for (const burst of bursts) {
    for (const photo of burst.photos) byFile.set(photo.name, burst)
  }

  const sections = groupByDevice(photos, p => p).map(({ key, name, items }) => {
    const names = items.map(p => p.name)
    if (collapsed?.has(key)) return { key, name, names, bursts: [], singles: [] }
    const local = new Map<string, DisplayBurst>()
    for (const photo of items) {
      const burst = byFile.get(photo.name)
      if (!burst) continue
      let part = local.get(burst.id)
      if (!part) {
        part = { id: burst.id, photos: [], size: 0, partial: true }
        local.set(burst.id, part)
      }
      part.photos.push(photo)
      part.size++
      // Keep operates on the entire original burst, including other devices.
      part.partial = part.size !== burst.photos.length
    }
    const grouped = [...local.values()].filter(g => g.size > 1)
    const inBurst = new Set(grouped.flatMap(g => g.photos.map(p => p.name)))
    const singles = items.filter(p => !inBurst.has(p.name))
    return { key, name, names, bursts: grouped, singles }
  })

  return {
    sections,
    visibleBursts: sections.flatMap(s => s.bursts),
    visiblePhotos: sections.flatMap(s => [...s.bursts.flatMap(g => g.photos), ...s.singles]),
  }
}
