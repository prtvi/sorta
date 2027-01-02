import { decisions, moveKeys, libraryBuckets } from './MoveButtons'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import {
  bucketLabel,
  cancelPreviewWarmup,
  classifyPhoto,
  chooseConfigFolder,
  fetchConfig,
  fetchDirectoryPreviewStatus,
  fetchExif,
  fetchFavorites,
  fetchPhotos,
  fetchSession,
  fetchStats,
  imageUrl,
  revealPhoto,
  saveSession,
  setPhotoStarred,
  startDirectoryPreviewWarmup,
  undoLast,
  undoWarning,
  type Bucket,
  type LibraryResponse,
  type MediaKind,
  type ExifMetadata,
  type Photo,
  type PhotoAction,
  type PreviewWarmupStatus,
  type Stats,
  type SessionState,
  type ConfigResponse,
  type ToastTone,
} from './api'
import CompareMode from './CompareMode'
import { formatDirSize } from './format'
import LibraryView from './LibraryView'
import {
  areDirectoryPreviewsReady,
  markDirectoryPreviewsReady,
} from './previewWarm'
import ThumbWarmupScreen from './ThumbWarmupScreen'
import ZoomableImage from './ZoomableImage'
import { useFullscreen } from './hooks/useFullscreen'
import { useKeyboard } from './hooks/useKeyboard'
import VideoPlayer, { type PlayerHandle } from './VideoPlayer'
import { canGenerateProxy, preparePosters, warmVideoThumbnails, type Clip } from './video'
import './App.css'

type AnimDirection = 'left' | 'right' | 'down' | 'up' | null
type AppStatus = 'loading' | 'ready' | 'error' | 'empty' | 'done'
type TopMode = 'cull' | 'library'

const emptyStats: Stats = {
  total: 0,
  remaining: 0,
  root: 0,
  liked: 0,
  shortlisted: 0,
  posting: 0,
  disliked: 0,
  posted: 0,
  sharing: 0,
  root_dir_size_bytes: 0,
}

function preloadImage(url: string) {
  const img = new Image()
  img.src = imageUrl(url, 'view')
}

function exifLines(meta: ExifMetadata | null): string[] {
  if (!meta) return []
  return [meta.camera, meta.lens, meta.focal_length, meta.aperture, meta.shutter, meta.iso, meta.taken_at].filter(
    (v): v is string => Boolean(v && v.trim()),
  )
}

function clampIndex(i: number, len: number) {
  if (len <= 0) return 0
  return Math.max(0, Math.min(i, len - 1))
}

type View = { kind: MediaKind; session: SessionState }
export default function App() {
  const screen = useFullscreen()
  const [view, setView] = useState<View>()
  const [config, setConfig] = useState<ConfigResponse>()
  const [error, setError] = useState('')
  useEffect(() => {
    let disposed = false
    void (async () => {
      const cfg = await fetchConfig()
      if (disposed) return
      const session: SessionState = cfg.configured
        ? await fetchSession('photo', true)
        : { mode: 'cull', lastPhoto: '', lastBucket: 'root' }
      if (disposed) return
      setConfig(cfg)
      setView({ kind: session.lastKind ?? 'photo', session })
    })().catch(e => { if (!disposed) setError(String(e)) })
    return () => { disposed = true }
  }, [])
  if (error) return <main className="state">{error} <button onClick={() => window.location.reload()}>Retry</button></main>
  if (!config || !view) return <main className="stage">Opening Sorta…</main>
  return <Workspace key={view.kind} config={config} screen={screen} view={view} onSwitch={setView} />
}

