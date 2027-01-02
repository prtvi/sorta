import type { fetchPostingStatus } from './api'

export type PostingStatus = Awaited<ReturnType<typeof fetchPostingStatus>>
export type PostingFilter = 'all' | 'pending' | 'posted'

export function PostedTick({ original, filename, onCompare, video }: {
  video?: boolean
  original: string
  filename?: string
  onCompare: (pair: { original: string; edited: string }) => void
}) {
  if (!filename) return null
  return (
    <button type="button" className="posted-tick" title={video ? `Play posted edit · ${filename}` : `Compare with Posted · ${filename}`}
      aria-label={video ? `Play posted edit ${filename}` : `Compare ${original} with posted edit ${filename}`}
      onKeyDown={e => {
        if (e.key === 'Enter' || e.key === ' ') e.stopPropagation()
      }}
      onClick={e => {
        e.stopPropagation()
        onCompare({ original, edited: filename })
      }}>
      <svg width="14" height="14" viewBox="0 0 16 16" aria-hidden="true">
        <path d="m3 8 3 3 7-7" fill="none" stroke="currentColor" strokeWidth="2.3" strokeLinecap="round" strokeLinejoin="round" />
      </svg>
    </button>
  )
}

function PostingProgress({ status }: { status: PostingStatus }) {
  if (!status.files.size) return null
  const percent = 100 * status.posted / status.files.size
  return (
    <span className="posting-meter">
      <span>{Math.floor(percent)}% posted</span>
      <span className="posting-progress" aria-hidden="true">
        <span style={{ width: `${percent}%` }} />
      </span>
    </span>
  )
}

export function PostingFilters({ status, filter, onChange, refreshing, refresh, disabled }: {
  status: PostingStatus | null
  filter: PostingFilter
  onChange: (filter: PostingFilter) => void
  refreshing: boolean
  refresh: () => void
  disabled: boolean
}) {
  return (
    <div className="posting-controls" onKeyDown={e => {
      if (e.key === ' ' || e.key === 'Enter') e.stopPropagation()
    }}>
      <div className="posting-filters" role="group" aria-label="Posting status">
        {(['all', 'pending', 'posted'] as const).map(key => (
          <button key={key} type="button" disabled={disabled || !status}
            aria-pressed={filter === key} onClick={() => onChange(key)}>
            {key === 'all' ? 'All' : key === 'posted' ? 'Posted' : 'Pending'}
            <span>{status ? (key === 'all' ? status.files.size : status[key]) : '–'}</span>
          </button>
        ))}
      </div>
      <button type="button" className="posting-refresh" disabled={refreshing || disabled}
        title="Refresh posting status" aria-label="Refresh posting status" onClick={refresh}>
        <svg width="15" height="15" viewBox="0 0 20 20" aria-hidden="true">
          <path d="M17 8a7 7 0 1 0-.5 5M17 3v5h-5" stroke="currentColor" fill="none" strokeWidth="1.7" strokeLinecap="round" strokeLinejoin="round" />
        </svg>
      </button>
      <span className="posting-summary" role="status">
        {refreshing ? 'Checking…' : !status ? 'Status unavailable' : <PostingProgress status={status} />}
      </span>
    </div>
  )
}
