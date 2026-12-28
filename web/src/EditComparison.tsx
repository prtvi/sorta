import { useLayoutEffect, useRef, useState } from 'react'
import { imageUrl } from './api'
import ZoomableImage from './ZoomableImage'

function ComparisonPane({ bucket, filename }: { bucket: 'posting' | 'posted'; filename: string }) {
  const [failed, setFailed] = useState(false)
  const before = bucket === 'posting'
  // Request the current preview on each open, even after an external edit in place.
  const [src] = useState(() => imageUrl(`/photos/${bucket}/${encodeURIComponent(filename)}?compare=${Date.now()}`))

  return (
    <figure className="edit-pane">
      <figcaption>
        <strong>{before ? 'Before · Posting' : 'After · Posted'}</strong>
        <span title={filename}>{filename}</span>
      </figcaption>
      {failed ? (
        <p role="alert">Couldn’t load {before ? 'the original' : 'the edit'}. Check the file and refresh Posting.</p>
      ) : (
        <ZoomableImage src={src} alt={`${before ? 'Original' : 'Edited'} · ${filename}`}
          onLoadError={() => setFailed(true)} />
      )}
    </figure>
  )
}

export default function EditComparison({ original, edited, onClose }: {
  original: string
  edited: string
  onClose: () => void
}) {
  const dialog = useRef<HTMLDialogElement>(null)
  useLayoutEffect(() => {
    const el = dialog.current!
    el.showModal()
    return () => el.close()
  }, [])

  return (
    <dialog ref={dialog} className="edit-comparison" aria-labelledby="edit-title"
      onCancel={onClose}
      onClick={e => { if (e.target === e.currentTarget) onClose() }}
      onKeyDown={e => {
        e.stopPropagation()
        if (e.key === 'Escape') {
          e.preventDefault()
          onClose()
        }
      }}>
      <header>
        <h2 id="edit-title">Before and after</h2>
        <button className="btn btn--neutral btn--small" type="button" onClick={onClose}>Close <kbd>Esc</kbd></button>
      </header>
      <div className="edit-pair">
        <ComparisonPane bucket="posting" filename={original} />
        <ComparisonPane bucket="posted" filename={edited} />
      </div>
    </dialog>
  )
}
