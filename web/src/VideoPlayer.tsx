import { useEffect, useImperativeHandle, useLayoutEffect, useRef, useState, type Ref } from 'react'
import type { Bucket } from './api'
import { attachPlayback, prepareAssets, preparePosters, type Clip, type PlaybackState, type VideoStatus } from './video'

const speeds = [0.25, 0.5, 0.75, 1, 1.25, 1.5, 2, 3]
const speedKey = 'sorta.video.speed'
const muteKey = 'sorta.video.muted'

function formatFileSize(bytes: number) {
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let unit = 0
  while (bytes >= 1000 && unit < units.length - 1) {
    bytes /= 1000
    unit++
  }
  return `${Number(bytes.toFixed(2))} ${units[unit]}`
}

function clock(seconds: number) {
  const s = Math.floor(seconds)
  const pad = (n: number) => String(n).padStart(2, '0')
  return (s >= 3600 ? Math.floor(s / 3600) + ':' : '') + pad(Math.floor(s / 60) % 60) + ':' + pad(s % 60)
}

export type PlayerHandle = {
  stop: () => void
  shortcut: (key: string, shift: boolean) => boolean
}

type Props = {
  clip: Clip
  bucket: Bucket
  proxyAvailable: boolean
  info: boolean
  ref: Ref<PlayerHandle>
}

