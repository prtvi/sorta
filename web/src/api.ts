export type PhotoAction = 'liked' | 'shortlisted' | 'posting' | 'disliked' | 'sharing'
export type Bucket = 'root' | 'liked' | 'shortlisted' | 'posting' | 'sharing' | 'disliked' | 'posted'
export type AppMode = 'cull' | 'library' | 'compare'
export type ImageSize = 'view' | 'thumb'
/** Warmup may request both preview tiers in one pass. */
export type WarmupSize = ImageSize | 'both'
export type ToastTone = 'neutral' | 'error' | Bucket

export function toastToneForBucket(bucket: Bucket): ToastTone {
  return bucket
}

export type MediaKind = 'photo' | 'video'

export interface VideoDetails {
  size_bytes?: number
  duration_ms?: number
  width?: number
  height?: number
  rotation?: number
  frame_rate?: number
  video_codec?: string
  audio_codec?: string
  bitrate?: number
  audio_channels?: number
}

export interface Photo {
  kind?: MediaKind
  revision?: string
  video?: VideoDetails
  camera?: string
  name: string
  url: string
  burst_id?: string
  burst_index?: number
  burst_size?: number
  taken_at?: string
  modified_at?: string
}

/** Display URL for a photo — serves a cached resized JPEG, not the original. */
export function imageUrl(url: string, size: ImageSize = 'view'): string {
  const [path, query = ''] = url.split('?')
  const params = new URLSearchParams(query)
  if (directoryId) params.set('dir', directoryId)
  if (size === 'thumb') params.set('size', 'thumb')
  else params.delete('size')
  const q = params.toString()
  return q ? `${path}?${q}` : path
}

export interface Stats {
  total: number
  remaining: number
  root: number
  liked: number
  shortlisted: number
  posting: number
  sharing: number
  disliked: number
  posted: number
  root_dir_size_bytes: number
}

/** Posted is Finder-managed; Sorta never moves files in or out. */
export function bucketAllowsMoves(b: Bucket): boolean {
  return b !== 'posted'
}

export const POSTED_READONLY_MSG = 'Posted is Finder-managed — files cannot be moved in or out'

export function bucketLabel(b: Bucket): string {
  if (b === 'root') return 'Unclassified'
  return b.charAt(0).toUpperCase() + b.slice(1)
}

export interface SessionStats {
  reviewed: number
  liked: number
  shortlisted: number
  disliked: number
  sharing: number
  avg_decision_seconds: number
}

export interface StatsResponse {
  filesystem: Stats
  session: SessionStats
}

export interface PhotosResponse {
  photos: Photo[]
  stats: Stats
}

export interface BurstGroup {
  id: string
  size: number
  photos: Photo[]
}

export interface LibraryResponse {
  bucket: Bucket
  photos: Photo[]
  bursts: BurstGroup[]
  singles: Photo[]
  stats?: Stats
  dir_size_bytes: number
}

export interface ActionResponse {
  destination?: string
  success: boolean
  photo: string
  action: PhotoAction
  stats?: Stats
}

export interface MoveResponse {
  destination?: string
  success: boolean
  filename: string
  from: Bucket
  to: Bucket
  stats?: Stats
}

export interface BulkMoveResponse {
  success: boolean
  movedCount: number
  failedCount: number
  results: { filename: string; destination?: string; success: boolean; error?: string }[]
  stats?: Stats
}

export interface BurstKeepResponse {
  success: boolean
  kept: string
  moved: string[]
  stats?: Stats
}

export interface UndoPhoto {
  name: string
  url: string
  bucket: Bucket
}

export interface UndoResponse {
  failures?: { filename: string; bucket: Bucket; code: string }[]
  success: boolean
  photo?: string
  photos?: UndoPhoto[]
  count?: number
  reason?: string
  stats?: Stats
}

export interface ExifMetadata {
  camera?: string
  lens?: string
  focal_length?: string
  aperture?: string
  shutter?: string
  iso?: string
  taken_at?: string
  has_gps?: boolean
}

