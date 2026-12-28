import { bucketLabel, type Bucket, type PhotoAction } from './api'

export const decisions = [
  { bucket: 'liked', key: 'L', style: 'like' },
  { bucket: 'disliked', key: 'D', style: 'dislike' },
  { bucket: 'sharing', key: 'S', style: 'sharing' },
  { bucket: 'shortlisted', key: 'T', style: 'shortlisted' },
  { bucket: 'posting', key: 'P', style: 'posting' },
] as const satisfies readonly { bucket: PhotoAction; key: string; style: string }[]

const destinations = [{ bucket: 'root', key: 'U', style: 'neutral' } as const, ...decisions]
export const libraryBuckets: Bucket[] = [...destinations.map(d => d.bucket), 'posted']

function availableMoves(from: Bucket) {
  return destinations.filter(d => d.bucket !== from)
}

export function moveKeys(from: Bucket) {
  return availableMoves(from).map(d => d.key).join(' ')
}

type Props = {
  from: Bucket
  busy: boolean
  onMove: (to: Bucket) => void
  compact?: boolean
}

export function MoveButtons({ from, busy, onMove, compact }: Props) {
  return availableMoves(from).map(({ bucket, key, style }) => (
    <button
      key={bucket}
      type="button"
      className={`btn btn--${style}${compact ? ' btn--small' : ''}`}
      disabled={busy}
      onClick={() => onMove(bucket)}
    >
      {bucketLabel(bucket)}{!compact && <> <kbd>{key}</kbd></>}
    </button>
  ))
}
