// Use a detached, silent decoder only when a server poster isn't available.
// Limit concurrent seeks so a large grid cannot exhaust browser decoders.
export type Frame = { src: string; durationMs: number; width: number; height: number }
type Job = () => void
const waiting = new Set<Job>()
let running = 0

function pump() {
  while (running < 2 && waiting.size) {
    const job = waiting.values().next().value!
    waiting.delete(job)
    running++
    job()
  }
}

export function requestFrame(url: string, receive: (frame: Frame | null) => void) {
  let cancel: (() => void) | undefined
  function start() {
    const video = document.createElement('video')
    video.muted = true
    video.playsInline = true
    video.preload = 'metadata'
    const timer = window.setTimeout(() => finish(null), 15000)

    function finish(frame?: Frame | null) {
      if (!cancel) return
      cancel = undefined
      clearTimeout(timer)
      video.onloadedmetadata = video.onseeked = video.onerror = null
      video.removeAttribute('src')
      video.load()
      running--
      pump()
      if (frame !== undefined) receive(frame)
    }

    cancel = () => finish()
    video.onerror = () => finish(null)
    video.onloadedmetadata = () => {
      if (!Number.isFinite(video.duration) || video.duration <= 0) return finish(null)
      video.currentTime = video.duration * 0.1
    }
    video.onseeked = () => {
      const { videoWidth: width, videoHeight: height } = video
      if (!width || !height) return finish(null)
      const scale = Math.min(1, 480 / Math.max(width, height))
      const canvas = document.createElement('canvas')
      canvas.width = Math.max(1, Math.round(width * scale))
      canvas.height = Math.max(1, Math.round(height * scale))
      const ctx = canvas.getContext('2d')
      if (!ctx) return finish(null)
      try {
        ctx.drawImage(video, 0, 0, canvas.width, canvas.height)
        finish({ src: canvas.toDataURL('image/jpeg', 0.85), durationMs: Math.max(1, Math.round(video.duration * 1000)), width, height })
      } catch {
        finish(null)
      }
    }
    video.src = url
  }
  waiting.add(start)
  pump()
  return () => {
    waiting.delete(start)
    cancel?.()
  }
}