export interface SessionState {
  lastKind?: MediaKind
  mode: string
  lastPhoto: string
  lastBucket: string
}

export interface ConfigResponse {
  directoryId: string
  configured: boolean
  root?: string
  cancelled?: boolean
}

export interface ApiError {
  success: false
  error: { code: string; message: string }
}

export async function parseJSON<T>(res: Response): Promise<T> {
  const data = await res.json()
  if (!res.ok) {
    const err = data as ApiError
    throw new Error(err.error?.message ?? `Request failed (${res.status})`)
  }
  return data as T
}

function withDecision(ms?: number): HeadersInit {
  if (!ms || ms <= 0) return {}
  return { 'X-Decision-Ms': String(Math.round(ms)) }
}

// Pin this page to its initial directory. Even a late callback from a previous
// tab must never apply a decision to a new folder with the same filenames.
let directoryId: string | undefined

export async function directoryFetch(url: string, init?: RequestInit): Promise<Response> {
  if (!directoryId) throw new Error('Folder configuration is still loading')
  const headers = new Headers(init?.headers)
  headers.set('X-Sorta-Directory', directoryId)
  const res = await fetch(url, { ...init, headers })
  if (res.status === 409 && res.headers.has('X-Sorta-Stale')) window.location.reload()
  return res
}

export async function fetchConfig(): Promise<ConfigResponse> {
  const res = await fetch('/api/config', { cache: 'no-store' })
  const cfg = await parseJSON<ConfigResponse>(res)
  directoryId ??= cfg.directoryId
  if (cfg.directoryId !== directoryId) window.location.reload()
  return cfg
}

export async function setConfigPath(path: string): Promise<ConfigResponse> {
  const res = await directoryFetch('/api/config', {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ path }),
  })
  return parseJSON<ConfigResponse>(res)
}

/** Opens a native folder picker (Finder / Explorer) and configures Sorta with the selection. */
export async function chooseConfigFolder(): Promise<ConfigResponse> {
  const res = await directoryFetch('/api/config/choose', { method: 'POST' })
  return parseJSON<ConfigResponse>(res)
}

export async function fetchPhotos(kind: MediaKind = 'photo'): Promise<PhotosResponse> {
  const res = await directoryFetch(`/api/photos?kind=${kind}`)
  return parseJSON<PhotosResponse>(res)
}

export async function fetchPostingStatus(signal: AbortSignal, kind: MediaKind = 'photo') {
  const res = await directoryFetch(`/api/posting-status?kind=${kind}`, { signal })
  const { matches, postedCount } = await parseJSON<{
    matches: Record<string, string>
    postedCount: number
  }>(res)
  const files = new Map(Object.entries(matches))
  const posted = [...files.values()].filter(Boolean).length
  return { files, postedCount, posted, pending: files.size - posted }
}

export async function fetchStats(kind: MediaKind = 'photo'): Promise<StatsResponse> {
  const res = await directoryFetch(`/api/stats?kind=${kind}`)
  return parseJSON<StatsResponse>(res)
}

export async function fetchLibrary(bucket: Bucket, kind: MediaKind = 'photo', signal?: AbortSignal): Promise<LibraryResponse> {
  const res = await directoryFetch(`/api/library/${bucket}?kind=${kind}`, { signal })
  return parseJSON<LibraryResponse>(res)
}

export async function detectBursts(bucket: Bucket): Promise<LibraryResponse> {
  const res = await directoryFetch(`/api/library/${bucket}/detect-bursts`, { method: 'POST' })
  return parseJSON<LibraryResponse>(res)
}

export async function classifyPhoto(
  filename: string,
  action: PhotoAction,
  decisionMs?: number,
  kind: MediaKind = 'photo',
  revision?: string,
): Promise<ActionResponse> {
  const res = await directoryFetch(`/api/photos/${encodeURIComponent(filename)}/action?kind=${kind}${revision ? '&rev=' + encodeURIComponent(revision) : ''}`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', ...withDecision(decisionMs) },
    body: JSON.stringify({ action }),
  })
  return parseJSON<ActionResponse>(res)
}