function Workspace({ config, screen, view, onSwitch }: {
  config: ConfigResponse
  screen: ReturnType<typeof useFullscreen>
  view: View
  onSwitch: (view: View) => void
}) {
  const { kind, session } = view
  const video = kind === 'video'
  const [proxyAvailable, setProxyAvailable] = useState(false)
  useEffect(() => {
    setProxyAvailable(false)
    if (!video) return
    const controller = new AbortController()
    void canGenerateProxy(controller.signal).then(available => {
      if (!controller.signal.aborted) setProxyAvailable(available)
    }).catch(() => { /* Keep proxy controls hidden if detection fails. */ })
    return () => controller.abort()
  }, [video])
  const noun = video ? 'video' : 'photo'
  const player = useRef<PlayerHandle>(null)
  const loading = useRef(0)
  const [playerAttempt, setPlayerAttempt] = useState(0)
  const [switching, setSwitching] = useState(false)
  const [retryMove, setRetryMove] = useState<PhotoAction | null>(null)
  const [topMode, setTopMode] = useState<TopMode>('cull')
  const [subMode, setSubMode] = useState<'browse' | 'compare'>('browse')
  const [photos, setPhotos] = useState<Photo[]>([])
  const [currentIndex, setCurrentIndex] = useState(0)
  const [stats, setStats] = useState<Stats>(emptyStats)
  const [status, setStatus] = useState<AppStatus>('loading')
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [anim, setAnim] = useState<AnimDirection>(null)
  const [toast, setToast] = useState<{ message: string; tone: ToastTone } | null>(null)
  const { fullscreen, escHolding, toggleFullscreen } = screen
  const [showExif, setShowExif] = useState(false)
  const [exif, setExif] = useState<ExifMetadata | null>(null)
  const [starred, setStarred] = useState<Set<string>>(() => new Set())
  const [starBusy, setStarBusy] = useState(false)
  const [comparePhotos, setComparePhotos] = useState<Photo[]>([])
  const [compareBucket, setCompareBucket] = useState<Bucket>('liked')
  const [libBucket, setLibBucket] = useState<Bucket>('liked')
  const bucket = 'root'
  const [libPhoto, setLibPhoto] = useState<string | undefined>()
  /** Bumps when Cull explicitly opens a library bucket so a kept-alive Library jumps. */
  const [libraryJumpToken, setLibraryJumpToken] = useState(0)
  const [libraryMounted, setLibraryMounted] = useState(false)
  const [libraryEpoch, setLibraryEpoch] = useState(0)
  /** Buckets whose Library cache must drop; `'all'` on undo / unknown scope. */
  const [libraryTouch, setLibraryTouch] = useState<Bucket[] | 'all'>('all')

  const bumpLibrary = useCallback((buckets: Bucket[] | 'all') => {
    setLibraryTouch(buckets)
    setLibraryEpoch((n) => n + 1)
  }, [])
  // Scope cached buckets to this shoot and media kind across Library remounts.
  const libraryScope = `${config?.directoryId}:${kind}`
  const libraryCache = useMemo(() => new Map<Bucket, LibraryResponse>(), [libraryScope])
  const needsPath = config?.configured === false
  const [pathBusy, setPathBusy] = useState(false)
  const [pathError, setPathError] = useState<string | null>(null)
  const [dirWarmStatus, setDirWarmStatus] = useState<PreviewWarmupStatus | null>(null)
  const [dirWarmScanning, setDirWarmScanning] = useState(false)
  const [dirWarmGate, setDirWarmGate] = useState(false)

  const busyRef = useRef(false)
  const photosRef = useRef(photos)
  const indexRef = useRef(currentIndex)
  const toastTimer = useRef<number | null>(null)
  const dirWarmGen = useRef(0)
  const videoWarmup = useRef<AbortController | null>(null)
  photosRef.current = photos
  indexRef.current = currentIndex

  const showToast = useCallback((message: string, tone: ToastTone = 'neutral') => {
    if (toastTimer.current != null) window.clearTimeout(toastTimer.current)
    setToast({ message, tone })
    toastTimer.current = window.setTimeout(() => {
      setToast(null)
      toastTimer.current = null
    }, 2800)
  }, [])

  const sessionSaveTimer = useRef<number | null>(null)
  const pendingSession = useRef<SessionState | null>(null)
  const sessionWrite = useRef(Promise.resolve())
  const flushSession = useCallback(() => {
    if (sessionSaveTimer.current != null) window.clearTimeout(sessionSaveTimer.current)
    sessionSaveTimer.current = null
    const state = pendingSession.current
    pendingSession.current = null
    if (state) {
      sessionWrite.current = sessionWrite.current
        .then(() => saveSession(state, kind))
        .then(() => undefined, () => undefined)
    }
    return sessionWrite.current
  }, [kind])

  const persistSession = useCallback((mode: string, photo: string, bucket: string) => {
    pendingSession.current = { mode, lastPhoto: photo, lastBucket: bucket }
    if (sessionSaveTimer.current != null) window.clearTimeout(sessionSaveTimer.current)
    sessionSaveTimer.current = window.setTimeout(flushSession, 750)
  }, [flushSession])

  useEffect(() => {
    const save = () => { void flushSession() }
    window.addEventListener('pagehide', save)
    return () => {
      window.removeEventListener('pagehide', save)
      if (sessionSaveTimer.current != null) window.clearTimeout(sessionSaveTimer.current)
      if (toastTimer.current != null) window.clearTimeout(toastTimer.current)
      loading.current++
      dirWarmGen.current++
    }
  }, [flushSession])

  async function switchKind(target: MediaKind) {
    if (target === kind || busyRef.current || switching) return
    setSwitching(true)
    player.current?.stop()
    try {
      await flushSession()
      const next = await fetchSession(target)
      await saveSession(next, target, true)
      onSwitch({ kind: target, session: next })
    } catch {
      setPlayerAttempt(n => n + 1)
      setSwitching(false)
      showToast('Could not switch media. Try again.', 'error')
    }
  }

  const refreshStats = useCallback(async () => {
    try {
      const s = await fetchStats(kind)
      setStats(s.filesystem)
    } catch {
      /* ignore */
    }
  }, [kind])

  const skipDirectoryWarmup = useCallback(() => {
    if (videoWarmup.current) {
      videoWarmup.current.abort()
      return
    }
    // Cancel server work and let boot continue — do NOT mark the directory
    // durably ready; next reload will resume remaining converts.
    dirWarmGen.current += 1
    setDirWarmGate(false)
    setDirWarmScanning(false)
    void cancelPreviewWarmup().catch(() => {})
  }, [])

  /** First-load only: generate thumb + view for every photo in the directory. */
  const ensureDirectoryPreviews = useCallback(async () => {
    if (areDirectoryPreviewsReady()) {
      setDirWarmGate(false)
      setDirWarmScanning(false)
      return true
    }
    const gen = ++dirWarmGen.current
    setDirWarmScanning(true)
    setDirWarmGate(false)
    setDirWarmStatus(null)
    try {
      let status = await startDirectoryPreviewWarmup()
      if (gen !== dirWarmGen.current) return true // skipped — proceed without durable ready
      setDirWarmStatus(status)
      setDirWarmScanning(false)
      if (!status.running && status.pending <= 0 && status.failed <= 0) {
        markDirectoryPreviewsReady()
        setDirWarmGate(false)
        return true
      }
      if (!status.running && status.pending <= 0 && status.failed > 0) {
        // Partial failure: browse now; next boot retries failed files.
        setDirWarmGate(false)
        return true
      }
      setDirWarmGate(true)
      while (gen === dirWarmGen.current) {
        await new Promise((r) => window.setTimeout(r, 250))
        status = await fetchDirectoryPreviewStatus()
        if (gen !== dirWarmGen.current) return true // skipped
        setDirWarmStatus(status)
        if (!status.running && status.pending <= 0 && status.failed <= 0) {
          markDirectoryPreviewsReady()
          setDirWarmGate(false)
          return true
        }
        if (!status.running && status.pending <= 0) {
          // Finished with failures — allow browse; do not mark durable ready.
          setDirWarmGate(false)
          return true
        }
      }
      return true
    } catch {
      if (gen !== dirWarmGen.current) return true
      setDirWarmScanning(false)
      setDirWarmGate(false)
      // Allow browsing; do not mark ready so reload retries.
      return true
    }
  }, [])

  const loadCull = useCallback(async (resumePhoto?: string) => {
    const generation = ++loading.current
    setError(null)
    setRetryMove(null)
    if (video || photosRef.current.length === 0) setStatus('loading')
    try {
      const data = await fetchPhotos(kind)
      if (generation !== loading.current) return
      setPhotos(data.photos)
      if (data.stats) setStats(data.stats)
      const idx = Math.max(0, data.photos.findIndex(p => p.name === resumePhoto))
      setCurrentIndex(idx)
      if (data.photos.length === 0) {
        setStatus(data.stats.total ? 'done' : 'empty')
      } else setStatus('ready')
      if (video && !data.photos.length) persistSession('cull', '', 'root')
      void fetchFavorites(kind)
        .then(fav => { if (generation === loading.current) setStarred(new Set(fav.names ?? [])) })
        .catch(() => {})
    } catch (e) {
      if (generation !== loading.current) return
      setStatus('error')
      setError(e instanceof Error ? e.message : 'Could not load media.')
    }
  }, [persistSession, kind, video])

  useEffect(() => {
    let disposed = false
    async function boot() {
      const resumeMode = session.mode === 'library' ? 'library' : 'cull'
      const saved = session.lastBucket as Bucket
      const from = resumeMode === 'library' ? (libraryBuckets.includes(saved) ? saved : 'liked') : 'root'
      if (video) {
        const controller = new AbortController()
        videoWarmup.current = controller
        setDirWarmScanning(true)
        // Avoid flashing the progress screen when the disk cache is complete.
        const timer = window.setTimeout(() => setDirWarmGate(true), 180)
        try {
          await warmVideoThumbnails(controller.signal, progress => {
            setDirWarmStatus(progress)
            setDirWarmScanning(false)
            setDirWarmGate(true)
          })
        } catch {
          // A skipped or unavailable warmup must never block original playback.
        } finally {
          clearTimeout(timer)
          controller.abort()
          if (!disposed) {
            videoWarmup.current = null
            setDirWarmGate(false)
            setDirWarmScanning(false)
          }
        }
      } else await ensureDirectoryPreviews()
      if (disposed) return
      setTopMode(resumeMode)
      setLibBucket(from)
      setLibPhoto(session.lastPhoto || undefined)
      if (resumeMode === 'library') {
        setLibraryMounted(true)
        setStatus('ready')
      } else await loadCull(session.lastPhoto)
    }
    if (config.configured) queueMicrotask(() => { if (!disposed) void boot() })

    // Recheck background tabs, including pages restored from browser history.
    const checkFolder = () => { void fetchConfig().catch(() => {}) }
    window.addEventListener('focus', checkFolder)
    window.addEventListener('pageshow', checkFolder)
    return () => {
      disposed = true
      videoWarmup.current?.abort()
      window.removeEventListener('focus', checkFolder)
      window.removeEventListener('pageshow', checkFolder)
    }
  }, [config, session, video, ensureDirectoryPreviews, loadCull])

  const chooseFolder = useCallback(async () => {
    if (pathBusy || !config) return
    setPathBusy(true)
    setPathError(null)
    try {
      await flushSession()
      const cfg = await chooseConfigFolder()
      if (!cfg.cancelled && cfg.configured && cfg.directoryId !== config.directoryId) {
        window.location.reload()
        return
      }
    } catch (e) {
      const message = e instanceof Error ? e.message : 'Could not open that folder'
      if (config.configured) showToast(message, 'error')
      else setPathError(message)
    }
    setPathBusy(false)
  }, [pathBusy, config, flushSession, showToast])

  const current = photos[currentIndex]

  useEffect(() => {
    if (topMode !== 'cull' || !current || status !== 'ready') return
    persistSession(topMode, current.name, bucket)
  }, [topMode, current, persistSession, status, video, bucket])

  // Reset EXIF when the cull photo changes — load only on demand.
  useEffect(() => {
    setShowExif(false)
    setExif(null)
    setRetryMove(null)
  }, [current?.name, bucket])

  useEffect(() => {
    if (topMode !== 'cull') return
    if (video) {
      if (status !== 'ready') return
      const ac = new AbortController()
      const upcoming = photos.slice(currentIndex + 1, currentIndex + 3).filter(p => p.revision) as Clip[]
      void preparePosters(bucket, upcoming, 'next', ac.signal, () => {}).catch(() => {})
      return () => ac.abort()
    }
    const next = photos[currentIndex + 1]
    const prev = photos[currentIndex - 1]
    if (next) preloadImage(next.url)
    if (prev) preloadImage(prev.url)
  }, [topMode, photos, currentIndex, video, bucket, status])

  useEffect(() => {
    if (video || topMode !== 'cull' || !showExif || !current || status !== 'ready') {
      if (!showExif) setExif(null)
      return
    }
    let cancelled = false
    void fetchExif(current.name)
      .then((meta) => {
        if (!cancelled) setExif(meta)
      })
      .catch(() => {
        if (!cancelled) setExif(null)
      })
    return () => {
      cancelled = true
    }
  }, [video, topMode, current, showExif, status])

  const navigateCull = useCallback(
    (delta: number) => {
      if (topMode !== 'cull' || status !== 'ready' || busyRef.current) return
      const list = photosRef.current
      if (list.length === 0) return
      const next = clampIndex(indexRef.current + delta, list.length)
      if (next === indexRef.current) return
      setCurrentIndex(next)
    },
    [topMode, status, video],
  )

  const runAction = useCallback(
    async (action: PhotoAction) => {
      if (busyRef.current || switching || status !== 'ready' || topMode !== 'cull') return
      if (video && starBusy) return
      const list = photosRef.current
      const idx = indexRef.current
      const photo = list[idx]
      if (!photo) return

      busyRef.current = true
      setBusy(true)
      setRetryMove(null)
      player.current?.stop()
      if (!video) setAnim(action === 'liked' ? 'right' : action === 'disliked' ? 'left'
        : action === 'shortlisted' || action === 'posting' ? 'up' : 'down')
      try {
        const res = await classifyPhoto(photo.name, action, undefined, kind, photo.revision)
        if (!video) await new Promise(r => setTimeout(r, 220))
        if (res.stats) setStats(res.stats)
        else void refreshStats()
        bumpLibrary([bucket, action])
        const next = list.filter(p => p.name !== photo.name)
        const at = clampIndex(idx, next.length)
        setPhotos(next)
        setCurrentIndex(at)
        if (!next.length) setStatus('done')
        if (video && !next.length) persistSession(topMode, '', bucket)
      } catch (e) {
        if (video) {
          setPlayerAttempt(n => n + 1)
          setRetryMove(action)
        }
        showToast(e instanceof Error ? e.message : 'Could not move file.', 'error')
      } finally {
        setAnim(null)
        busyRef.current = false
        setBusy(false)
      }
    },
    [topMode, showToast, refreshStats, bumpLibrary, kind, video, switching, status, starBusy, bucket, persistSession],
  )

  const toggleStar = useCallback(
    async (name: string) => {
      if (!name || starBusy) return
      const next = !starred.has(name)
      setStarBusy(true)
      setStarred((prev) => {
        const n = new Set(prev)
        if (next) n.add(name)
        else n.delete(name)
        return n
      })
      try {
        await setPhotoStarred(name, next, kind)
      } catch (e) {
        setStarred((prev) => {
          const n = new Set(prev)
          if (next) n.delete(name)
          else n.add(name)
          return n
        })
        showToast(e instanceof Error ? e.message : 'Could not update favourite', 'error')
      } finally {
        setStarBusy(false)
      }
    },
    [starred, starBusy, showToast, kind],
  )

  const revealInFinder = useCallback(() => {
    const photo = photosRef.current[indexRef.current]
    if (!photo) return
    void revealPhoto(photo.name, bucket, kind)
      .then(() => showToast('Shown in Finder', 'neutral'))
      .catch((err: unknown) =>
        showToast(err instanceof Error ? err.message : 'Could not show in Finder', 'error'),
      )
  }, [showToast, bucket, kind])

  const runUndo = useCallback(async () => {
    if (busyRef.current) return
    busyRef.current = true
    setBusy(true)
    const previous = photosRef.current[indexRef.current]?.name
    if (video) player.current?.stop()
    try {
      const res = await undoLast(kind)
      const warning = undoWarning(res)
      if (!res.success && !warning) {
        showToast('Nothing to undo', 'neutral')
        return
      }

      if (res.stats) setStats(res.stats)
      else void refreshStats()
      bumpLibrary('all')

      if (warning) {
        await loadCull(res.photos?.find(p => p.bucket === bucket)?.name ?? previous)
        showToast(warning, 'error')
        return
      }
      if (video) {
        const restored = res.photos?.find(p => p.bucket === bucket)
        // An undo from the destination bucket can remove its current clip.
        await loadCull(restored?.name ?? previous)
        if (!restored) showToast('Undone')
      } else if (topMode === 'cull') {
        // Restore into the queue immediately — avoid full rescan/EXIF (slow).
        const restored = (res.photos ?? [])
          .filter((p) => p.bucket === 'root')
          .map((p) => ({
            name: p.name,
            // Cache-bust so the browser refetches after the file returns to root.
            url: `${imageUrl(p.url, 'view')}&u=${Date.now()}`,
          }))

        if (restored.length > 0) {
          const idx = indexRef.current
          setPhotos((prev) => {
            const names = new Set(restored.map((p) => p.name))
            const without = prev.filter((p) => !names.has(p.name))
            const at = Math.min(idx, without.length)
            return [...without.slice(0, at), ...restored, ...without.slice(at)]
          })
          setCurrentIndex(idx)
          setStatus('ready')
          restored.forEach((p) => preloadImage(p.url))
        }
        const generation = loading.current
        void fetchFavorites(kind).then(fav => {
          if (generation === loading.current) setStarred(new Set(fav.names))
        }).catch(() => {})
      } else {
        showToast(res.count && res.count > 1 ? `Undid ${res.count}` : 'Undone', 'neutral')
      }
    } catch (e) {
      showToast(e instanceof Error ? e.message : 'Undo failed', 'error')
    } finally {
      if (video) setPlayerAttempt(n => n + 1)
      busyRef.current = false
      setBusy(false)
    }
  }, [topMode, showToast, refreshStats, bumpLibrary, video, kind, bucket, loadCull])

  useKeyboard(
    (e) => {
      if (topMode !== 'cull' || subMode !== 'browse' || switching || pathBusy || needsPath) return
      if (video) {
        if (busyRef.current || starBusy || e.defaultPrevented || document.querySelector('[role="dialog"]')) return
        if (e.altKey || ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() !== 'z')) return
        if (e.repeat && !['ArrowLeft', 'ArrowRight'].includes(e.key)) {
          e.preventDefault()
          return
        }
        if (e.target instanceof HTMLElement && e.target.closest('button') && e.key === ' ') return
        if (status === 'ready' && player.current?.shortcut(e.key.toLowerCase(), e.shiftKey)) {
          e.preventDefault()
          return
        }
      }

      if (e.key === 'i' || e.key === 'I') {
        if (status !== 'ready') return
        e.preventDefault()
        setShowExif((p) => !p)
        return
      }
      if (e.key === 'o' || e.key === 'O') {
        if (status !== 'ready') return
        e.preventDefault()
        revealInFinder()
        return
      }
      if (e.key === '*') {
        if (status !== 'ready') return
        e.preventDefault()
        const photo = photosRef.current[indexRef.current]
        if (photo) void toggleStar(photo.name)
        return
      }
      if (e.key === 'f' || e.key === 'F') {
        e.preventDefault()
        toggleFullscreen()
        return
      }
      if (e.key === 'Backspace' || ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'z')) {
        e.preventDefault()
        void runUndo()
        return
      }
      if (status !== 'ready') return
      if (e.key === 'ArrowRight') {
        e.preventDefault()
        navigateCull(1)
        return
      }
      if (e.key === 'ArrowLeft') {
        e.preventDefault()
        navigateCull(-1)
        return
      }
      if (e.key === 'l' || e.key === 'L') {
        e.preventDefault()
        void runAction('liked')
      } else if (e.key === 't' || e.key === 'T') {
        e.preventDefault()
        void runAction('shortlisted')
      } else if (e.key === 'p' || e.key === 'P') {
        e.preventDefault()
        void runAction('posting')
      } else if (e.key === 'd' || e.key === 'D') {
        e.preventDefault()
        void runAction('disliked')
      } else if (e.key === 's' || e.key === 'S') {
        e.preventDefault()
        void runAction('sharing')
      }
    },
    [video, switching, starBusy, pathBusy, needsPath, topMode, subMode, status, runAction, runUndo, toggleFullscreen, navigateCull, revealInFinder, toggleStar],
  )

  const processed = stats.total - stats.remaining
  const lines = exifLines(exif)

  const switchToCull = () => {
    if (video && topMode === 'cull') return
    setTopMode('cull')
    setSubMode('browse')
    void loadCull()
  }

  const switchToLibrary = (bucket?: Bucket) => {
    if (bucket) {
      setLibBucket(bucket)
      setLibPhoto(undefined)
      setLibraryJumpToken((n) => n + 1)
    }
    loading.current++
    setLibraryMounted(true)
    setTopMode('library')
    setSubMode('browse')
    setStatus('ready')
  }

  const root = config?.root ?? ''
  const folderName = root.split(root.startsWith('/') ? '/' : '\\').pop() || root

  const cullSections = decisions.map(({ bucket, key, style }) => ({
    bucket, key, style, label: bucketLabel(bucket), count: stats[bucket],
  }))
  const locked = busy || switching || pathBusy || (video && starBusy)


  return (
    <div className={`app${fullscreen ? ' app--fullscreen' : ''}`}>
      <header className="header">
        <h1 className="brand">Sorta</h1>
        <nav className="top-nav">
          <button
            type="button"
            className={`nav-btn${topMode === 'cull' ? ' nav-btn--active' : ''}`}
            disabled={locked || needsPath || (video && (dirWarmGate || status === 'loading'))}
            onClick={switchToCull}
          >
            Cull
          </button>
          <button
            type="button"
            className={`nav-btn${topMode === 'library' ? ' nav-btn--active' : ''}`}
            disabled={locked || needsPath || (video && (dirWarmGate || status === 'loading'))}
            onClick={() => switchToLibrary()}
          >
            Library
          </button>
        </nav>
        <div className="header-right">
          {topMode === 'cull' && (status === 'ready' || status === 'done') && (
            <div className="progress" title={`Total folder size including other media · ${noun} progress`}>
              {formatDirSize(stats.root_dir_size_bytes ?? 0)}
              <span className="progress-sep">·</span>
              {processed} / {stats.total}
            </div>
          )}
          {root && <div className="media-switch" role="group" aria-label="Media type">
            {(['photo', 'video'] as const).map(target =>
              <button key={target} aria-pressed={kind === target} disabled={locked || starBusy}
                onClick={() => void switchKind(target)}>{target === 'photo' ? 'Photos' : 'Videos'}</button>)}
          </div>}
          {root && (
            <button
              type="button"
              className="folder-switch"
              title={root}
              aria-label={`Change folder, currently ${root}`}
              disabled={locked || starBusy}
              onClick={() => void chooseFolder()}
            >
              <svg width="16" height="16" viewBox="0 0 24 24" aria-hidden="true">
                <path d="M3 6a2 2 0 0 1 2-2h5l3 3h6a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z" />
              </svg>
              <span className="folder-name">{folderName}</span>
              <svg width="12" height="12" viewBox="0 0 12 12" aria-hidden="true">
                <path d="m2 4 4 4 4-4" />
              </svg>
            </button>
          )}
          <button
            type="button"
            className="icon-btn"
            onClick={toggleFullscreen}
            title={fullscreen ? 'Hold Esc to exit fullscreen' : 'Fullscreen (F)'}
          >
            {fullscreen ? '⤢' : '⛶'}
          </button>
        </div>
      </header>
      {fullscreen && (
        <div className={`fs-esc-hint${escHolding ? ' fs-esc-hint--holding' : ''}`} aria-live="polite">
          {escHolding ? 'Keep holding Esc…' : 'Hold Esc to exit fullscreen'}
        </div>
      )}

      {libraryMounted && !dirWarmGate && (
        <div
          className="view-pane"
          key="library-browse"
          hidden={!(topMode === 'library' && subMode === 'browse')}
        >
          <LibraryView
            key={libraryScope}
            libraryCache={libraryCache} proxyAvailable={proxyAvailable}
            kind={kind}
            active={topMode === 'library' && subMode === 'browse'}
            libraryEpoch={libraryEpoch}
            libraryTouch={libraryTouch}
            jumpToken={libraryJumpToken}
            initialBucket={libBucket}
            initialPhoto={libPhoto}
            fullscreen={fullscreen}
            onToggleFullscreen={toggleFullscreen}
            onToast={showToast}
            onStats={(fs) => {
              setStats(fs)
            }}
            onSession={(b, photo) => {
              setLibBucket(b)
              setLibPhoto(photo)
              void persistSession('library', photo, b)
            }}
            onOpenCompare={(ps, b) => {
              setComparePhotos(ps)
              setCompareBucket(b)
              setSubMode('compare')
            }}
          />
        </div>
      )}

      {topMode === 'library' && subMode === 'compare' && (
        <div className="view-pane" key="library-compare">
          <CompareMode
            photos={comparePhotos}
            bucket={compareBucket}
            onExit={() => setSubMode('browse')}
            onToast={showToast}
            onMoved={(from, to) => {
              bumpLibrary([from, to])
              void refreshStats()
            }}
          />
        </div>
      )}

      {dirWarmGate && (
        <div className="view-pane view-pane--warmup">
          <main className="stage stage--warming">
            <ThumbWarmupScreen
              mode={video ? 'video' : 'cull'}
              status={dirWarmStatus}
              scanning={dirWarmScanning || !dirWarmStatus}
              onSkip={video || (dirWarmStatus && dirWarmStatus.pending > 0) ? skipDirectoryWarmup : undefined}
            />
          </main>
        </div>
      )}

      {topMode === 'cull' && !dirWarmGate && (
        <div className={`view-pane${video ? ' view-pane--video' : ''}`} key="cull">
          <main className="stage">
            {status === 'loading' && <p className="state">Loading {noun}s…</p>}
            {status === 'error' && (
              <div className="state">
                <p>Could not load {noun}s.</p>
                {error ? <p className="muted">{error}</p> : null}
                <button type="button" className="btn btn--neutral" onClick={() => void loadCull()}>
                  Retry
                </button>
              </div>
            )}
            {status === 'empty' && (
              <div className="state">
                <p>No {noun}s found in this directory.</p>
                <p className="muted">{video ? 'MP4, MOV, M4V, MKV, AVI, WebM, MTS, M2TS, MXF' : 'Supported: .jpg, .jpeg, .png, .webp, .heic, .heif'}</p>
              </div>
            )}
            {status === 'done' && (
              <div className="state state--done">
                <p className="done-title">All {noun}s have been classified.</p>
                <p className="muted done-subtitle">
                  {cullSections.reduce((n, s) => n + s.count, 0).toLocaleString()} {noun}s across all sections
                </p>
                <ul className="done-stats">
                  {cullSections.map((s) => (
                    <li key={s.bucket}>
                      <button
                        type="button"
                        className={`done-stat done-stat--${s.bucket}`}
                        onClick={() => switchToLibrary(s.bucket)}
                        title={`Open ${s.label} in Library`}
                      >
                        <span className="done-stat-label">{s.label}</span>
                        <span className="done-stat-count">{s.count}</span>
                      </button>
                    </li>
                  ))}
                </ul>
                <button type="button" className="btn btn--neutral" onClick={() => switchToLibrary()}>
                  Open Library
                </button>
              </div>
            )}
            {status === 'ready' && current && (
              <>
                <div className={`viewer${anim ? ` viewer--fly-${anim}` : ''}`}>
                  <button
                    type="button"
                    className="cull-nav cull-nav--prev"
                    disabled={locked || currentIndex <= 0}
                    onClick={() => navigateCull(-1)}
                    title="Previous (←)"
                    aria-label={`Previous ${noun}`}
                  >
                    ‹
                  </button>
                  {video ? current.revision ? (
                    <VideoPlayer ref={player} key={`${bucket}/${current.name}/${playerAttempt}`}
                      proxyAvailable={proxyAvailable} clip={current as Clip} bucket={bucket} info={showExif} />
                  ) : <p>Clip unavailable</p> : <ZoomableImage
                    key={current.name}
                    src={imageUrl(current.url, 'view')}
                    alt={current.name}
                    imgClassName="viewer-img"
                    resetKey={current.name}
                  />}
                  <button
                    type="button"
                    className="cull-nav cull-nav--next"
                    disabled={locked || currentIndex >= photos.length - 1}
                    onClick={() => navigateCull(1)}
                    title="Next (→)"
                    aria-label={`Next ${noun}`}
                  >
                    ›
                  </button>
                  {starred.has(current.name) && (
                    <span className="viewer-star-badge" title="Starred" aria-label="Starred">
                      ★
                    </span>
                  )}
                  {!video && showExif && (
                    <div className="exif-overlay">
                      {lines.length > 0 ? (
                        <ul>
                          {lines.map((line) => (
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
                  {bucketLabel(bucket)} — {currentIndex + 1} / {photos.length}
                  {current.taken_at ? ` · ${current.taken_at}` : ''}
                  {` · ${current.name}`}
                  <span className="cull-nav-hint"> · ← → browse · {moveKeys(bucket)} decide</span>
                </p>
              </>
            )}
          </main>

          {retryMove && <button className="btn btn--neutral" disabled={locked} onClick={() => void runAction(retryMove)}>
            Retry move to {bucketLabel(retryMove)}
          </button>}
          {(status === 'ready' || status === 'done') && (
            <footer className="footer">
              <div className="footer-bar">
                {status === 'ready' && (
                  <div className="actions">
                    {cullSections.map(({ bucket, key, style, label, count }) => (
                      <button
                        key={bucket}
                        type="button"
                        className={`btn btn--${style} btn--with-count`}
                        disabled={locked}
                        onClick={e => { if (!video || e.detail < 2) void runAction(bucket) }}
                      >
                        <span className="btn-main">{label} <kbd>{key}</kbd></span>
                        <span className={`btn-count${count === 0 ? ' btn-count--zero' : ''}`}>{count}</span>
                      </button>
                    ))}
                    <button type="button" className="btn btn--neutral" disabled={locked} onClick={() => void runUndo()}>
                      Undo <kbd>⌫</kbd>
                    </button>
                    <button
                      type="button"
                      className={`btn btn--neutral${current && starred.has(current.name) ? ' btn--star-on' : ''}`}
                      disabled={locked || starBusy || !current}
                      onClick={() => current && void toggleStar(current.name)}
                      title={current && starred.has(current.name) ? 'Unstar (*)' : 'Star (*)'}
                    >
                      {current && starred.has(current.name) ? '★ Starred' : '☆ Starred'} <kbd>*</kbd>
                    </button>
                    <button
                      type="button"
                      className={`btn btn--neutral${showExif ? ' btn--exif-on' : ''}`}
                      disabled={!current}
                      onClick={() => setShowExif((p) => !p)}
                      title={video ? 'Video details (I)' : 'EXIF (I)'}
                    >
                      {video ? 'Info' : 'EXIF'} <kbd>I</kbd>
                    </button>
                    <button
                      type="button"
                      className="btn btn--neutral"
                      disabled={!current}
                      onClick={revealInFinder}
                      title="Show in Finder (O)"
                    >
                      Finder <kbd>O</kbd>
                    </button>
                  </div>
                )}
                {status === 'done' && (
                  <div className="actions">
                    <button type="button" className="btn btn--neutral" disabled={locked} onClick={() => void runUndo()}>
                      Undo <kbd>⌫</kbd>
                    </button>
                  </div>
                )}
              </div>
            </footer>
          )}
        </div>
      )}

      {toast && (
        <div className={`toast toast--${toast.tone}`} role="status">
          {toast.message}
        </div>
      )}

      {needsPath &&
        createPortal(
          <div className="confirm-modal" role="dialog" aria-modal="true" aria-labelledby="path-dialog-title">
            <div className="confirm-card export-card" onClick={(e) => e.stopPropagation()}>
              <h3 id="path-dialog-title" className="export-title">
                Choose a folder
              </h3>
              <p className="muted">
                Pick the folder you want to cull. Sorta will create liked/, shortlisted/, posting/, sharing/,
                disliked/, and posted/ inside it.
              </p>
              {pathError ? <p className="path-dialog-error">{pathError}</p> : null}
              <div className="actions">
                <button
                  type="button"
                  className="btn btn--like"
                  disabled={pathBusy}
                  autoFocus
                  onClick={() => void chooseFolder()}
                >
                  {pathBusy ? 'Waiting for folder…' : 'Choose folder…'}
                </button>
              </div>
            </div>
          </div>,
          document.body,
        )}
    </div>
  )
}
