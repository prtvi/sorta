import { requestFrame, type Frame } from './browserPoster'
import { directoryFetch, directoryMediaUrl, parseJSON, type Bucket, type Photo, type VideoDetails, type PreviewWarmupStatus } from './api'

type Asset = 'metadata' | 'thumbnail' | 'proxy'
type Priority = 'current' | 'visible' | 'next' | 'background'
export type Clip = Photo & { kind: 'video'; revision: string }
type ClipRef = Pick<Clip, 'name' | 'revision'>
export type VideoStatus = {
  revision: string
  state: 'pending' | 'ready' | 'idle' | 'busy' | 'failed'
  error?: string
  metadata?: { video: VideoDetails; camera?: string; taken_at?: string; hdr?: boolean }
}

export async function canGenerateProxy(signal: AbortSignal) {
  const tools = await parseJSON<{ proxy: boolean }>(await directoryFetch('/api/video/capabilities', { signal }))
  return tools.proxy
}

export async function videoCache(clear = false) {
  return parseJSON<{ bytes: number; proxyBytes: number; activeBytes: number; budget: number }>(
    await directoryFetch('/api/video/cache', { method: clear ? 'DELETE' : 'GET' }),
  )
}

function endpoint(bucket: Bucket, clip: ClipRef, action: Asset | 'stream') {
  return `/api/video/${bucket}/${encodeURIComponent(clip.name)}/${action}?rev=${clip.revision}`
}

// Save only the small JPEG, using the same revision as the original stream.
export async function cacheFrame(bucket: Bucket, clip: ClipRef, frame: Frame, signal?: AbortSignal) {
  const url = endpoint(bucket, clip, 'thumbnail') +
    `&duration_ms=${frame.durationMs}&width=${frame.width}&height=${frame.height}`
  const body = Uint8Array.from(atob(frame.src.split(',')[1]), c => c.charCodeAt(0))
  const response = await directoryFetch(url, {
    method: 'PUT', body, signal, headers: { 'Content-Type': 'image/jpeg' },
  })
  return response.ok
}

// Never hand an image element the pending JSON response.
export function posterUrl(bucket: Bucket, clip: ClipRef, status?: VideoStatus) {
  if (status?.state !== 'ready' || status.revision !== clip.revision) return undefined
  return directoryMediaUrl(endpoint(bucket, clip, 'thumbnail'))
}

export async function videoStatus(bucket: Bucket, clips: ClipRef[], asset: Asset, signal: AbortSignal,
  prepare?: Priority) {
  const params = new URLSearchParams({ bucket, asset })
  if (prepare && asset !== 'proxy') {
    params.set('prepare', '1')
    params.set('priority', prepare)
  }
  for (const clip of clips) params.append('name', clip.name)
  return parseJSON<Record<string, VideoStatus>>(await directoryFetch(`/api/video/status?${params}`, { signal }))
}

function delay(ms: number, signal: AbortSignal) {
  signal.throwIfAborted()
  return new Promise<void>((resolve, reject) => {
    const abort = () => {
      clearTimeout(timer)
      reject(signal.reason)
    }
    const timer = setTimeout(() => {
      signal.removeEventListener('abort', abort)
      resolve()
    }, ms)
    signal.addEventListener('abort', abort, { once: true })
  })
}

// Only active playback can request a proxy. Passive prefetch prepares posters.
export async function preparePosters(bucket: Bucket, clips: ClipRef[], priority: Priority,
  signal: AbortSignal, update: (name: string, status: VideoStatus) => void) {
  return prepareAssets('thumbnail', bucket, clips, priority, signal, update)
}

export async function prepareAssets(asset: 'metadata' | 'thumbnail', bucket: Bucket, clips: ClipRef[], priority: Priority,
  signal: AbortSignal, update: (name: string, status: VideoStatus) => void) {
  for (let offset = 0; offset < clips.length; offset += 64) {
    let pending = clips.slice(offset, offset + 64)
    let pause = 250
    while (pending.length) {
      const states = await videoStatus(bucket, pending, asset, signal, priority)
      signal.throwIfAborted()
      pending = pending.filter(clip => {
        const st = states[clip.name]
        if (!st || (st.revision && st.revision !== clip.revision)) return false
        update(clip.name, st)
        return st.state === 'pending' || st.state === 'busy'
      })
      if (pending.length) await delay(pause, signal)
      pause = Math.min(2000, pause * 2)
    }
  }
}

type WarmupPlan = {
  ready: number
  failed: number
  missing: Partial<Record<Bucket, ClipRef[]>>
}

async function warmBrowserFrame(bucket: Bucket, clip: ClipRef, signal: AbortSignal) {
  signal.throwIfAborted()
  const frame = await new Promise<Frame | null>(resolve => {
    const cancel = requestFrame(directoryMediaUrl(endpoint(bucket, clip, 'stream')), result => {
      signal.removeEventListener('abort', stop)
      resolve(result)
    })
    function stop() {
      cancel()
      resolve(null)
    }
    signal.addEventListener('abort', stop, { once: true })
  })
  return frame ? cacheFrame(bucket, clip, frame, signal) : false
}