export async function movePhoto(
  filename: string,
  from: Bucket,
  to: Bucket,
  decisionMs?: number,
  kind: MediaKind = 'photo',
  revision?: string,
): Promise<MoveResponse> {
  const res = await directoryFetch(`/api/photos/move?kind=${kind}${revision ? '&rev=' + encodeURIComponent(revision) : ''}`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', ...withDecision(decisionMs) },
    body: JSON.stringify({ filename, from, to }),
  })
  return parseJSON<MoveResponse>(res)
}

export async function movePhotosBulk(
  photos: { filename: string; from: Bucket; revision?: string }[],
  to: Bucket,
  kind: MediaKind = 'photo',
): Promise<BulkMoveResponse> {
  const res = await directoryFetch(`/api/photos/move-bulk?kind=${kind}`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ photos, to }),
  })
  return parseJSON<BulkMoveResponse>(res)
}

export async function burstKeep(
  filename: string,
  from: Bucket = 'root',
  keepAction: PhotoAction = 'liked',
  restAction: PhotoAction = 'disliked',
): Promise<BurstKeepResponse> {
  const res = await directoryFetch(`/api/photos/${encodeURIComponent(filename)}/burst-keep`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ keep_action: keepAction, rest_action: restAction, from }),
  })
  return parseJSON<BurstKeepResponse>(res)
}

export type ExportMode = 'compressed' | 'original'

export interface ExportResponse {
  success: boolean
  destination: string
  batch_size: number
  max_bytes: number
  mode: ExportMode
  exported: number
  failed: number
  batches: number
  batch_dirs: string[]
  errors?: string[]
}

export interface ResetUnclassifiedResponse {
  success: boolean
  movedCount: number
  failedCount: number
  stats?: Stats
}

export async function resetToUnclassified(kind: MediaKind = 'photo'): Promise<ResetUnclassifiedResponse> {
  const res = await directoryFetch(`/api/photos/reset-unclassified?kind=${kind}`, { method: 'POST' })
  return parseJSON<ResetUnclassifiedResponse>(res)
}

export async function exportBucket(
  bucket: Bucket,
  destination: string,
  opts?: { batchSize?: number; maxBytes?: number; mode?: ExportMode; names?: string[] },
): Promise<ExportResponse> {
  const mode = opts?.mode ?? 'compressed'
  const res = await directoryFetch('/api/export', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      bucket,
      destination,
      batch_size: opts?.batchSize ?? 30,
      max_bytes: mode === 'compressed' ? (opts?.maxBytes ?? 15 * 1024 * 1024) : undefined,
      mode,
      names: opts?.names,
    }),
  })
  return parseJSON<ExportResponse>(res)
}

export function undoWarning(result: UndoResponse): string | undefined {
  const failures = result.failures
  if (!failures?.length) return
  const first = failures[0]
  const reason = first.code === 'FILE_CHANGED' ? 'file or RAW changed'
    : first.code === 'FILE_MISSING' ? 'file or RAW missing' : 'move failed'
  return `Restored ${result.count ?? 0}. ${failures.length} pending. ${first.filename} (${reason}). Retry Undo after resolving.`
}

export async function undoLast(kind: MediaKind = 'photo'): Promise<UndoResponse> {
  const res = await directoryFetch(`/api/undo?kind=${kind}`, { method: 'POST' })
  return parseJSON<UndoResponse>(res)
}

export async function fetchExif(filename: string, from?: Bucket): Promise<ExifMetadata> {
  const q = from && from !== 'root' ? `?from=${encodeURIComponent(from)}` : ''
  const res = await directoryFetch(`/api/photos/${encodeURIComponent(filename)}/exif${q}`)
  return parseJSON<ExifMetadata>(res)
}