export default function VideoPlayer({ clip, bucket, info, proxyAvailable, ref }: Props) {
  const element = useRef<HTMLVideoElement>(null)
  const controller = useRef<AbortController | null>(null)
  const playback = useRef<ReturnType<typeof attachPlayback> | null>(null)
  const [variant, setVariant] = useState<'original' | 'proxy'>('original')
  const [state, setState] = useState<PlaybackState>('original')
  const [message, setMessage] = useState('')
  const [metadata, setMetadata] = useState<VideoStatus['metadata']>()
  const [time, setTime] = useState(0)
  const [duration, setDuration] = useState(0)
  const [resolution, setResolution] = useState('')
  const [playing, setPlaying] = useState(false)
  const [muted, setMuted] = useState(() => {
    try { return localStorage.getItem(muteKey) !== 'false' } catch { return true }
  })
  const [speed, setSpeed] = useState(() => {
    try {
      const saved = Number(localStorage.getItem(speedKey))
      return speeds.includes(saved) ? saved : 1
    } catch { return 1 }
  })
  const [attempt, setAttempt] = useState(0)

  useLayoutEffect(() => {
    const player = element.current!
    const ac = new AbortController()
    controller.current = ac
    player.muted = muted
    player.defaultPlaybackRate = player.playbackRate = speed
    setPlaying(false)
    setTime(0)
    setDuration(0)
    setResolution('')
    setMetadata(undefined)
    playback.current = attachPlayback(player, bucket, clip, ac.signal, (next, text) => {
      if (ac.signal.aborted) return
      if (next === 'original' || next === 'proxy') setVariant(next)
      setState(next)
      setMessage(text ?? '')
    })
    // Poster preparation also supplies metadata, independently of playback.
    void preparePosters(bucket, [clip], 'current', ac.signal, (_, status) => {
      if (status.metadata) setMetadata(prev => prev?.video.video_codec ? prev : status.metadata)
    }).catch(() => {})
    return () => ac.abort()
  }, [clip, bucket, attempt])

  function togglePlay() {
    const player = element.current!
    if (!player.paused) player.pause()
    else void player.play().catch(() => {})
  }
  function toggleMute() {
    const player = element.current!
    player.muted = !player.muted
    setMuted(player.muted)
    try { localStorage.setItem(muteKey, String(player.muted)) } catch { /* private browsing */ }
  }
  function changeSpeed(value: number) {
    const player = element.current!
    player.defaultPlaybackRate = player.playbackRate = value
    setSpeed(value)
    try { localStorage.setItem(speedKey, String(value)) } catch { /* private browsing */ }
  }
  function seek(value: number) {
    if (duration > 0) element.current!.currentTime = Math.max(0, Math.min(duration, value))
  }
  useImperativeHandle(ref, () => ({
    stop: () => controller.current?.abort(),
    shortcut(key, shift) {
      if (shift && (key === 'arrowleft' || key === 'arrowright')) seek(element.current!.currentTime + (key === 'arrowleft' ? -5 : 5))
      else if (key === ' ') togglePlay()
      else if (key === 'm') toggleMute()
      else if (key === '[' || key === ']') {
        const i = speeds.indexOf(speed) + (key === '[' ? -1 : 1)
        changeSpeed(speeds[i] ?? speed)
      } else return false
      return true
    },
  }))

  // Browser-generated posters may have only dimensions and duration.
  const probed = !!metadata?.video.video_codec
  useEffect(() => {
    if (!info || probed) return
    const ac = new AbortController()
    void prepareAssets('metadata', bucket, [clip], 'current', ac.signal, (_, status) => {
      if (status.metadata) setMetadata(status.metadata)
    }).catch(() => { /* Keep the file and browser details available. */ })
    return () => ac.abort()
  }, [info, probed, bucket, clip])

  const v = { ...clip.video, ...metadata?.video }
  const size = clip.video?.size_bytes ?? v.size_bytes
  const seconds = v.duration_ms ? v.duration_ms / 1000 : duration
  const lines = [
    size != null && `Original file size · ${formatFileSize(size)}`,
    (metadata?.taken_at || clip.taken_at) && `Recorded · ${metadata?.taken_at || clip.taken_at}`,
    clip.modified_at && `Modified · ${new Date(clip.modified_at).toLocaleString()}`,
    seconds > 0 && `Duration · ${clock(seconds)}${seconds % 1 ? '.' + String(Math.floor(seconds * 1000) % 1000).padStart(3, '0') : ''}`,
    (metadata?.camera || clip.camera) && `Camera · ${metadata?.camera || clip.camera}`,
    v.width && v.height ? `Resolution · ${v.width} × ${v.height}` : resolution,
    v.rotation != null && `Rotation · ${v.rotation}°`,
    v.frame_rate && `Frame rate · ${Number(v.frame_rate.toFixed(2))} fps`,
    v.video_codec && `Video codec · ${v.video_codec.toUpperCase()}`,
    metadata?.hdr && 'Dynamic range · HDR',
    v.bitrate && `Bitrate · ${Number((v.bitrate / 1e6).toFixed(3))} Mbps`,
    v.audio_codec ? `Audio · ${v.audio_codec.toUpperCase()}${v.audio_channels ? ' · ' + v.audio_channels + ' ch' : ''}` : probed && 'Audio · None',
  ].filter(Boolean)

  return (
    <div className="clip-player">
      <video ref={element} playsInline loop aria-label={clip.name} onClick={togglePlay}
        onLoadedMetadata={({ currentTarget: player }) => {
          if (variant === 'original' && player.videoWidth) setResolution(`Resolution · ${player.videoWidth} × ${player.videoHeight}`)
        }}
        onTimeUpdate={e => setTime(e.currentTarget.currentTime)}
        onDurationChange={e => setDuration(Number.isFinite(e.currentTarget.duration) ? e.currentTarget.duration : 0)}
        onPlaying={() => { setPlaying(true); setState(s => s === 'paused' ? variant : s) }}
        onPause={() => setPlaying(false)} onEmptied={() => setPlaying(false)} />
      {info && <div className="clip-info"><strong>{clip.name}</strong>
        {lines.map((line, i) => <div key={i}>{line}</div>)}</div>}
      {state === 'preparing' && <div className="clip-notice" role="status">Preparing lightweight preview…</div>}
      {state === 'failed' && <div className="clip-notice" role="alert">
        {message} <button onClick={() => setAttempt(n => n + 1)}>Retry original</button>
        {proxyAvailable && <button onClick={() => void playback.current?.retry()}>Retry proxy</button>}
      </div>}
      {state === 'paused' && <button className="clip-notice" onClick={togglePlay}>▶ Play</button>}
      <div className="clip-controls" role="group" aria-label="Playback">
        <button onClick={togglePlay} title="Play or pause (Space)" aria-label={playing ? 'Pause' : 'Play'}>{playing ? 'Ⅱ' : '▶'}</button>
        <span>{clock(time)}</span>
        <input type="range" aria-label="Seek" aria-valuetext={clock(time)} min="0" max={duration} step="0.01"
          value={Math.min(time, duration)} disabled={!duration} onChange={e => seek(Number(e.target.value))} />
        <span>{clock(duration)}</span>
        <button onClick={toggleMute} title="Toggle sound (M)">{muted ? 'Unmute' : 'Mute'}</button>
        <select aria-label="Playback speed" value={speed} onChange={e => changeSpeed(Number(e.target.value))}>
          {speeds.map(value => <option key={value} value={value}>{value}×</option>)}
        </select>
        {variant === 'original' && proxyAvailable && <button disabled={state === 'preparing'} title="Switch to a lightweight preview"
          onClick={() => void playback.current?.lightweight()}>Original → Proxy</button>}
        {variant === 'proxy' && <button title="Return to original" onClick={() => setAttempt(n => n + 1)}>Proxy → Original</button>}
      </div>
    </div>
  )
}
