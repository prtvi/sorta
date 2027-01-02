import { useCallback, useEffect, useLayoutEffect, useRef, useState, type RefObject } from 'react'
import { directoryMediaUrl, type Bucket, type Photo } from './api'
import { requestFrame, type Frame } from './browserPoster'
import { cacheFrame, posterUrl, preparePosters, type Clip, type VideoStatus } from './video'

type Hit = { bucket: Bucket; photo: Photo }

// Revision keys separate same-named files in different buckets and survive a move.
export function useVideoPosters(active: boolean, bucket: Bucket, photos: Photo[], hits: Hit[] | null,
  scroll: RefObject<HTMLDivElement | null>, root: RefObject<HTMLElement | null>, background: boolean) {
  const [statuses, setStatuses] = useState<Map<string, VideoStatus>>(() => new Map())
  const anchor = useRef<{ revision: string; offset: number } | null>(null)
  useLayoutEffect(() => {
    const saved = anchor.current
    anchor.current = null
    if (!saved || !scroll.current) return
    const tile = scroll.current.querySelector<HTMLElement>(`[data-revision="${saved.revision}"]`)
    if (tile) scroll.current.scrollTop += tile.getBoundingClientRect().top - saved.offset
  }, [statuses, scroll])

  useEffect(() => {
    if (!active) return
    const controller = new AbortController()
    const groups = new Map<Bucket, Clip[]>()
    const add = (b: Bucket, photo: Photo) => {
      if (!photo.revision || photo.kind !== 'video') return
      if (!groups.has(b)) groups.set(b, [])
      groups.get(b)!.push(photo as Clip)
    }
    if (hits) hits.forEach(hit => add(hit.bucket, hit.photo))
    else photos.forEach(photo => add(bucket, photo))

    // Publish a batch together, preserving the first visible tile as sizes arrive.
    let frame = 0
    const pending = new Map<string, VideoStatus>()
    const update = (_: string, status: VideoStatus) => {
      if (!status.revision || (status.state === 'pending' && !status.metadata)) return
      pending.set(status.revision, status)
      if (frame) return
      frame = requestAnimationFrame(() => {
        frame = 0
        const el = scroll.current
        if (el && el.scrollTop > 0) {
          const top = el.getBoundingClientRect().top
          const tile = Array.from(el.querySelectorAll<HTMLElement>('[data-revision]'))
            .find(node => node.getBoundingClientRect().bottom > top)
          if (tile) anchor.current = { revision: tile.dataset.revision!, offset: tile.getBoundingClientRect().top }
        }
        const batch = [...pending]
        pending.clear()
        setStatuses(prev => {
          const next = new Map(prev)
          for (const [revision, item] of batch) next.set(revision, item)
          return next
        })
      })
    }
    // Promote each revision once, even if regrouping recreates its DOM node.
    const queued = new Map<string, { bucket: Bucket; clip: Clip }>()
    for (const [b, clips] of groups) {
      for (const clip of clips) queued.set(clip.revision, { bucket: b, clip })
      if (background) void preparePosters(b, clips, 'background', controller.signal, update).catch(() => {})
    }
    const visible = new IntersectionObserver(entries => {
      const batches = new Map<Bucket, Clip[]>()
      for (const entry of entries) {
        if (!entry.isIntersecting) continue
        visible.unobserve(entry.target)
        const revision = (entry.target as HTMLElement).dataset.revision
        const item = revision && queued.get(revision)
        if (!item) continue
        queued.delete(revision)
        const batch = batches.get(item.bucket) ?? []
        batch.push(item.clip)
        batches.set(item.bucket, batch)
      }
      for (const [b, clips] of batches) {
        void preparePosters(b, clips, 'visible', controller.signal, update).catch(() => {})
      }
    }, { rootMargin: '240px 0px' })

    // Search, camera grouping and collapsed sections replace grid nodes.
    const track = (node: Node, observe: boolean) => {
      if (!(node instanceof HTMLElement)) return
      const register = (tile: Element) => {
        if (observe) visible.observe(tile)
        else visible.unobserve(tile)
      }
      if (node.dataset.revision) register(node)
      node.querySelectorAll('[data-revision]').forEach(register)
    }
    const changes = new MutationObserver(records => {
      for (const record of records) {
        record.removedNodes.forEach(node => track(node, false))
        record.addedNodes.forEach(node => track(node, true))
      }
    })
    if (root.current) {
      track(root.current, true)
      changes.observe(root.current, { subtree: true, childList: true })
    }
    return () => {
      changes.disconnect()
      visible.disconnect()
      controller.abort()
      cancelAnimationFrame(frame)
    }
  }, [active, bucket, photos, hits, scroll, root, background])
  const markCached = useCallback((revision: string, frame: Frame) => {
    setStatuses(prev => {
      const status = prev.get(revision)
      if (status?.state !== 'failed') return prev
      const metadata = status.metadata ?? {
        video: { width: frame.width, height: frame.height, duration_ms: frame.durationMs },
      }
      return new Map(prev).set(revision, { revision, state: 'ready', metadata })
    })
  }, [])
  return { statuses, markCached }
}

