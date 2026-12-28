import { useCallback, useEffect, useEffectEvent, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import {
  bucketAllowsMoves,
  bucketLabel,
  burstKeep,
  detectBursts,
  exportBucket,
  type ExportMode,
  fetchExif,
  fetchFavorites,
  fetchLibrary,
  fetchPostingStatus,
  fetchStats,
  imageUrl,
  movePhoto,
  movePhotosBulk,
  POSTED_READONLY_MSG,
  resetToUnclassified,
  revealPhoto,
  setPhotoStarred,
  startPreviewWarmup,
  undoLast,
  type Bucket,
  type BurstGroup,
  type ExifMetadata,
  type LibraryResponse,
  type Photo,
  type SessionStats,
  type Stats,
  type ToastTone,
  type UndoPhoto,
  toastToneForBucket,
} from './api'
import { formatDirSize } from './format'
import { useKeyboard } from './hooks/useKeyboard'
import { packJustifiedRows } from './justifiedLayout'
import { deviceLayout, groupByDevice } from './deviceGroups'
import { PostedTick, PostingFilters, PostingProgress, type PostingFilter, type PostingStatus } from './PostingStatus'
import PreviewImg from './PreviewImg'
import { areDirectoryPreviewsReady } from './previewWarm'
import ZoomableImage from './ZoomableImage'

type Props = {
  active?: boolean
  /** Bumps when Cull/Compare moves files so a kept-alive Library can refresh. */
  libraryEpoch?: number
  /** Buckets touched by the latest epoch bump; `'all'` clears every cache. */
  libraryTouch?: Bucket[] | 'all'
  /** Bumps when parent explicitly opens a bucket (e.g. from Cull done screen). */
  jumpToken?: number
  initialBucket?: Bucket
  initialPhoto?: string
  onOpenCompare: (photos: Photo[], bucket: Bucket) => void
  onStats: (fs: Stats, session: SessionStats) => void
  onToast: (msg: string, tone?: ToastTone) => void
  onSession: (bucket: Bucket, photo: string) => void
  fullscreen: boolean
  onToggleFullscreen: () => void
}

const LIBRARY_BUCKETS: Bucket[] = [
  'root',
  'liked',
  'shortlisted',
  'posting',
  'sharing',
  'disliked',
  'posted',
]
const EXPORTABLE_BUCKETS: Bucket[] = ['liked', 'shortlisted', 'posting', 'sharing']
const EXPORT_BATCH_SIZE = 30
const EXPORT_MAX_BYTES = 15 * 1024 * 1024

function canExportPhotos(b: Bucket): boolean {
  return EXPORTABLE_BUCKETS.includes(b)
}

function burstContaining(groups: BurstGroup[], name: string): BurstGroup | undefined {
  return groups.find((g) => g.photos.some((p) => p.name === name))
}

function pruneBursts(groups: BurstGroup[], removed: Set<string>): BurstGroup[] {
  return groups
    .map((g) => {
      const photos = g.photos.filter((p) => !removed.has(p.name))
      return { ...g, photos, size: photos.length }
    })
    .filter((g) => g.photos.length >= 3)
}

function exifLines(meta: ExifMetadata | null): string[] {
  if (!meta) return []
  return [meta.camera, meta.lens, meta.focal_length, meta.aperture, meta.shutter, meta.iso, meta.taken_at].filter(
    (v): v is string => Boolean(v && v.trim()),
  )
}

const JUSTIFIED_GAP = 0.5
const JUSTIFIED_ROW_HEIGHT = 190

/** Survives LibraryView remounts when toggling Cull ↔ Library. */
const libraryDataCache = new Map<Bucket, LibraryResponse>()

type SearchHit = { photo: Photo; bucket: Bucket }

function DeviceHeading({ name, names, expanded, onToggle, selected, onSelect, disabled }: {
  name: string
  names: string[]
  expanded: boolean
  onToggle: () => void
  selected: Set<string>
  onSelect: (names: string[]) => void
  disabled: boolean
}) {
  const allSelected = names.every(filename => selected.has(filename))
  const action = allSelected ? 'Deselect All' : 'Select All'
  return (
    <div className="device-heading" onKeyDown={e => {
      if (e.key === 'Enter' || e.key === ' ') e.stopPropagation()
    }}>
      <h3>
        <button type="button" aria-expanded={expanded} onClick={onToggle}>
          <svg width="14" height="14" viewBox="0 0 16 16" aria-hidden="true">
            <path d="m6 3 5 5-5 5" fill="none" stroke="currentColor" strokeWidth="1.8" />
          </svg>
          {name}
          <span>{names.length.toLocaleString()} {names.length === 1 ? 'photo' : 'photos'}</span>
        </button>
      </h3>
      <button type="button" className="device-select" disabled={disabled}
        aria-label={`${action} · ${name}`}
        onClick={() => {
          if (!expanded) onToggle()
          onSelect(names)
        }}>
        {action}
      </button>
    </div>
  )
}

function matchPhotoName(name: string, query: string): boolean {
  return name.toLowerCase().includes(query.toLowerCase())
}

export default function LibraryView({
  active = true,
  libraryEpoch = 0,
  libraryTouch = 'all',
  jumpToken = 0,
  initialBucket = 'root',
  initialPhoto,
  onOpenCompare,
  onStats,
  onToast,
  onSession,
  fullscreen,
  onToggleFullscreen,
}: Props) {
  const [bucket, setBucket] = useState<Bucket>(
    LIBRARY_BUCKETS.includes(initialBucket) ? initialBucket : 'root',
  )
  const [photos, setPhotos] = useState<Photo[]>([])
  const [bursts, setBursts] = useState<BurstGroup[]>([])
  const [listLoading, setListLoading] = useState(true)
  const [counts, setCounts] = useState({
    root: 0,
    liked: 0,
    shortlisted: 0,
    posting: 0,
    sharing: 0,
    disliked: 0,
    posted: 0,
  })
  const [dirSizeBytes, setDirSizeBytes] = useState<number | null>(null)
  const [focused, setFocused] = useState(0)
  const [collapsed, setCollapsed] = useState<Set<string>>(new Set())
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const [viewer, setViewer] = useState<Photo | null>(null)
  const [showExif, setShowExif] = useState(false)
  const [exif, setExif] = useState<ExifMetadata | null>(null)
  const [starred, setStarred] = useState<Set<string>>(() => new Set())
  const [starBusy, setStarBusy] = useState(false)
  const [starredOnly, setStarredOnly] = useState(false)
  const [posting, setPosting] = useState<PostingStatus | null>(null)
  const [postingFilter, setPostingFilter] = useState<PostingFilter>('all')
  const [checkingPosting, setCheckingPosting] = useState(false)
  const [refreshToken, setRefreshToken] = useState(0)
  const [showNames, setShowNames] = useState(false)
  const [busy, setBusy] = useState(false)
  const busyRef = useRef(false)
  const [detecting, setDetecting] = useState(false)
  const [confirm, setConfirm] = useState<{ to: Bucket; names: string[] } | null>(null)
  const [dragOver, setDragOver] = useState<Bucket | null>(null)
  const [exportOpen, setExportOpen] = useState(false)
  const [exportPath, setExportPath] = useState('')
  const [exportNames, setExportNames] = useState<string[] | null>(null)
  const [exportMode, setExportMode] = useState<ExportMode>('compressed')
  const [exporting, setExporting] = useState(false)
  const [resetOpen, setResetOpen] = useState(false)
  const [toolsOpen, setToolsOpen] = useState(false)
  const [exportSubOpen, setExportSubOpen] = useState(false)
  const [searchOpen, setSearchOpen] = useState(false)
  const [searchQuery, setSearchQuery] = useState('')
  const [searchExpanded, setSearchExpanded] = useState(false)
  const [searchAllHits, setSearchAllHits] = useState<SearchHit[] | null>(null)
  const [searchExpanding, setSearchExpanding] = useState(false)
  const lastClickRef = useRef<number>(-1)
  const shownAt = useRef(Date.now())
  const cacheRef = useRef<Map<Bucket, LibraryResponse>>(libraryDataCache)
  const loadGen = useRef(0)
  const activeRef = useRef(active)
  activeRef.current = active
  const toolsMenuRef = useRef<HTMLDivElement>(null)
  const focusedTileRef = useRef<HTMLDivElement | null>(null)
  const searchInputRef = useRef<HTMLInputElement>(null)
  const justifiedRef = useRef<HTMLDivElement | null>(null)
  const [aspectRatios, setAspectRatios] = useState<Map<string, number>>(() => new Map())
  const [containerWidth, setContainerWidth] = useState(0)

  const statusFiltered = bucket === 'posting' && postingFilter !== 'all'
  const matchesStatus = useCallback((name: string) => {
    if (!statusFiltered) return true
    const match = posting?.files.get(name)
    return match !== undefined && (postingFilter === 'posted' ? !!match : !match)
  }, [statusFiltered, postingFilter, posting])

  const applyCountsFromStats = useCallback(
    (fs: Stats) => {
      setCounts({
        root: fs.root,
        liked: fs.liked,
        shortlisted: fs.shortlisted,
        posting: fs.posting,
        sharing: fs.sharing,
        disliked: fs.disliked,
        posted: fs.posted ?? 0,
      })
    },
    [],
  )

  const refreshCounts = useCallback(async () => {
    const s = await fetchStats()
    applyCountsFromStats(s.filesystem)
    onStats(s.filesystem, s.session)
  }, [onStats, applyCountsFromStats])

  const applyLibraryData = useCallback(
    (b: Bucket, data: LibraryResponse, focusName?: string) => {
      setPhotos(data.photos)
      setBursts(data.bursts ?? [])
      setDirSizeBytes(typeof data.dir_size_bytes === 'number' ? data.dir_size_bytes : null)
      setSelected(new Set())
      let folded = b === bucket ? collapsed : new Set<string>()
      // Undo and explicit jumps must reveal the restored photo.
      if (focusName && folded.size) {
        const group = groupByDevice(data.photos, p => p).find(g => g.items.some(p => p.name === focusName))
        if (group && folded.has(group.key)) {
          const next = new Set(folded)
          next.delete(group.key)
          folded = next
          setCollapsed(next)
        }
      }
      // Undo can restore a photo outside the current status filter.
      const reveal = focusName !== undefined && statusFiltered && !matchesStatus(focusName)
      if (reveal) setPostingFilter('all')
      const filtered = b === bucket && (starredOnly || statusFiltered)
        ? data.photos.filter(p => (!starredOnly || starred.has(p.name)) && (reveal || matchesStatus(p.name)))
        : data.photos
      const { visiblePhotos: list } = deviceLayout(filtered, data.bursts ?? [], folded)
      let idx = 0
      if (focusName) {
        const i = list.findIndex((p) => p.name === focusName)
        if (i >= 0) idx = i
      }
      setFocused(idx)
      if (list[idx]) onSession(b, list[idx].name)
      if (data.stats) applyCountsFromStats(data.stats)
    },
    [onSession, applyCountsFromStats, starredOnly, starred, bucket, collapsed, statusFiltered, matchesStatus],
  )

  const invalidateCache = useCallback((...buckets: Bucket[]) => {
    if (buckets.length === 0) {
      cacheRef.current.clear()
      return
    }
    for (const b of buckets) {
      cacheRef.current.delete(b)
    }
  }, [])

  const loadBucket = useCallback(
    async (b: Bucket, focusName?: string, opts?: { force?: boolean }) => {
      const gen = ++loadGen.current
      setBucket(b)

      const cached = !opts?.force ? cacheRef.current.get(b) : undefined
      if (opts?.force) {
        cacheRef.current.delete(b)
      }

      // Warm cache: paint instantly and skip the network (tabs stay snappy).
      if (cached) {
        applyLibraryData(b, cached, focusName)
        setListLoading(false)
        return
      }

      if (!opts?.force) {
        // Switching tabs without cache — clear stale grid so we never show the
        // previous bucket's photos (or a false "No photos") under the new label.
        setPhotos([])
        setBursts([])
        setDirSizeBytes(null)
        setSelected(new Set())
        setFocused(0)
        setViewer(null)
        setListLoading(true)
      } else {
        setListLoading(true)
      }

      try {
        const data = await fetchLibrary(b)
        if (gen !== loadGen.current) return
        cacheRef.current.set(b, data)
        applyLibraryData(b, data, focusName)
        setListLoading(false)
        if (data.stats) {
          applyCountsFromStats(data.stats)
          onStats(data.stats, {
            reviewed: 0,
            liked: 0,
            shortlisted: 0,
            disliked: 0,
            sharing: 0,
            avg_decision_seconds: 0,
          })
        } else {
          void refreshCounts()
        }
        // Quietly retry missing/failed previews for this bucket (no gate).
        // Posted is excluded from boot warmup; tiles also retry via PreviewImg.
        if (data.photos.length > 0 && (!areDirectoryPreviewsReady() || b === 'posted')) {
          void startPreviewWarmup(b, 'both').catch(() => {})
        }
      } catch (e) {
        if (gen !== loadGen.current) return
        setListLoading(false)
        onToast(e instanceof Error ? e.message : 'Could not load library', 'error')
      }
    },
    [applyLibraryData, applyCountsFromStats, onToast, onStats, refreshCounts],
  )

  useEffect(() => {
    // Hydrate instantly from session cache before any network.
    const cached = libraryDataCache.get(bucket)
    if (cached) {
      applyLibraryData(bucket, cached, initialPhoto)
      setListLoading(false)
    }
    void loadBucket(bucket, initialPhoto).catch((e) =>
      onToast(e instanceof Error ? e.message : 'Could not load library', 'error'),
    )
    void fetchFavorites()
      .then((fav) => setStarred(new Set(fav.names ?? [])))
      .catch(() => {})
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const seenEpoch = useRef(libraryEpoch)
  useEffect(() => {
    if (!active) return
    if (seenEpoch.current === libraryEpoch) return
    seenEpoch.current = libraryEpoch
    if (libraryEpoch === 0) return
    // Cull/Compare/undo changed files — drop only touched caches, reload if viewing one.
    if (libraryTouch === 'all') {
      invalidateCache()
      void loadBucket(bucket, undefined, { force: true })
      return
    }
    invalidateCache(...libraryTouch)
    if (libraryTouch.includes(bucket)) {
      void loadBucket(bucket, undefined, { force: true })
    }
  }, [active, libraryEpoch, libraryTouch, bucket, loadBucket, invalidateCache])

  const seenJump = useRef(jumpToken)
  useEffect(() => {
    if (!active) return
    if (jumpToken === 0 || seenJump.current === jumpToken) return
    seenJump.current = jumpToken
    if (!LIBRARY_BUCKETS.includes(initialBucket)) return
    void loadBucket(initialBucket, initialPhoto || undefined)
  }, [active, jumpToken, initialBucket, initialPhoto, loadBucket])

  const toggleStar = useCallback(
    async (name: string) => {
      if (!name || starBusy) return
      const next = !starred.has(name)
      if (starredOnly && !next) {
        setSelected(prev => {
          const remaining = new Set(prev)
          remaining.delete(name)
          return remaining
        })
      }
      setStarBusy(true)
      setStarred((prev) => {
        const n = new Set(prev)
        if (next) n.add(name)
        else n.delete(name)
        return n
      })
      try {
        await setPhotoStarred(name, next)
      } catch (e) {
        setStarred((prev) => {
          const n = new Set(prev)
          if (next) n.delete(name)
          else n.add(name)
          return n
        })
        onToast(e instanceof Error ? e.message : 'Could not update favourite', 'error')
      } finally {
        setStarBusy(false)
      }
    },
    [starred, starredOnly, starBusy, onToast],
  )

  const statusPhotos = useMemo(
    () => statusFiltered ? photos.filter(p => matchesStatus(p.name)) : photos,
    [photos, statusFiltered, matchesStatus],
  )
  const { sections, visibleBursts, visiblePhotos } = useMemo(
    () => deviceLayout(starredOnly ? statusPhotos.filter(p => starred.has(p.name)) : statusPhotos, bursts, collapsed),
    [statusPhotos, bursts, starredOnly, starred, collapsed],
  )

  const starredInBucket = useMemo(
    () => statusPhotos.reduce((n, p) => n + (starred.has(p.name) ? 1 : 0), 0),
    [statusPhotos, starred],
  )

  const searchTrimmed = searchQuery.trim()
  const searchActive = searchOpen && searchTrimmed.length > 0

  const localSearchHits = useMemo((): SearchHit[] => {
    if (!searchTrimmed) return []
    return statusPhotos
      .filter((p) => matchPhotoName(p.name, searchTrimmed))
      .map((photo) => ({ photo, bucket }))
  }, [statusPhotos, searchTrimmed, bucket])

  const searchHits = searchExpanded ? searchAllHits : localSearchHits
  const searchGroups = useMemo(() => {
    const hits = (searchHits ?? []).filter(({ photo, bucket: source }) =>
      (!starredOnly || starred.has(photo.name)) && (source !== 'posting' || matchesStatus(photo.name)),
    )
    return groupByDevice(hits, h => h.photo)
  }, [searchHits, starredOnly, starred, matchesStatus])
  const displaySearchHits = useMemo(() => searchGroups.flatMap(group => group.items), [searchGroups])
  const selectAllPhotos = useMemo(
    () => searchActive ? searchGroups.flatMap(g => collapsed.has(g.key) ? [] : g.items.map(hit => hit.photo)) : visiblePhotos,
    [searchActive, searchGroups, collapsed, visiblePhotos],
  )
  const showExpandSearch =
    searchActive && !searchExpanded && displaySearchHits.length === 0 && !searchExpanding
  const searchNotFound =
    searchActive &&
    searchExpanded &&
    !searchExpanding &&
    searchAllHits !== null &&
    displaySearchHits.length === 0

  const closeSearch = useCallback(() => {
    setSearchOpen(false)
    setSearchQuery('')
    setSearchExpanded(false)
    setSearchAllHits(null)
    setSearchExpanding(false)
  }, [])

  const openSearch = useCallback(() => {
    setSearchOpen(true)
    setSearchExpanded(false)
    setSearchAllHits(null)
    window.setTimeout(() => searchInputRef.current?.focus(), 0)
  }, [])

  const expandSearch = useCallback(async () => {
    const q = searchQuery.trim()
    if (!q) return
    setSearchExpanding(true)
    setSearchExpanded(true)
    setSearchAllHits(null)
    const hits: SearchHit[] = []
    try {
      await Promise.all(
        LIBRARY_BUCKETS.map(async (b) => {
          let data = cacheRef.current.get(b)
          if (!data) {
            data = await fetchLibrary(b)
            cacheRef.current.set(b, data)
          }
          for (const photo of data.photos) {
            if (matchPhotoName(photo.name, q)) hits.push({ photo, bucket: b })
          }
        }),
      )
      hits.sort((a, b) => {
        if (a.bucket !== b.bucket) {
          return LIBRARY_BUCKETS.indexOf(a.bucket) - LIBRARY_BUCKETS.indexOf(b.bucket)
        }
        return a.photo.name.localeCompare(b.photo.name)
      })
      setSearchAllHits(hits)
    } catch (e) {
      setSearchAllHits([])
      onToast(e instanceof Error ? e.message : 'Search failed', 'error')
    } finally {
      setSearchExpanding(false)
    }
  }, [searchQuery, onToast])

  const openSearchHit = useCallback(
    async (hit: SearchHit) => {
      closeSearch()
      if (hit.bucket !== bucket) {
        await loadBucket(hit.bucket, hit.photo.name)
      } else {
        const i = visiblePhotos.findIndex((p) => p.name === hit.photo.name)
        setFocused(Math.max(0, i))
      }
      setViewer(hit.photo)
      shownAt.current = Date.now()
    },
    [closeSearch, bucket, loadBucket, visiblePhotos],
  )

  useEffect(() => {
    setSearchExpanded(false)
    setSearchAllHits(null)
    setSearchExpanding(false)
    setPostingFilter('all')
    setStarredOnly(false)
    setCollapsed(new Set())
    lastClickRef.current = -1
  }, [bucket])

  useEffect(() => {
    setSearchExpanded(false)
    setSearchAllHits(null)
  }, [searchQuery])

  useEffect(() => {
    if (!searchOpen) return
    searchInputRef.current?.focus()
  }, [searchOpen])

  useEffect(() => {
    if (searchActive) setSelected(new Set())
  }, [searchActive, searchQuery, searchExpanded])

  const pendingFocusName = useRef<string | null>(null)
  const changePostingFilter = (next: PostingFilter) => {
    if (postingFilter === next) return
    pendingFocusName.current = visiblePhotos[focused]?.name ?? null
    lastClickRef.current = -1
    setSelected(new Set())
    setSearchExpanded(false)
    setSearchAllHits(null)
    setPostingFilter(next)
  }

  // Read current UI state when the scan finishes without rescanning on every click.
  const applyPostingStatus = useEffectEvent((next: PostingStatus) => {
    cacheRef.current.delete('posted')
    const current = bucket === 'posting' ? photos : cacheRef.current.get('posting')?.photos
    if (current && (current.length !== next.files.size || current.some(p => !next.files.has(p.name)))) {
      cacheRef.current.delete('posting')
      if (bucket === 'posting' && !listLoading && !busy) {
        void loadBucket('posting', undefined, { force: true })
      }
    }
    if (posting && next.postedCount === posting.postedCount && next.files.size === posting.files.size &&
        [...next.files].every(([name, match]) => posting.files.get(name) === match)) return
    if (statusFiltered) {
      pendingFocusName.current = viewer?.name ?? visiblePhotos[focused]?.name ?? null
      lastClickRef.current = -1
      const stillVisible = (name: string) => next.files.has(name) &&
        Boolean(next.files.get(name)) === (postingFilter === 'posted')
      setSelected(prev => new Set([...prev].filter(stillVisible)))
      if (viewer && !stillVisible(viewer.name)) setViewer(null)
      if (confirm?.names.some(name => !stillVisible(name))) setConfirm(null)
      if (!exporting && exportNames?.some(name => !stillVisible(name))) setExportOpen(false)
    }
    setPosting(next)
  })

  useEffect(() => {
    if (!active) return
    let request: AbortController | undefined
    const refresh = async () => {
      request?.abort()
      request = new AbortController()
      const { signal } = request
      setCheckingPosting(true)
      try {
        const next = await fetchPostingStatus(signal)
        if (!signal.aborted) applyPostingStatus(next)
      } catch {
        if (signal.aborted) return
        setPosting(null)
        setPostingFilter('all')
      } finally {
        if (!signal.aborted) setCheckingPosting(false)
      }
    }
    void refresh()
    window.addEventListener('focus', refresh)
    return () => {
      request?.abort()
      window.removeEventListener('focus', refresh)
    }
  }, [active, bucket, counts.posting, libraryEpoch, refreshToken])

  const togglingGroup = useRef(false)
  const toggleGroup = (key: string) => {
    const next = new Set(collapsed)
    if (next.has(key)) {
      next.delete(key)
    } else {
      next.add(key)
      const section = sections.find(s => s.key === key)
      if (section && selected.size) {
        const remaining = new Set(selected)
        for (const name of section.names) remaining.delete(name)
        setSelected(remaining)
      }
    }
    lastClickRef.current = -1
    pendingFocusName.current = visiblePhotos[focused]?.name ?? null
    togglingGroup.current = true
    setCollapsed(next)
  }

  useEffect(() => {
    if (pendingFocusName.current) {
      const name = pendingFocusName.current
      pendingFocusName.current = null
      const i = visiblePhotos.findIndex((p) => p.name === name)
      setFocused(i >= 0 ? i : 0)
      return
    }
    setFocused((f) => {
      if (visiblePhotos.length === 0) return 0
      return Math.min(f, visiblePhotos.length - 1)
    })
  }, [visiblePhotos])

  useEffect(() => {
    if (!viewer || !starredOnly) return
    if (starred.has(viewer.name)) return
    const next = visiblePhotos[0] ?? null
    setViewer(next)
    if (next) shownAt.current = Date.now()
  }, [viewer, starredOnly, starred, visiblePhotos])

  useEffect(() => {
    if (!active) return
    const p = visiblePhotos[focused]
    if (p) onSession(bucket, p.name)
  }, [active, visiblePhotos, focused, bucket, onSession])

  useEffect(() => {
    if (togglingGroup.current) {
      togglingGroup.current = false
      return
    }
    if (viewer || document.activeElement?.closest('.device-heading')) return
    focusedTileRef.current?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
  }, [focused, visiblePhotos, viewer])

  const selectedList = useMemo(
    () => visiblePhotos.filter((p) => selected.has(p.name)),
    [visiblePhotos, selected],
  )

  const targets = useCallback(() => {
    // Fullscreen viewer always decides the open photo (ignore grid selection).
    if (viewer) return [viewer.name]
    if (selected.size > 0) return [...selected]
    const p = visiblePhotos[focused]
    return p ? [p.name] : []
  }, [viewer, selected, visiblePhotos, focused])

  const advanceViewerAfterRemove = useCallback(
    (prev: Photo[], removed: Set<string>) => {
      const before = visiblePhotos
      const remaining = prev.filter(p => !removed.has(p.name) && matchesStatus(p.name) && (!starredOnly || starred.has(p.name)))
      const { visiblePhotos: next } = deviceLayout(remaining, pruneBursts(bursts, removed), collapsed)
      if (!viewer || !removed.has(viewer.name)) {
        setFocused((f) => Math.min(f, Math.max(0, next.length - 1)))
        return
      }
      const idx = next.findIndex((p) => p.name === viewer.name)
      if (next.length === 0) {
        setViewer(null)
        setFocused(0)
        return
      }
      const nextIdx = idx >= 0 ? idx : Math.min(Math.max(before.findIndex((p) => p.name === viewer.name), 0), next.length - 1)
      setFocused(nextIdx)
      setViewer(next[nextIdx])
      shownAt.current = Date.now()
    },
    [viewer, visiblePhotos, bursts, starredOnly, starred, collapsed, matchesStatus],
  )

  const doMove = useCallback(
    async (names: string[], to: Bucket) => {
      if (names.length === 0 || to === bucket || busyRef.current) return
      if (!bucketAllowsMoves(bucket) || !bucketAllowsMoves(to)) {
        onToast(POSTED_READONLY_MSG, 'neutral')
        return
      }
      busyRef.current = true
      setBusy(true)
      try {
        if (names.length === 1) {
          const res = await movePhoto(names[0], bucket, to, Date.now() - shownAt.current)
          const removed = new Set(names)
          setPhotos((prev) => {
            advanceViewerAfterRemove(prev, removed)
            return prev.filter((p) => p.name !== names[0])
          })
          setBursts((prev) => pruneBursts(prev, removed))
          setSelected((prev) => {
            const n = new Set(prev)
            n.delete(names[0])
            return n
          })
          invalidateCache(bucket, to)
          if (res.stats) {
            applyCountsFromStats(res.stats)
            onStats(res.stats, {
              reviewed: 0,
              liked: 0,
              shortlisted: 0,
              disliked: 0,
              sharing: 0,
              avg_decision_seconds: 0,
            })
          }
        } else {
          const res = await movePhotosBulk(
            names.map((filename) => ({ filename, from: bucket })),
            to,
          )
          const ok = new Set(res.results.filter((r) => r.success).map((r) => r.filename))
          setPhotos((prev) => {
            advanceViewerAfterRemove(prev, ok)
            return prev.filter((p) => !ok.has(p.name))
          })
          setBursts((prev) => pruneBursts(prev, ok))
          setSelected(new Set())
          invalidateCache(bucket, to)
          if (res.stats) {
            applyCountsFromStats(res.stats)
            onStats(res.stats, {
              reviewed: 0,
              liked: 0,
              shortlisted: 0,
              disliked: 0,
              sharing: 0,
              avg_decision_seconds: 0,
            })
          }
          if (res.failedCount > 0) {
            onToast(`Moved ${res.movedCount}. ${res.failedCount} could not be moved.`, 'error')
          } else {
            onToast(`Moved ${res.movedCount} photos to ${bucketLabel(to)}`, toastToneForBucket(to))
          }
        }
        shownAt.current = Date.now()
      } catch (e) {
        onToast(e instanceof Error ? e.message : 'Move failed', 'error')
      } finally {
        busyRef.current = false
        setBusy(false)
        setConfirm(null)
      }
    },
    [bucket, advanceViewerAfterRemove, applyCountsFromStats, onStats, onToast, invalidateCache],
  )

  const requestMove = useCallback(
    (to: Bucket) => {
      if (!bucketAllowsMoves(bucket) || !bucketAllowsMoves(to)) {
        onToast(POSTED_READONLY_MSG, 'neutral')
        return
      }
      if (to === bucket) {
        onToast(`Already in ${bucketLabel(to)}`, 'neutral')
        return
      }
      const names = targets()
      if (names.length === 0) {
        onToast('Nothing selected', 'neutral')
        return
      }
      if (names.length > 1) {
        setConfirm({ to, names })
        return
      }
      void doMove(names, to)
    },
    [targets, doMove, bucket, onToast],
  )

  const runUndo = useCallback(async () => {
    if (busyRef.current) return
    busyRef.current = true
    setBusy(true)
    let restore: UndoPhoto | undefined
    try {
      const res = await undoLast()
      if (!res.success) {
        onToast('Nothing to undo', 'neutral')
        return
      }
      invalidateCache()
      if (res.stats) {
        applyCountsFromStats(res.stats)
        onStats(res.stats, {
          reviewed: 0,
          liked: 0,
          shortlisted: 0,
          disliked: 0,
          sharing: 0,
          avg_decision_seconds: 0,
        })
      }
      const restored = res.photos ?? []
      restore =
        (res.photo ? restored.find((p) => p.name === res.photo) : undefined) ?? restored[0]
      onToast(res.count && res.count > 1 ? `Undid ${res.count} photos` : 'Undone', 'neutral')
    } catch (e) {
      onToast(e instanceof Error ? e.message : 'Undo failed', 'error')
    } finally {
      busyRef.current = false
      setBusy(false)
    }

    if (!restore) {
      void loadBucket(bucket, undefined, { force: true })
      return
    }

    // Reload the bucket the photo returned to, then reopen it in the viewer.
    await loadBucket(restore.bucket, restore.name, { force: true })
    const bust = restore.url.includes('?') ? '&' : '?'
    setViewer({ name: restore.name, url: `${restore.url}${bust}u=${Date.now()}` })
    shownAt.current = Date.now()
  }, [bucket, loadBucket, onToast, onStats, applyCountsFromStats, invalidateCache])

  const exportPhotoCount = exportNames?.length ?? photos.length

  const openPhotoExport = useCallback(
    (names: string[] | null) => {
      setExportNames(names)
      setExportMode('compressed')
      const suffix = names ? 'selected' : bucket
      setExportPath(`~/Desktop/sorta-${suffix}-export`)
      setExportOpen(true)
    },
    [bucket],
  )

  const runExportPhotos = useCallback(async () => {
    const dest = exportPath.trim()
    if (!dest) {
      onToast('Enter a destination folder path', 'error')
      return
    }
    if (!canExportPhotos(bucket)) {
      onToast('Export is not available for this category', 'error')
      return
    }
    if (exportNames && exportNames.length === 0) {
      onToast('No photos selected to export', 'error')
      return
    }
    setExporting(true)
    try {
      const res = await exportBucket(bucket, dest, {
        batchSize: EXPORT_BATCH_SIZE,
        maxBytes: exportMode === 'compressed' ? EXPORT_MAX_BYTES : undefined,
        mode: exportMode,
        names: exportNames ?? undefined,
      })
      setExportOpen(false)
      setExportNames(null)
      if (res.failed > 0) {
        onToast(`Exported ${res.exported} · ${res.failed} failed · ${res.batches} batches`, 'error')
      } else {
        const quality =
          exportMode === 'original' ? 'as originals' : 'compressed to ≤15MB'
        onToast(
          `Exported ${res.exported} photos ${quality} into ${res.batches} batches at ${res.destination}`,
          toastToneForBucket(bucket),
        )
      }
    } catch (e) {
      onToast(e instanceof Error ? e.message : 'Export failed', 'error')
    } finally {
      setExporting(false)
    }
  }, [bucket, exportMode, exportNames, exportPath, onToast])

  const downloadFileList = useCallback(
    (files: string[], b: Bucket, selected: boolean) => {
      const category = b === 'root' ? 'unclassified' : b
      const payload = {
        category,
        count: files.length,
        files,
        ...(selected ? { selection: true } : {}),
      }
      const blob = new Blob([JSON.stringify(payload, null, 2)], { type: 'application/json' })
      const url = URL.createObjectURL(blob)
      const a = document.createElement('a')
      a.href = url
      a.download = selected ? `sorta-${category}-selected-files.json` : `sorta-${category}-files.json`
      a.click()
      URL.revokeObjectURL(url)
      onToast(
        `Exported ${files.length} file name${files.length === 1 ? '' : 's'}${selected ? ' (selected)' : ''} from ${bucketLabel(b)}`,
        toastToneForBucket(b),
      )
    },
    [onToast],
  )

  const exportBucketFileList = useCallback(
    async (b: Bucket) => {
      try {
        let data = cacheRef.current.get(b)
        if (!data) {
          data = await fetchLibrary(b)
          cacheRef.current.set(b, data)
        }
        downloadFileList(
          data.photos.map((p) => p.name),
          b,
          false,
        )
      } catch (e) {
        onToast(e instanceof Error ? e.message : 'Could not export file list', 'error')
      }
    },
    [downloadFileList, onToast],
  )

  const exportSelectedFileList = useCallback(() => {
    const files = [...selected]
    if (files.length === 0) {
      onToast('Select photos first', 'error')
      return
    }
    downloadFileList(files, bucket, true)
  }, [bucket, downloadFileList, onToast, selected])

  const runResetUnclassified = useCallback(async () => {
    if (busyRef.current) return
    busyRef.current = true
    setBusy(true)
    try {
      const res = await resetToUnclassified()
      setResetOpen(false)
      invalidateCache()
      if (res.stats) {
        applyCountsFromStats(res.stats)
        onStats(res.stats, {
          reviewed: 0,
          liked: 0,
          shortlisted: 0,
          disliked: 0,
          sharing: 0,
          avg_decision_seconds: 0,
        })
      }
      if (res.failedCount > 0) {
        onToast(`Moved ${res.movedCount} · ${res.failedCount} failed`, 'error')
      } else if (res.movedCount === 0) {
        onToast('Nothing to move — already all unclassified', 'neutral')
      } else {
        onToast(`Moved ${res.movedCount} photos to Unclassified`, 'root')
      }
    } catch (e) {
      onToast(e instanceof Error ? e.message : 'Reset failed', 'error')
    } finally {
      busyRef.current = false
      setBusy(false)
    }
    void loadBucket('root', undefined, { force: true })
  }, [invalidateCache, loadBucket, onToast, onStats, applyCountsFromStats])

  const runDetectBursts = useCallback(async () => {
    if (detecting || photos.length === 0) return
    setDetecting(true)
    try {
      const data = await detectBursts(bucket)
      cacheRef.current.set(bucket, data)
      applyLibraryData(bucket, data)
      const n = data.bursts?.length ?? 0
      onToast(
        n === 0
          ? 'No bursts found (need ≥3 frames within 1s)'
          : `Found ${n} burst${n === 1 ? '' : 's'}`,
        'neutral',
      )
    } catch (e) {
      onToast(e instanceof Error ? e.message : 'Burst detection failed', 'error')
    } finally {
      setDetecting(false)
    }
  }, [detecting, photos.length, bucket, applyLibraryData, onToast])

  const runBurstKeep = useCallback(
    async (keepName: string) => {
      if (busyRef.current || detecting) return
      busyRef.current = true
      setBusy(true)
      try {
        const res = await burstKeep(keepName, bucket)
        const moved = new Set(res.moved)
        setPhotos((prev) => {
          advanceViewerAfterRemove(prev, moved)
          return prev.filter((p) => !moved.has(p.name))
        })
        setBursts((prev) => prev.filter((g) => !g.photos.some((p) => moved.has(p.name))))
        setSelected(new Set())
        invalidateCache()
        onToast(`Kept ${keepName} · discarded ${Math.max(0, res.moved.length - 1)}`, 'liked')
        if (res.stats) {
          applyCountsFromStats(res.stats)
          onStats(res.stats, {
            reviewed: 0,
            liked: 0,
            shortlisted: 0,
            disliked: 0,
            sharing: 0,
            avg_decision_seconds: 0,
          })
        }
      } catch (e) {
        onToast(e instanceof Error ? e.message : 'Burst keep failed', 'error')
      } finally {
        busyRef.current = false
        setBusy(false)
      }
    },
    [bucket, detecting, advanceViewerAfterRemove, applyCountsFromStats, onStats, onToast, invalidateCache],
  )

  const toggleSelect = (name: string) => {
    setSelected((prev) => {
      const n = new Set(prev)
      if (n.has(name)) n.delete(name)
      else n.add(name)
      return n
    })
  }

  const toggleSelectNames = useCallback((names: string[]) => {
    if (names.length === 0) return
    setSelected((prev) => {
      const n = new Set(prev)
      const allSelected = names.every((name) => n.has(name))
      if (allSelected) {
        for (const name of names) n.delete(name)
      } else {
        for (const name of names) n.add(name)
      }
      return n
    })
  }, [])

  useEffect(() => {
    const el = justifiedRef.current
    if (!el) return
    const ro = new ResizeObserver((entries) => {
      const w = entries[0]?.contentRect.width ?? 0
      if (w > 0) setContainerWidth(w)
    })
    ro.observe(el)
    setContainerWidth(el.clientWidth)
    return () => ro.disconnect()
  }, [visiblePhotos.length, bucket, searchActive])

  const grids = useMemo(() => sections.map(section => {
    const items = section.singles.map(p => ({
      name: p.name,
      aspectRatio: aspectRatios.get(p.name) ?? 1,
    }))
    return { ...section, rows: packJustifiedRows(items, containerWidth, JUSTIFIED_ROW_HEIGHT, JUSTIFIED_GAP) }
  }), [sections, aspectRatios, containerWidth])

  const photoIndexByName = useMemo(
    () => new Map(visiblePhotos.map((p, i) => [p.name, i])),
    [visiblePhotos],
  )

  const noteThumbAspect = useCallback((name: string, img: HTMLImageElement) => {
    const { naturalWidth: w, naturalHeight: h } = img
    if (w <= 0 || h <= 0) return
    const ar = w / h
    setAspectRatios((prev) => {
      if (prev.get(name) === ar) return prev
      const next = new Map(prev)
      next.set(name, ar)
      return next
    })
  }, [])

  const selectRowContaining = useCallback(
    (name: string) => {
      const row = grids.flatMap(grid => grid.rows).find(r => r.some(t => t.name === name))
      if (!row) return
      toggleSelectNames(row.map((t) => t.name))
    },
    [grids, toggleSelectNames],
  )

  const onTileClick = (index: number, e: React.MouseEvent) => {
    const photo = visiblePhotos[index]
    if (!photo) return
    if (e.altKey) {
      e.preventDefault()
      selectRowContaining(photo.name)
      setFocused(index)
      lastClickRef.current = index
      return
    }
    if (e.shiftKey && lastClickRef.current >= 0) {
      const a = Math.min(lastClickRef.current, index)
      const b = Math.max(lastClickRef.current, index)
      setSelected((prev) => {
        const n = new Set(prev)
        for (let i = a; i <= b; i++) {
          const p = visiblePhotos[i]
          if (p) n.add(p.name)
        }
        return n
      })
      setFocused(index)
      return
    }
    if (e.metaKey || e.ctrlKey) {
      toggleSelect(photo.name)
      setFocused(index)
      lastClickRef.current = index
      return
    }
    if (searchOpen) closeSearch()
    setFocused(index)
    lastClickRef.current = index
    setViewer(photo)
    shownAt.current = Date.now()
  }

  useEffect(() => {
    setShowExif(false)
    setExif(null)
  }, [viewer?.name])

  useEffect(() => {
    if (!toolsOpen) {
      setExportSubOpen(false)
      return
    }
    const onDocDown = (e: MouseEvent) => {
      const t = e.target as Node
      if (toolsMenuRef.current?.contains(t)) return
      setToolsOpen(false)
    }
    document.addEventListener('mousedown', onDocDown)
    return () => document.removeEventListener('mousedown', onDocDown)
  }, [toolsOpen])

  useEffect(() => {
    if (!viewer || !showExif) {
      if (!showExif) setExif(null)
      return
    }
    let cancelled = false
    void fetchExif(viewer.name, bucket)
      .then((meta) => {
        if (!cancelled) setExif(meta)
      })
      .catch(() => {
        if (!cancelled) setExif(null)
      })
    return () => {
      cancelled = true
    }
  }, [viewer, showExif, bucket])

  const revealInFinder = useCallback(() => {
    if (!viewer) return
    void revealPhoto(viewer.name, bucket)
      .then(() => onToast('Shown in Finder', 'neutral'))
      .catch((err: unknown) =>
        onToast(err instanceof Error ? err.message : 'Could not show in Finder', 'error'),
      )
  }, [viewer, bucket, onToast])

  const navigateViewer = useCallback(
    (delta: -1 | 1) => {
      if (!viewer) return
      const burst = burstContaining(visibleBursts, viewer.name)
      if (burst) {
        const bi = burst.photos.findIndex((p) => p.name === viewer.name)
        const nextBi = bi + delta
        if (nextBi < 0 || nextBi >= burst.photos.length) return
        const nextPhoto = burst.photos[nextBi]
        const gi = visiblePhotos.findIndex((p) => p.name === nextPhoto.name)
        if (gi < 0) return
        setFocused(gi)
        setViewer(visiblePhotos[gi])
        shownAt.current = Date.now()
        return
      }
      const next = focused + delta
      if (next >= 0 && next < visiblePhotos.length) {
        setFocused(next)
        setViewer(visiblePhotos[next])
        shownAt.current = Date.now()
      }
    },
    [viewer, visibleBursts, visiblePhotos, focused],
  )

  useKeyboard(
    (e) => {
      if (!activeRef.current) return
      if (detecting) return
      if (confirm) {
        if (e.key === 'Escape') {
          e.preventDefault()
          setConfirm(null)
        }
        return
      }
      if (toolsOpen) {
        if (e.key === 'Escape') {
          e.preventDefault()
          setToolsOpen(false)
        }
        return
      }
      if (exportOpen) {
        if (e.key === 'Escape' && !exporting) {
          e.preventDefault()
          setExportOpen(false)
        }
        return
      }
      if (resetOpen) {
        if (e.key === 'Escape' && !busy) {
          e.preventDefault()
          setResetOpen(false)
        }
        return
      }
      if (viewer) {
        if (searchOpen) closeSearch()
        if (e.key === 'i' || e.key === 'I') {
          e.preventDefault()
          setShowExif((p) => !p)
          return
        }
        if (e.key === 'o' || e.key === 'O') {
          e.preventDefault()
          revealInFinder()
          return
        }
        if (e.key === '*') {
          e.preventDefault()
          void toggleStar(viewer.name)
          return
        }
        if (e.key === 'Escape') {
          e.preventDefault()
          setViewer(null)
          return
        }
        if (e.key === 'f' || e.key === 'F') {
          e.preventDefault()
          onToggleFullscreen()
          return
        }
        if (e.key === 'ArrowRight' || e.key === 'ArrowLeft') {
          e.preventDefault()
          navigateViewer(e.key === 'ArrowRight' ? 1 : -1)
          return
        }
        if (e.key === 'l' || e.key === 'L') {
          e.preventDefault()
          requestMove('liked')
        } else if (e.key === 't' || e.key === 'T') {
          e.preventDefault()
          requestMove('shortlisted')
        } else if (e.key === 'p' || e.key === 'P') {
          e.preventDefault()
          requestMove('posting')
        } else if (e.key === 'd' || e.key === 'D') {
          e.preventDefault()
          requestMove('disliked')
        } else if (e.key === 's' || e.key === 'S') {
          e.preventDefault()
          requestMove('sharing')
        } else if (e.key === 'u' || e.key === 'U') {
          e.preventDefault()
          requestMove('root')
        } else if (e.key === 'Delete' && bucket !== 'disliked') {
          e.preventDefault()
          requestMove('disliked')
        } else if (e.key === 'Backspace' || ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'z')) {
          e.preventDefault()
          void runUndo()
        }
        return
      }
      if (searchOpen) {
        if (e.key === 'Escape') {
          e.preventDefault()
          closeSearch()
        }
        return
      }

      if (e.key === 'f' || e.key === 'F') {
        e.preventDefault()
        onToggleFullscreen()
        return
      }
      if (e.key === 'Backspace' || ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'z')) {
        e.preventDefault()
        void runUndo()
        return
      }
      if (visiblePhotos.length === 0) return

      // Grid browsing is mouse-only; arrow keys only navigate when a viewer is open.
      if (
        e.key === 'ArrowRight' ||
        e.key === 'ArrowLeft' ||
        e.key === 'ArrowDown' ||
        e.key === 'ArrowUp'
      ) {
        return
      }

      if (e.key === ' ') {
        e.preventDefault()
        const p = visiblePhotos[focused]
        if (p) toggleSelect(p.name)
      } else if (e.key === 'Enter') {
        e.preventDefault()
        const p = visiblePhotos[focused]
        if (p) {
          setViewer(p)
          shownAt.current = Date.now()
        }
      } else if (e.key === 'l' || e.key === 'L') {
        e.preventDefault()
        requestMove('liked')
      } else if (e.key === 't' || e.key === 'T') {
        e.preventDefault()
        requestMove('shortlisted')
      } else if (e.key === 'p' || e.key === 'P') {
        e.preventDefault()
        requestMove('posting')
      } else if (e.key === 'd' || e.key === 'D') {
        e.preventDefault()
        requestMove('disliked')
      } else if (e.key === 's' || e.key === 'S') {
        e.preventDefault()
        requestMove('sharing')
      } else if (e.key === 'u' || e.key === 'U') {
        e.preventDefault()
        requestMove('root')
      } else if (e.key === 'Delete' && bucket !== 'disliked') {
        e.preventDefault()
        requestMove('disliked')
      } else if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'a') {
        e.preventDefault()
        setSelected(new Set(visiblePhotos.map((p) => p.name)))
      }
    },
    [visiblePhotos, visibleBursts, focused, viewer, confirm, toolsOpen, exportOpen, exporting, resetOpen, busy, detecting, bucket, searchOpen, closeSearch, requestMove, runUndo, onToggleFullscreen, revealInFinder, toggleStar, navigateViewer],
  )

  const onDragStart = (e: React.DragEvent, name: string) => {
    if (!bucketAllowsMoves(bucket)) {
      e.preventDefault()
      return
    }
    const names = selected.has(name) && selected.size > 0 ? [...selected] : [name]
    e.dataTransfer.setData('application/x-sorta-photos', JSON.stringify(names))
    e.dataTransfer.effectAllowed = 'move'
  }

  const onDropBucket = (e: React.DragEvent, to: Bucket) => {
    e.preventDefault()
    setDragOver(null)
    if (!bucketAllowsMoves(bucket) || !bucketAllowsMoves(to)) return
    try {
      const names = JSON.parse(e.dataTransfer.getData('application/x-sorta-photos')) as string[]
      if (!Array.isArray(names) || names.length === 0) return
      if (names.length > 1) setConfirm({ to, names })
      else void doMove(names, to)
    } catch {
      /* ignore */
    }
  }

  const compareReady = selectedList.length >= 2 && selectedList.length <= 4
  const viewerBurst = viewer ? burstContaining(visibleBursts, viewer.name) : undefined
  const viewerBurstIndex = viewerBurst
    ? viewerBurst.photos.findIndex((p) => p.name === viewer!.name)
    : -1
  const viewerCanPrev = viewerBurst
    ? viewerBurstIndex > 0
    : focused > 0
  const viewerCanNext = viewerBurst
    ? viewerBurstIndex >= 0 && viewerBurstIndex < viewerBurst.photos.length - 1
    : focused < visiblePhotos.length - 1
  return (
    <div className={`library${fullscreen ? ' library--fs' : ''}`}>
      <section className="library-main">
        <div className="category-cards">
          {LIBRARY_BUCKETS.map((b) => (
            <button
              key={b}
              type="button"
              className={`category-card category-card--${b}${bucket === b ? ' category-card--active' : ''}${dragOver === b ? ' category-card--drag' : ''}`}
              disabled={detecting}
              title={
                b === 'posted'
                  ? 'Posted — Finder-managed archive of finals already posted'
                  : bucketLabel(b)
              }
              onClick={() => void loadBucket(b)}
              onDragOver={(e) => {
                if (!bucketAllowsMoves(b) || !bucketAllowsMoves(bucket)) return
                e.preventDefault()
                setDragOver(b)
              }}
              onDragLeave={() => setDragOver(null)}
              onDrop={(e) => onDropBucket(e, b)}
            >
              <span className="category-card-label">{bucketLabel(b)}</span>
              <span className="category-card-count">
                {b === 'posting' && posting ? posting.files.size
                  : b === 'posted' && posting ? posting.postedCount : counts[b]}
                {b === 'posting' && posting && <PostingProgress status={posting} />}
              </span>
            </button>
          ))}
        </div>
        {bucket === 'posting' && (
          <PostingFilters status={posting} filter={postingFilter} onChange={changePostingFilter}
            refreshing={checkingPosting} refresh={() => setRefreshToken(v => v + 1)}
            disabled={busy || detecting || listLoading || searchExpanding} />
        )}
        <div className="library-toolbar">
          <div className="library-toolbar-meta">
            <span className="muted">
              {bucketLabel(bucket)}
              {bucket === 'posted' ? ' · Finder-managed' : ''} ·{' '}
              {listLoading && photos.length === 0
                ? counts[bucket] > 0
                  ? `${counts[bucket].toLocaleString()}…`
                  : '…'
                : starredOnly || statusFiltered
                  ? `${visiblePhotos.length} of ${photos.length}`
                  : photos.length}
              {dirSizeBytes !== null ? ` · ${formatDirSize(dirSizeBytes)}` : ''}
              {visibleBursts.length > 0
                ? ` · ${visibleBursts.length} burst${visibleBursts.length === 1 ? '' : 's'}`
                : ''}
              {selected.size > 0 ? ` · ${selected.size} selected` : ''}
            </span>
            <button
              type="button"
              className={`filter-star${starredOnly ? ' filter-star--on' : ''}`}
              aria-pressed={starredOnly}
              disabled={detecting || (photos.length > 0 && starredInBucket === 0 && !starredOnly)}
              title={
                starredOnly
                  ? 'Show all photos'
                  : starredInBucket === 0
                    ? 'No starred photos in this view'
                    : 'Show starred only'
              }
              onClick={() => {
                pendingFocusName.current = visiblePhotos[focused]?.name ?? null
                setSelected(new Set())
                lastClickRef.current = -1
                setStarredOnly((v) => !v)
              }}
            >
              {starredOnly ? '★ Starred' : '☆ Starred'}
              {starredInBucket > 0 ? ` · ${starredInBucket}` : ''}
            </button>
            <button
              type="button"
              className={`filter-star${showNames ? ' filter-star--active' : ''}`}
              aria-pressed={showNames}
              disabled={detecting}
              title={showNames ? 'Hide file names' : 'Show file names'}
              onClick={() => setShowNames((v) => !v)}
            >
              Show names
            </button>
            <div className={`library-search${searchOpen ? ' library-search--open' : ''}`}>
              {!searchOpen ? (
                <button
                  type="button"
                  className="library-search-toggle"
                  disabled={detecting}
                  title="Search by file name"
                  aria-label="Search by file name"
                  onClick={openSearch}
                >
                  <svg width="15" height="15" viewBox="0 0 16 16" fill="none" aria-hidden="true">
                    <circle cx="6.5" cy="6.5" r="4.5" stroke="currentColor" strokeWidth="1.5" />
                    <path d="M10 10l3.5 3.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
                  </svg>
                </button>
              ) : (
                <div className="library-search-bar">
                  <svg
                    className="library-search-bar-icon"
                    width="14"
                    height="14"
                    viewBox="0 0 16 16"
                    fill="none"
                    aria-hidden="true"
                  >
                    <circle cx="6.5" cy="6.5" r="4.5" stroke="currentColor" strokeWidth="1.5" />
                    <path d="M10 10l3.5 3.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
                  </svg>
                  <input
                    ref={searchInputRef}
                    type="search"
                    className="library-search-input"
                    placeholder={`Search in ${bucketLabel(bucket)}…`}
                    value={searchQuery}
                    autoComplete="off"
                    spellCheck={false}
                    onChange={(e) => setSearchQuery(e.target.value)}
                    onKeyDown={(e) => {
                      if (e.key === 'Escape') {
                        e.preventDefault()
                        e.stopPropagation()
                        closeSearch()
                      }
                    }}
                  />
                  <button
                    type="button"
                    className="library-search-clear"
                    title="Close search"
                    aria-label="Close search"
                    onClick={closeSearch}
                  >
                    ×
                  </button>
                </div>
              )}
            </div>
          </div>
          <div className="library-toolbar-actions">
            {visiblePhotos.length > 0 && (
              <span className="muted library-toolbar-hint">⌥-click select row</span>
            )}
            <button
              type="button"
              className="btn btn--neutral btn--small"
              disabled={busy || detecting}
              onClick={() => void runUndo()}
              title="Undo (⌫)"
            >
              Undo <kbd>⌫</kbd>
            </button>
            <button
              type="button"
              className="btn btn--neutral btn--small"
              disabled={selectAllPhotos.length === 0 || detecting || searchExpanded}
              onClick={() => setSelected(new Set(selectAllPhotos.map((p) => p.name)))}
            >
              Select All
            </button>
            {selected.size > 0 && (
              <button type="button" className="btn btn--neutral btn--small" onClick={() => setSelected(new Set())}>
                Clear
              </button>
            )}
            {compareReady && (
              <button
                type="button"
                className="btn btn--neutral btn--small"
                onClick={() => onOpenCompare(selectedList, bucket)}
              >
                Compare
              </button>
            )}

            <div className="toolbar-menu" ref={toolsMenuRef}>
              <button
                type="button"
                className={`btn btn--neutral btn--small${toolsOpen ? ' btn--menu-open' : ''}`}
                disabled={detecting}
                aria-haspopup="menu"
                aria-expanded={toolsOpen}
                onClick={() => setToolsOpen((o) => !o)}
              >
                Tools ▾
              </button>
              {toolsOpen && (
                <div className="toolbar-menu-panel" role="menu">
                  <button
                    type="button"
                    role="menuitem"
                    className="toolbar-menu-item"
                    disabled={busy || detecting || photos.length === 0}
                    onClick={() => {
                      setToolsOpen(false)
                      void runDetectBursts()
                    }}
                  >
                    {detecting ? 'Detecting bursts…' : 'Detect bursts'}
                  </button>
                  <button
                    type="button"
                    role="menuitem"
                    className={`toolbar-menu-item toolbar-menu-item--submenu${exportSubOpen ? ' toolbar-menu-item--open' : ''}`}
                    aria-expanded={exportSubOpen}
                    onClick={() => setExportSubOpen((o) => !o)}
                  >
                    Export {exportSubOpen ? '▾' : '▸'}
                  </button>
                  {exportSubOpen && (
                    <div className="toolbar-submenu" role="group" aria-label="Export">
                      <button
                        type="button"
                        role="menuitem"
                        className="toolbar-menu-item"
                        disabled={photos.length === 0}
                        onClick={() => {
                          setToolsOpen(false)
                          void exportBucketFileList(bucket)
                        }}
                      >
                        {starredOnly || statusFiltered ? 'All bucket file names' : 'File names'} (JSON) · {photos.length}
                      </button>
                      <button
                        type="button"
                        role="menuitem"
                        className="toolbar-menu-item"
                        disabled={selected.size === 0}
                        onClick={() => {
                          setToolsOpen(false)
                          exportSelectedFileList()
                        }}
                      >
                        Selected file names (JSON) · {selected.size}
                      </button>
                      {canExportPhotos(bucket) && (
                        <>
                          <button
                            type="button"
                            role="menuitem"
                            className="toolbar-menu-item"
                            disabled={busy || exporting || photos.length === 0}
                            onClick={() => {
                              setToolsOpen(false)
                              openPhotoExport(null)
                            }}
                          >
                            {starredOnly || statusFiltered ? 'Entire bucket' : 'All photos'} · {photos.length}
                          </button>
                          <button
                            type="button"
                            role="menuitem"
                            className="toolbar-menu-item"
                            disabled={busy || exporting || selected.size === 0}
                            onClick={() => {
                              setToolsOpen(false)
                              openPhotoExport([...selected])
                            }}
                          >
                            Selected photos… · {selected.size}
                          </button>
                        </>
                      )}
                    </div>
                  )}
                  {bucket === 'root' && (
                    <button
                      type="button"
                      role="menuitem"
                      className="toolbar-menu-item toolbar-menu-item--danger"
                      disabled={
                        busy ||
                        detecting ||
                        (counts.liked === 0 &&
                          counts.shortlisted === 0 &&
                          counts.posting === 0 &&
                          counts.sharing === 0 &&
                          counts.disliked === 0)
                      }
                      onClick={() => {
                        setToolsOpen(false)
                        setResetOpen(true)
                      }}
                    >
                      Reset all to Unclassified
                    </button>
                  )}
                </div>
              )}
            </div>
          </div>
        </div>

        {selected.size > 0 && (
          <div className="selection-bar">
            <span>{selected.size} selected</span>
            {bucketAllowsMoves(bucket) ? (
              <>
                {bucket !== 'disliked' && (
                  <button type="button" className="btn btn--dislike btn--small" disabled={busy} onClick={() => requestMove('disliked')}>
                    Disliked
                  </button>
                )}
                {bucket !== 'sharing' && (
                  <button type="button" className="btn btn--sharing btn--small" disabled={busy} onClick={() => requestMove('sharing')}>
                    Sharing
                  </button>
                )}
                {bucket !== 'liked' && (
                  <button type="button" className="btn btn--like btn--small" disabled={busy} onClick={() => requestMove('liked')}>
                    Liked
                  </button>
                )}
                {bucket !== 'shortlisted' && (
                  <button
                    type="button"
                    className="btn btn--shortlisted btn--small"
                    disabled={busy}
                    onClick={() => requestMove('shortlisted')}
                  >
                    Shortlisted
                  </button>
                )}
                {bucket !== 'posting' && (
                  <button type="button" className="btn btn--posting btn--small" disabled={busy} onClick={() => requestMove('posting')}>
                    Posting
                  </button>
                )}
                {bucket !== 'root' && (
                  <button type="button" className="btn btn--neutral btn--small" disabled={busy} onClick={() => requestMove('root')}>
                    Unclassified
                  </button>
                )}
              </>
            ) : (
              <span className="muted">{POSTED_READONLY_MSG}</span>
            )}
          </div>
        )}

        {searchActive ? (
          <div className="library-scroll library-search-results">
            {searchExpanding ? (
              <div className="state">
                <p>Searching all categories…</p>
              </div>
            ) : displaySearchHits.length > 0 ? (
              <>
                <p className="library-search-summary muted">
                  {searchExpanded
                    ? `${displaySearchHits.length} match${displaySearchHits.length === 1 ? '' : 'es'} across all categories`
                    : `${displaySearchHits.length} match${displaySearchHits.length === 1 ? '' : 'es'} in ${bucketLabel(bucket)}`}
                </p>
                {searchGroups.map(group => (
                  <section className="device-group" key={group.key}>
                    <DeviceHeading name={group.name} names={group.items.map(hit => hit.photo.name)}
                      selected={selected} onSelect={toggleSelectNames} disabled={busy || detecting || searchExpanded}
                      expanded={!collapsed.has(group.key)} onToggle={() => toggleGroup(group.key)} />
                    {!collapsed.has(group.key) && <div className="library-search-grid">
                      {group.items.map((hit) => (
                        <button
                          key={`${hit.bucket}:${hit.photo.name}`}
                          type="button"
                          className={`library-search-hit${!searchExpanded && selected.has(hit.photo.name) ? ' library-search-hit--selected' : ''}`}
                          onClick={() => void openSearchHit(hit)}
                        >
                          <div className="library-search-hit-media">
                            <PreviewImg src={imageUrl(hit.photo.url, 'thumb')} alt={hit.photo.name} />
                            {bucket === 'posting' && hit.bucket === 'posting' && <PostedTick filename={posting?.files.get(hit.photo.name)} />}
                          </div>
                          <span className="library-search-hit-name" title={hit.photo.name}>
                            {hit.photo.name}
                          </span>
                          {searchExpanded && (
                            <span className="library-search-hit-bucket muted">{bucketLabel(hit.bucket)}</span>
                          )}
                        </button>
                      ))}
                    </div>}
                  </section>
                ))}
              </>
            ) : showExpandSearch ? (
              <div className="state library-search-empty">
                <p>No matches in {bucketLabel(bucket)}{starredOnly || statusFiltered ? ' with these filters' : ''}</p>
                <p className="muted">Search other categories and Unclassified?</p>
                <button
                  type="button"
                  className="btn btn--neutral btn--small"
                  disabled={searchExpanding}
                  onClick={() => void expandSearch()}
                >
                  Expand search
                </button>
              </div>
            ) : searchNotFound ? (
              <div className="state">
                <p>Not found</p>
                <p className="muted">No photo matches “{searchTrimmed}” in any category.</p>
              </div>
            ) : null}
          </div>
        ) : photos.length === 0 && listLoading ? (
          <div className="state">
            <p>Loading photos…</p>
            <p className="muted">
              {counts[bucket] > 0
                ? `${counts[bucket].toLocaleString()} in ${bucketLabel(bucket)}`
                : `Opening ${bucketLabel(bucket)}`}
            </p>
          </div>
        ) : photos.length === 0 ? (
          <div className="state">
            <p>No photos here.</p>
            <p className="muted">Photos you move to this bucket will appear here.</p>
          </div>
        ) : sections.length === 0 ? (
          <div className="state">
            <p>{statusFiltered ? `No ${postingFilter} photos match this view.` : 'No starred photos here.'}</p>
            <p className="muted">Clear the active filters to see more photos.</p>
          </div>
        ) : (
          <div className="library-scroll" ref={justifiedRef}>
            {grids.map(grid => (
              <section key={grid.key} className="device-group">
                <DeviceHeading name={grid.name} names={grid.names}
                  selected={selected} onSelect={toggleSelectNames} disabled={busy || detecting || listLoading}
                  expanded={!collapsed.has(grid.key)} onToggle={() => toggleGroup(grid.key)} />
                {grid.bursts.length > 0 && (
                  <div className="burst-groups">
                    <h3 className="section-title">Bursts</h3>
                    {grid.bursts.map((g) => {
                      const allSelected = g.photos.length > 0 && g.photos.every((p) => selected.has(p.name))
                      return (
                      <div key={g.id} className="burst-group">
                        <div className="burst-group-header">
                          <span>
                            Burst · {g.size} photos
                            {g.photos[0]?.taken_at ? ` · ${g.photos[0].taken_at}` : ''}
                          </span>
                          <button
                            type="button"
                            className="btn btn--neutral btn--small"
                            disabled={busy || detecting || g.photos.length === 0}
                            onClick={() => {
                              setSelected((prev) => {
                                const n = new Set(prev)
                                if (allSelected) {
                                  for (const p of g.photos) n.delete(p.name)
                                } else {
                                  for (const p of g.photos) n.add(p.name)
                                }
                                return n
                              })
                            }}
                          >
                            {allSelected ? 'Deselect' : 'Select all'}
                          </button>
                        </div>
                        <div className="burst-group-strip">
                          {g.photos.map((p) => {
                            const i = photoIndexByName.get(p.name) ?? -1
                            return (
                              <div
                                key={p.name}
                                ref={focused === i ? focusedTileRef : undefined}
                                className={`photo-tile photo-tile--burst${showNames ? ' photo-tile--named' : ''}${selected.has(p.name) ? ' photo-tile--selected' : ''}`}
                                title={p.name}
                                draggable={bucketAllowsMoves(bucket)}
                                onDragStart={(e) => onDragStart(e, p.name)}
                                onClick={(e) => onTileClick(i, e)}
                              >
                                <div className="photo-tile-media">
                                  <label className="photo-check" onClick={(e) => e.stopPropagation()}>
                                    <input
                                      type="checkbox"
                                      checked={selected.has(p.name)}
                                      onChange={() => toggleSelect(p.name)}
                                    />
                                  </label>
                                  <PreviewImg src={imageUrl(p.url, 'thumb')} alt={p.name} />
                                  {bucket === 'posting' && <PostedTick filename={posting?.files.get(p.name)} />}
                                  {starred.has(p.name) && (
                                    <span className="photo-star-badge" title="Starred" aria-label="Starred">
                                      ★
                                    </span>
                                  )}
                                  {bucketAllowsMoves(bucket) && !g.partial && (
                                    <button
                                      type="button"
                                      className="burst-keep-one"
                                      disabled={busy || detecting}
                                      onClick={(e) => {
                                        e.stopPropagation()
                                        void runBurstKeep(p.name)
                                      }}
                                      title="Keep this, move rest to Disliked"
                                    >
                                      Keep
                                    </button>
                                  )}
                                </div>
                                {showNames && <span className="photo-tile-name">{p.name}</span>}
                              </div>
                            )
                          })}
                        </div>
                      </div>
                      )
                    })}
                  </div>
                )}

                {grid.singles.length > 0 && (
                  <div className="singles-section">
                    {grid.bursts.length > 0 && <h3 className="section-title">Singles</h3>}
                    <div
                      className="photo-justified"
                      style={{ ['--justified-gap' as string]: `${JUSTIFIED_GAP}px` }}
                    >
                      {grid.rows.map((row, rowIdx) => (
                        <div key={rowIdx} className="photo-justified-row">
                          {row.map((tile) => {
                            const i = photoIndexByName.get(tile.name) ?? -1
                            const p = visiblePhotos[i]
                            if (!p) return null
                            return (
                              <div
                                key={p.name}
                                ref={focused === i ? focusedTileRef : undefined}
                                className={`photo-tile photo-tile--justified${showNames ? ' photo-tile--named' : ''}${selected.has(p.name) ? ' photo-tile--selected' : ''}`}
                                style={{ width: tile.width, height: tile.height }}
                                title={p.name}
                                draggable={bucketAllowsMoves(bucket)}
                                onDragStart={(e) => onDragStart(e, p.name)}
                                onClick={(e) => onTileClick(i, e)}
                              >
                                <div className="photo-tile-media">
                                  <label className="photo-check" onClick={(e) => e.stopPropagation()}>
                                    <input
                                      type="checkbox"
                                      checked={selected.has(p.name)}
                                      onChange={() => toggleSelect(p.name)}
                                    />
                                  </label>
                                  <PreviewImg
                                    src={imageUrl(p.url, 'thumb')}
                                    alt={p.name}
                                    onLoad={(e) => noteThumbAspect(p.name, e.currentTarget)}
                                  />
                                  {bucket === 'posting' && <PostedTick filename={posting?.files.get(p.name)} />}
                                  {starred.has(p.name) && (
                                    <span className="photo-star-badge" title="Starred" aria-label="Starred">
                                      ★
                                    </span>
                                  )}
                                  {showNames && <span className="photo-tile-name">{p.name}</span>}
                                </div>
                              </div>
                            )
                          })}
                        </div>
                      ))}
                    </div>
                  </div>
                )}
              </section>
            ))}
          </div>
        )}
      </section>

      {detecting &&
        createPortal(
          <div className="detect-overlay" role="status" aria-live="polite">
            <div className="detect-card">
              <div className="detect-spinner" aria-hidden="true" />
              <h3 className="export-title">Detecting bursts</h3>
              <p className="muted">
                Reading capture times in {bucketLabel(bucket)}… this can take a while on large folders.
              </p>
            </div>
          </div>,
          document.body,
        )}

      {viewer &&
        createPortal(
          <div
            className="library-viewer"
            role="dialog"
            aria-modal="true"
            onClick={() => setViewer(null)}
          >
            <div className="library-viewer-inner" onClick={(e) => e.stopPropagation()}>
              <div className="library-viewer-stage">
                <button
                  type="button"
                  className="cull-nav cull-nav--prev"
                  disabled={!viewerCanPrev}
                  onClick={() => navigateViewer(-1)}
                  title="Previous (←)"
                  aria-label="Previous photo"
                >
                  ‹
                </button>
                <ZoomableImage
                  src={imageUrl(viewer.url, 'view')}
                  alt={viewer.name}
                  resetKey={viewer.name}
                />
                <button
                  type="button"
                  className="cull-nav cull-nav--next"
                  disabled={!viewerCanNext}
                  onClick={() => navigateViewer(1)}
                  title="Next (→)"
                  aria-label="Next photo"
                >
                  ›
                </button>
                <button
                  type="button"
                  className="icon-btn viewer-close-toggle"
                  onClick={() => setViewer(null)}
                  title="Close (Esc)"
                  aria-label="Close"
                >
                  ✕
                </button>
                {starred.has(viewer.name) && (
                  <span className="viewer-star-badge" title="Starred" aria-label="Starred">
                    ★
                  </span>
                )}
                {showExif && (
                  <div className="exif-overlay">
                    {exifLines(exif).length > 0 ? (
                      <ul>
                        {exifLines(exif).map((line) => (
                          <li key={line}>{line}</li>
                        ))}
                      </ul>
                    ) : (
                      <p className="exif-empty">No EXIF metadata</p>
                    )}
                  </div>
                )}
              </div>
              <p className="filename">
                {viewerBurst && viewerBurstIndex >= 0
                  ? `${bucketLabel(bucket)} — burst ${viewerBurstIndex + 1} / ${viewerBurst.photos.length}`
                  : `${bucketLabel(bucket)} — ${focused + 1} / ${visiblePhotos.length}`}
                {viewer.taken_at ? ` · ${viewer.taken_at}` : ''}
                {` · ${viewer.name}`}
                <span className="cull-nav-hint">
                  {bucketAllowsMoves(bucket)
                    ? ` · ← → browse · D S L T P${bucket !== 'root' ? ' U' : ''} decide`
                    : ' · ← → browse'}
                </span>
              </p>
              <div className="actions">
                {bucketAllowsMoves(bucket) && (
                  <>
                    {bucket !== 'disliked' && (
                      <button
                        type="button"
                        className="btn btn--dislike"
                        disabled={busy}
                        onClick={() => requestMove('disliked')}
                      >
                        Disliked <kbd>D</kbd>
                      </button>
                    )}
                    {bucket !== 'sharing' && (
                      <button
                        type="button"
                        className="btn btn--sharing"
                        disabled={busy}
                        onClick={() => requestMove('sharing')}
                      >
                        Sharing <kbd>S</kbd>
                      </button>
                    )}
                    {bucket !== 'liked' && (
                      <button
                        type="button"
                        className="btn btn--like"
                        disabled={busy}
                        onClick={() => requestMove('liked')}
                      >
                        Liked <kbd>L</kbd>
                      </button>
                    )}
                    {bucket !== 'shortlisted' && (
                      <button
                        type="button"
                        className="btn btn--shortlisted"
                        disabled={busy}
                        onClick={() => requestMove('shortlisted')}
                      >
                        Shortlisted <kbd>T</kbd>
                      </button>
                    )}
                    {bucket !== 'posting' && (
                      <button
                        type="button"
                        className="btn btn--posting"
                        disabled={busy}
                        onClick={() => requestMove('posting')}
                      >
                        Posting <kbd>P</kbd>
                      </button>
                    )}
                    {bucket !== 'root' && (
                      <button
                        type="button"
                        className="btn btn--neutral"
                        disabled={busy}
                        onClick={() => requestMove('root')}
                      >
                        Unclassified <kbd>U</kbd>
                      </button>
                    )}
                  </>
                )}
                <button
                  type="button"
                  className="btn btn--neutral"
                  disabled={busy}
                  onClick={() => void runUndo()}
                  title="Undo (⌫)"
                >
                  Undo <kbd>⌫</kbd>
                </button>
                <button
                  type="button"
                  className={`btn btn--neutral${starred.has(viewer.name) ? ' btn--star-on' : ''}`}
                  disabled={starBusy}
                  onClick={() => void toggleStar(viewer.name)}
                  title={starred.has(viewer.name) ? 'Unstar (*)' : 'Star (*)'}
                >
                  {starred.has(viewer.name) ? '★ Starred' : '☆ Starred'} <kbd>*</kbd>
                </button>
                <button
                  type="button"
                  className={`btn btn--neutral${showExif ? ' btn--exif-on' : ''}`}
                  onClick={() => setShowExif((p) => !p)}
                  title="EXIF (I)"
                >
                  EXIF <kbd>I</kbd>
                </button>
                <button
                  type="button"
                  className="btn btn--neutral"
                  onClick={revealInFinder}
                  title="Show in Finder (O)"
                >
                  Finder <kbd>O</kbd>
                </button>
              </div>
            </div>
          </div>,
          document.body,
        )}

      {confirm &&
        createPortal(
          <div
            className="confirm-modal"
            role="alertdialog"
            aria-modal="true"
            onClick={() => setConfirm(null)}
          >
            <div className="confirm-card" onClick={(e) => e.stopPropagation()}>
              <p>{`Move ${confirm.names.length} photos to ${bucketLabel(confirm.to)}?`}</p>
              <p className="muted">This will physically move the files.</p>
              <div className="actions">
                <button type="button" className="btn btn--neutral" onClick={() => setConfirm(null)}>
                  Cancel
                </button>
                <button
                  type="button"
                  className="btn btn--like"
                  onClick={() => void doMove(confirm.names, confirm.to)}
                >
                  {`Move ${confirm.names.length} Photos`}
                </button>
              </div>
            </div>
          </div>,
          document.body,
        )}

      {exportOpen &&
        createPortal(
          <div
            className="confirm-modal"
            role="dialog"
            aria-modal="true"
            onClick={() => {
              if (!exporting) {
                setExportOpen(false)
                setExportNames(null)
              }
            }}
          >
            <div className="confirm-card export-card" onClick={(e) => e.stopPropagation()}>
              <h3 className="export-title">
                Export {exportNames ? 'Selected' : bucketLabel(bucket)} Photos
              </h3>
              <p className="muted">
                Creates folders of {EXPORT_BATCH_SIZE} photos. Originals stay in{' '}
                {bucketLabel(bucket)}.
              </p>
              <fieldset className="export-mode" disabled={exporting}>
                <legend className="export-label">Quality</legend>
                <label className="export-mode-option">
                  <input
                    type="radio"
                    name="export-mode"
                    value="compressed"
                    checked={exportMode === 'compressed'}
                    onChange={() => setExportMode('compressed')}
                  />
                  <span>
                    Compress to ≤15MB
                    <span className="export-mode-hint">JPEG copies for sharing / upload limits</span>
                  </span>
                </label>
                <label className="export-mode-option">
                  <input
                    type="radio"
                    name="export-mode"
                    value="original"
                    checked={exportMode === 'original'}
                    onChange={() => setExportMode('original')}
                  />
                  <span>
                    Original quality
                    <span className="export-mode-hint">
                      Exact copies — same size, format, and quality
                    </span>
                  </span>
                </label>
              </fieldset>
              <label className="export-label" htmlFor="export-path">
                Destination folder
              </label>
              <input
                id="export-path"
                className="export-input"
                type="text"
                value={exportPath}
                disabled={exporting}
                placeholder={`~/Desktop/sorta-${exportNames ? 'selected' : bucket}-export`}
                onChange={(e) => setExportPath(e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === 'Escape' && !exporting) {
                    e.preventDefault()
                    e.stopPropagation()
                    setExportOpen(false)
                    setExportNames(null)
                    return
                  }
                  if (e.key === 'Enter' && !exporting) void runExportPhotos()
                }}
                autoFocus
              />
              <p className="muted export-meta">
                {exportPhotoCount} photos → {Math.ceil(exportPhotoCount / EXPORT_BATCH_SIZE) || 0}{' '}
                batches
                {exportMode === 'original' ? ' · originals' : ' · ≤15MB JPEGs'}
              </p>
              <div className="actions">
                <button
                  type="button"
                  className="btn btn--neutral"
                  disabled={exporting}
                  onClick={() => {
                    setExportOpen(false)
                    setExportNames(null)
                  }}
                >
                  Cancel
                </button>
                <button
                  type="button"
                  className="btn btn--like"
                  disabled={exporting || !exportPath.trim() || exportPhotoCount === 0}
                  onClick={() => void runExportPhotos()}
                >
                  {exporting
                    ? `Exporting ${exportPhotoCount}…`
                    : `Export ${exportPhotoCount}`}
                </button>
              </div>
            </div>
          </div>,
          document.body,
        )}

      {resetOpen &&
        createPortal(
          <div
            className="confirm-modal"
            role="alertdialog"
            aria-modal="true"
            onClick={() => {
              if (!busy) setResetOpen(false)
            }}
          >
            <div className="confirm-card export-card" onClick={(e) => e.stopPropagation()}>
              <h3 className="export-title">Reset All to Unclassified</h3>
              <p className="muted">
                Move every photo from Liked, Shortlisted, Posting, Sharing, and Disliked back to Unclassified.
                This can be undone with Undo.
              </p>
              <p className="muted export-meta">
                {(
                  counts.liked +
                  counts.shortlisted +
                  counts.posting +
                  counts.sharing +
                  counts.disliked
                ).toLocaleString()}{' '}
                classified photos
              </p>
              <div className="actions">
                <button
                  type="button"
                  className="btn btn--neutral"
                  disabled={busy}
                  onClick={() => setResetOpen(false)}
                >
                  Cancel
                </button>
                <button
                  type="button"
                  className="btn btn--dislike"
                  disabled={busy}
                  onClick={() => void runResetUnclassified()}
                >
                  {busy ? 'Moving…' : 'Reset All'}
                </button>
              </div>
            </div>
          </div>,
          document.body,
        )}
    </div>
  )
}