export async function revealPhoto(filename: string, from?: Bucket, kind: MediaKind = 'photo'): Promise<{ success: boolean; path?: string }> {
  const q = from ? `&from=${encodeURIComponent(from)}` : ''
  const res = await directoryFetch(`/api/photos/${encodeURIComponent(filename)}/reveal?kind=${kind}${q}`, { method: 'POST' })
  return parseJSON(res)
}

export async function fetchSession(kind: MediaKind = 'photo', startup = false): Promise<SessionState> {
  const res = await directoryFetch(`/api/session?kind=${kind}${startup ? "&startup=1" : ""}`)
  return parseJSON<SessionState>(res)
}

export async function saveSession(state: SessionState, kind: MediaKind = 'photo', activate = false): Promise<SessionState> {
  const res = await directoryFetch(`/api/session?kind=${kind}${activate ? '&activate=1' : ''}`, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(state),
    keepalive: true,
  })
  return parseJSON<SessionState>(res)
}

export interface FavoritesState {
  names: string[]
}

export interface StarResponse {
  success: boolean
  filename: string
  starred: boolean
}

export async function fetchFavorites(kind: MediaKind = 'photo'): Promise<FavoritesState> {
  const res = await directoryFetch(`/api/favorites?kind=${kind}`)
  return parseJSON<FavoritesState>(res)
}

export async function setPhotoStarred(filename: string, starred: boolean, kind: MediaKind = 'photo'): Promise<StarResponse> {
  const res = await directoryFetch(`/api/photos/${encodeURIComponent(filename)}/star?kind=${kind}`, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ starred }),
  })
  return parseJSON<StarResponse>(res)
}

export type PreviewSize = WarmupSize

export interface PreviewWarmupStatus {
  bucket: Bucket
  scope?: string
  size: PreviewSize | string
  total: number
  ready: number
  pending: number
  failed: number
  running: boolean
}

function previewQuery(opts?: {
  bucket?: Bucket
  size?: PreviewSize
  scope?: 'directory'
}): string {
  const params = new URLSearchParams()
  if (opts?.scope) params.set('scope', opts.scope)
  if (opts?.bucket) params.set('bucket', opts.bucket)
  if (opts?.size) params.set('size', opts.size)
  const q = params.toString()
  return q ? `?${q}` : ''
}

export async function fetchPreviewStatus(
  bucket?: Bucket,
  size: PreviewSize = 'thumb',
): Promise<PreviewWarmupStatus> {
  const res = await directoryFetch(`/api/preview/status${previewQuery({ bucket, size })}`)
  return parseJSON<PreviewWarmupStatus>(res)
}

export async function startPreviewWarmup(
  bucket: Bucket,
  size: PreviewSize = 'thumb',
): Promise<PreviewWarmupStatus> {
  const res = await directoryFetch(`/api/preview/warmup${previewQuery({ bucket, size })}`, {
    method: 'POST',
  })
  return parseJSON<PreviewWarmupStatus>(res)
}

/** One-shot warmup for every library bucket (thumb + view). */
export async function fetchDirectoryPreviewStatus(): Promise<PreviewWarmupStatus> {
  const res = await directoryFetch(`/api/preview/status${previewQuery({ scope: 'directory' })}`)
  return parseJSON<PreviewWarmupStatus>(res)
}

export async function startDirectoryPreviewWarmup(): Promise<PreviewWarmupStatus> {
  const res = await directoryFetch(`/api/preview/warmup${previewQuery({ scope: 'directory' })}`, {
    method: 'POST',
  })
  return parseJSON<PreviewWarmupStatus>(res)
}

/** Stop in-flight warmup without writing a durable warm-done mark. */
export async function cancelPreviewWarmup(): Promise<PreviewWarmupStatus> {
  const res = await directoryFetch(`/api/preview/warmup?cancel=1`, { method: 'POST' })
  return parseJSON<PreviewWarmupStatus>(res)
}

export function directoryMediaUrl(path: string) {
  if (!directoryId) throw new Error('Folder configuration is still loading')
  const url = new URL(path, window.location.origin)
  url.searchParams.set('dir', directoryId)
  return url.pathname + url.search
}