export function videoDetails(photo: Photo, statuses: Map<string, VideoStatus>): Photo {
  const data = photo.revision && statuses.get(photo.revision)?.metadata
  if (!data) return photo
  return { ...photo, camera: data.camera ?? photo.camera, taken_at: data.taken_at ?? photo.taken_at, video: data.video }
}

function duration(ms: number) {
  const total = Math.max(1, Math.round(ms / 1000))
  const pad = (n: number) => String(n).padStart(2, '0')
  return (total >= 3600 ? Math.floor(total / 3600) + ':' : '') + pad(Math.floor(total / 60) % 60) + ':' + pad(total % 60)
}

type PosterProps = {
  photo: Photo
  bucket: Bucket
  status?: VideoStatus
  onCached: (revision: string, frame: Frame) => void
  onAspect?: (revision: string, image: HTMLImageElement) => void
}

export function VideoPoster(props: PosterProps) {
  return <Poster key={props.photo.url} {...props} />
}

function Poster({ photo, bucket, status, onAspect, onCached }: PosterProps) {
  const [imageFailed, setImageFailed] = useState(false)
  const [frame, setFrame] = useState<{ src: string; durationMs: number } | null>()
  const placeholder = useRef<HTMLSpanElement>(null)
  const server = photo.revision ? posterUrl(bucket, photo as Clip, status) : undefined
  const fallback = Boolean(photo.url && photo.revision && (imageFailed || status?.state === 'failed'))

  useEffect(() => {
    if (!fallback && frame !== undefined) setFrame(undefined)
    if (!fallback || frame !== undefined || !placeholder.current) return
    let cancel: (() => void) | undefined
    const observer = new IntersectionObserver(([entry]) => {
      if (entry.isIntersecting) {
        cancel ??= requestFrame(directoryMediaUrl(photo.url), captured => {
          setFrame(captured)
          if (!captured || !photo.revision) return
          const revision = photo.revision
          void cacheFrame(bucket, photo as Clip, captured).then(saved => {
            if (saved) onCached(revision, captured)
          }).catch(() => { /* Keep the in-memory still if disk caching fails. */ })
        })
      } else {
        cancel?.()
        cancel = undefined
      }
    }, { rootMargin: '160px 0px' })
    observer.observe(placeholder.current)
    return () => {
      observer.disconnect()
      cancel?.()
    }
  }, [fallback, frame, photo.url, photo.revision, bucket, onCached])

  const src = fallback ? frame?.src : server
  const ms = photo.video?.duration_ms ?? frame?.durationMs
  const unavailable = !photo.revision || (fallback && frame === null)
  return <>
    {src ? <img loading="lazy" draggable={false} src={src} alt={photo.name}
      onLoad={e => { if (fallback && photo.revision) onAspect?.(photo.revision, e.currentTarget) }}
      onError={() => fallback ? setFrame(null) : setImageFailed(true)} /> :
      <span ref={placeholder} className="video-placeholder">{unavailable ? 'Preview unavailable' : 'Preparing…'}</span>}
    <span className="video-duration"><span aria-hidden="true">▶</span> {ms ? duration(ms) : '–:––'}</span>
  </>
}