// Only submit a small window of work. Browse anyway stops polling, the
// browser decoder queue and further submissions without cancelling other tabs.
export async function warmVideoThumbnails(signal: AbortSignal, progress: (status: PreviewWarmupStatus) => void) {
  const plan = await parseJSON<WarmupPlan>(await directoryFetch('/api/video/warmup', { signal }))
  signal.throwIfAborted()
  const buckets = Object.keys(plan.missing) as Bucket[]
  let { ready, failed } = plan
  const total = ready + failed + buckets.reduce((n, b) => n + plan.missing[b]!.length, 0)
  function update() {
    if (signal.aborted) return
    const pending = total - ready - failed
    progress({ bucket: 'root', scope: 'directory', size: 'thumb', total, ready, failed, pending, running: pending > 0 })
  }
  if (!buckets.length) return
  update()
  for (const bucket of buckets) {
    const items = plan.missing[bucket]!
    for (let i = 0; i < items.length; i += 12) {
      signal.throwIfAborted()
      const clips = items.slice(i, i + 12)
      const remaining = new Map(clips.map(clip => [clip.name, clip]))
      const captures: Promise<void>[] = []
      const finish = (ok: boolean) => {
        if (ok) ready++
        else failed++
        update()
      }
      await preparePosters(bucket, clips, 'background', signal, (name, status) => {
        const clip = remaining.get(name)
        if (!clip || (status.state !== 'ready' && status.state !== 'failed')) return
        remaining.delete(name)
        if (status.state === 'ready') finish(true)
        else if (status.revision === clip.revision) {
          captures.push(warmBrowserFrame(bucket, clip, signal).then(finish, () => finish(false)))
        } else finish(false)
      })
      // A clip may have been moved or replaced by another tab during the scan.
      failed += remaining.size
      if (remaining.size) update()
      await Promise.all(captures)
    }
  }
}

export type PlaybackState = 'original' | 'preparing' | 'proxy' | 'paused' | 'failed'

// Bind for the lifetime of one clip. Abort when navigating or leaving the viewer.
export function attachPlayback(player: HTMLVideoElement, bucket: Bucket, clip: Clip,
  signal: AbortSignal, report: (state: PlaybackState, message?: string) => void) {
  let usingProxy = false
  let fallbackChecked = false
  let generation = 0
  const play = async () => {
    const current = generation
    try {
      await player.play()
    } catch (error) {
      if (signal.aborted || current !== generation) return
      if (error instanceof DOMException && error.name === 'NotAllowedError') report('paused', 'Press Play to start')
      else if (error instanceof DOMException && error.name === 'NotSupportedError') void unsupported()
    }
  }

  const proxy = async (retry = false) => {
    if (signal.aborted || (usingProxy && !retry)) return
    usingProxy = true
    const current = ++generation
    const position = player.currentTime
    player.pause()
    report('preparing')
    try {
      let pause = 300
      const path = endpoint(bucket, clip, 'proxy')
      let st = await parseJSON<VideoStatus>(await directoryFetch(path + (retry ? '&retry=1' : ''), { method: 'POST', signal }))
      while (st.state === 'pending' || st.state === 'busy') {
        await delay(pause, signal)
        if (current !== generation) return
        st = st.state === 'busy'
          ? await parseJSON<VideoStatus>(await directoryFetch(path, { method: 'POST', signal }))
          : (await videoStatus(bucket, [clip], 'proxy', signal))[clip.name]
        pause = Math.min(2500, pause * 2)
      }
      if (signal.aborted || current !== generation) return
      if (st.state !== 'ready' || st.revision !== clip.revision) throw new Error(st.error || 'Clip changed or became unavailable')
      player.src = directoryMediaUrl(endpoint(bucket, clip, 'stream') + '&variant=proxy')
      if (position > 0) player.currentTime = position
      report('proxy')
      void play()
    } catch (error) {
      if (!signal.aborted && current === generation) report('failed', error instanceof Error ? error.message : 'Proxy unavailable')
    }
  }

  // play() and the media element can both report the same decoder failure.
  async function unsupported() {
    if (usingProxy) {
      report('failed', 'Could not play proxy')
      return
    }
    if (fallbackChecked || signal.aborted) return
    fallbackChecked = true
    // Some browsers report missing files and HTTP errors as unsupported media.
    const response = await directoryFetch(endpoint(bucket, clip, 'stream'), { method: 'HEAD', signal })
      .catch(() => null)
    if (signal.aborted || usingProxy) return
    if (response?.ok) void proxy()
    else report('failed', 'Original unavailable')
  }

  player.addEventListener('error', () => {
    const code = player.error?.code
    if (code === MediaError.MEDIA_ERR_ABORTED) return
    if (code === MediaError.MEDIA_ERR_DECODE || code === MediaError.MEDIA_ERR_SRC_NOT_SUPPORTED) {
      void unsupported()
    } else report('failed', code === MediaError.MEDIA_ERR_NETWORK ? 'Playback interrupted' : 'Could not play clip')
  }, { signal })
  signal.addEventListener('abort', () => {
    player.pause()
    player.removeAttribute('src')
    player.load()
  }, { once: true })

  signal.throwIfAborted()
  // Container hints are unreliable. Always give the original a playback attempt.
  player.src = directoryMediaUrl(endpoint(bucket, clip, 'stream'))
  report('original')
  void play()
  return { lightweight: () => proxy(), retry: () => proxy(true) }
}
