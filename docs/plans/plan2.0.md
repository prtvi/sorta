# Sorta 2.0 — Video culling and Library

**Status** Phases 1–5 implemented and locally verified. Phase 6 hardening is underway. Release remains gated on the open verification items.

## 1. Release scope

Extend the existing Go server and React interface incrementally. A shoot remains one local folder. The same classification operations and keyboard shortcuts work for photos and videos. Original file contents must survive every preview, classification and undo operation unchanged.

| Approved decision | Required behavior |
| --- | --- |
| Smart playback | Try compatible originals directly. Generate reusable proxies on demand for incompatible or demanding clips. |
| Playback defaults | Autoplay muted and loop. Remember deliberate mute changes and handle browser autoplay restrictions. |
| Dependencies | Users install FFmpeg and FFprobe separately. Keep photo workflows available without them. |
| Compare | Hide Compare in Videos. Preserve photo Compare and burst tools. |
| Media switch | Offer only Photos and Videos in a top-right segmented control near the folder and fullscreen controls. |

Keep video editing, trimming, export, hover scrubbing, synchronized comparison, hardware acceleration and bundled binaries outside 2.0. Treat frame stepping as a follow-up pending accurate seeking tests.

## 2. User workflow and invariants

1. Open a folder using the existing CLI or folder picker. Discover media at the top level and inside each known bucket, without recursive import.
2. If only one kind exists anywhere in the shoot, select it on first load. Otherwise restore the last kind, defaulting to Photos for new or empty shoots. Keep both choices accessible. Never auto-switch when the last unclassified item moves.
3. Restore the current kind's Cull or Library position. Show video filenames immediately while metadata and posters arrive. No video preparation may block Photos.
4. Classify the original into the existing shared directories. Returning to Unclassified moves it back to the root.
5. Switching kind stops playback, clears transient selection and restores the other kind's view. Switching folders keeps the current process-wide folder semantics and clears undo history.

| Location | Behavior in both modes |
| --- | --- |
| Shoot root | Unclassified queue |
| liked/, disliked/, sharing/, shortlisted/, posting/ | Shared destinations for original files |
| posted/ | Read-only archive managed outside Sorta |
| .sorta/ | Private metadata and regenerable cache, excluded from discovery |

**Critical fixture** Keep IMG_001.JPG, IMG_001.ARW and IMG_001.MOV together. Moving the MOV must leave both photo files in place. Moving the JPG must take its ARW and leave the MOV alone. Repeat for bulk move, reset and undo. An edited MOV must never mark a JPG as posted.

## 3. Phase 1 — Discovery, state and file operations

### 3.1 Establish the baseline

- [x] Run the existing Go tests and web build. Record any pre-existing failures and capture a representative legacy .sorta/meta.json fixture.
- [x] Trace all image-only checks in scanner, filesystem, handlers, warmup, favorites, burst detection, posting matching and export. Separate shared file operations from photo processing before enabling video mutations.
- [x] Add temporary-directory fixtures for empty, photo-only, video-only and mixed shoots, including files present only in classified folders.

### 3.2 Model and scan

- [x] In internal/models and web/src/api.ts add a media kind with wire values `photo` and `video`. Keep existing name, URL, camera and capture-time fields. Introduce optional video details for duration in milliseconds, display dimensions, rotation, frame rate, codecs, bitrate, audio channels and byte size. Leave unavailable values absent.
- [x] Keep existing photo responses compatible. Use a shared item representation or adapter at the listing boundary. Avoid a project-wide rename of Photo and PhotoAction.
- [x] In internal/scanner classify extensions case-insensitively. Start with .mp4, .mov, .m4v, .mkv, .avi, .webm, .mts, .m2ts and .mxf. Treat these as candidates. Probe for a real video stream, excluding attached cover art.
- [x] Keep photo EXIF and burst processing exclusive to photos. List videos without waiting for external processes. For videos use capture time when available, then modification time and filename as deterministic fallbacks. Freeze the active queue order during enrichment and apply updated ordering on refresh while preserving the selected filename.
- [x] Keep unreadable candidates visible with a useful error and manual navigation. Never automatically classify a failed clip.

### 3.3 API and state contract

Incremental contract using the existing route names. Omitted kind means photo for legacy operations. Reject unknown values. Bind requests to the selected folder using the existing directory lifecycle and discard late responses after switches.

| Surface | Planned change |
| --- | --- |
| GET /api/photos, /api/library/{bucket}, /api/stats | Filter by kind before ordering, grouping, counting or computing media-specific sizes. |
| GET /api/posting-status | Filter both sides by kind before matching case-insensitive filename stems. |
| GET /api/favorites, PUT /api/photos/{filename}/star | Keep full filenames including extension as favorite keys. Filter displayed results by kind. |
| POST action, move, move-bulk, reset-unclassified, undo | Pass kind explicitly from the UI. Validate source kind server-side and return matching stats. |
| GET and PUT /api/session | Read and update one kind's view at a time. Return the last active kind on startup. |
| Photo preview, EXIF, burst and export routes | Retain image-only validation, including directory-wide export and warmup. |

- [x] Keep the legacy session fields for Photos. Add optional video session and last active kind fields in internal/meta. Keep view mode separate from media kind. Store last filename and bucket independently for each kind. Resume at the first valid item if the saved file disappeared.
- [x] Update only the intended fields through meta.Update. Preserve favorites, warmup fingerprints, backups and corrupt-file protections. Prevent a delayed save from changing the active kind after a switch. Test migration and restart.
- [x] Keep media filtering per request so separate tabs can display different kinds. Keep last-used kind as a resume preference only. Cancel stale fetches and scope frontend caches by folder, kind and bucket.

### 3.4 Move safety

- [x] In internal/filesystem guard findARWCompanion with the photo predicate. Preserve collision-safe renaming. Carry the actual destination filename through responses, favorite updates, cache association and undo.
- [x] Validate every bulk source before starting. Reject mixed-kind requests and all moves into or out of Posted. Preserve existing partial-failure reporting and record only successful moves for undo.
- [x] Use separate in-memory undo stacks per kind so Undo always affects visible media. Keep bulk actions grouped. Clear both stacks on restart or folder switch.
- [x] Scope Reset to the active kind across the five movable directories. Name the kind and count in the confirmation. Leave Posted and the other kind untouched.
- [x] Audit bucket size labels. Distinguish filtered media totals from physical directory usage, which may include sidecars and other media.

**Exit check** API tests demonstrate independent lists, counts, progress, favorites, reset and undo in one shared folder. Legacy photo requests still pass.

## 4. Phase 2 — Video processing and delivery

### 4.1 Tool detection and metadata

- [x] Create internal/video with an injectable command runner. Detect ffmpeg and ffprobe on PATH, check versions and required encoders, and expose availability through GET /api/video/capabilities. Allow a recheck after installation.
- [x] Invoke tools with argument arrays, local validated input paths, bounded output, timeouts and cancellation. Restrict media input to local files and prevent external resource loading. Never accept arbitrary command options or cache paths from clients.
- [x] Parse FFprobe JSON once per source revision. Prefer the main video stream and optional first audio track. Handle missing tags, fractional rates, variable frame rates, rotation, missing audio and invalid durations. Use display orientation for layout.
- [x] When tools are missing, show installation guidance in Videos. Keep discovery and direct playback available where possible. Explain which features are unavailable and leave Photos unaffected.

### 4.2 Cache and scheduling

- [x] Preserve the current photo cache. Place video metadata, JPEG posters and MP4 proxies under .sorta/cache/videos/ in separate subdirectories.
- [x] Key artifacts by stable source identity, size, modification time and processing profile version. Use filesystem identity where available and a path-based fallback with explicit remapping on moves. Never rely on filename stem alone. Invalidate replaced sources and verify the revision again before publishing.
- [x] Write temporary files and atomically publish successful outputs. Deduplicate concurrent jobs for each artifact. Clean abandoned temporary files and cancel obsolete jobs on folder changes. Coordinate moves with active readers and retry against the new location where needed.
- [x] Start with one transcode at a time and a small bounded probe/poster pool. Prioritize current playback, visible cards, the next two Cull items, then remaining posters. Background prefetch may probe and fetch posters but must never transcode the full shoot.
- [x] Extract a JPEG near 10% of duration with a maximum 480px long edge. Fall back to a decodable frame for very short clips, failed seeks or blank frames. Use a placeholder on failure.
- [x] Track proxy disk usage, evict least recently used inactive proxies under a configurable internal budget and provide a video-cache clear action with a size estimate. Choose the initial budget after measuring sample shoots. Never remove originals, active streams, metadata state or photo previews.

### 4.3 Playback negotiation

1. Always try direct browser playback first, regardless of container or codec hints. Provide an explicit lightweight playback option for demanding clips.
2. On unsupported format or decode failure, request a proxy once. Distinguish autoplay denial, network interruption and missing files from decoder errors. Avoid repeated fallback loops.
3. Generate an MP4 with H.264 video, yuv420p, optional AAC audio and fast-start metadata. Fit within 1280 × 720 or its portrait equivalent, preserving aspect ratio and even dimensions without upscaling. Apply rotation once. Verify HDR appearance and document any limitations.
4. Show preparation status without blocking navigation. Resume at the previous playback time where possible. Offer retry and Reveal on failure. Never modify or replace the source.

### 4.4 Video endpoints

| Method and path | Purpose |
| --- | --- |
| GET /api/video/{bucket}/{filename}/metadata | Cached details and preparation state |
| GET /api/video/{bucket}/{filename}/thumbnail | Cached poster or pending response |
| GET /api/video/{bucket}/{filename}/stream | Original or ready proxy selected by a validated variant |
| POST /api/video/{bucket}/{filename}/proxy | Idempotent request to prepare a playback proxy |
| GET /api/video/status | Batched status for visible items and queued work |

- [x] Reuse validated bucket and filename resolution, including root. Reject traversal, symlink escapes, unsupported kinds and cache access through original-file routes.
- [x] Serve seekable files using Go HTTP range handling. Test HEAD, full responses, partial content, invalid ranges and client disconnects. Include revision-aware URLs to prevent stale playback.
- [x] Return explicit pending, ready and failed states. Poll only while needed with backoff. Assign the poster URL once ready so pending JSON never reaches an image element.

**Exit check** A compatible MP4 seeks without generating a proxy. An incompatible clip generates one reusable proxy. A broken clip cannot stall the queue. A move and undo reuse valid artifacts.

## 5. Phase 3 — Mode switch and Cull

- [x] Add an accessible Photos / Videos segmented control in web/src/App.tsx. Retain folder and fullscreen controls on narrow screens. Hide Compare, photo export, burst actions and EXIF-specific controls in Videos.
- [x] Keep the existing image viewer and ThumbWarmupScreen on the photo path. Add a reusable VideoPlayer.tsx for Cull and the Library viewer. Keep classification controls and progress shared.
- [x] On mode changes save the current position, stop and detach the player, cancel pending playback requests, clear selection and close overlays. Restore the target view. When entering Videos from photo Compare use the saved video view or Cull.
- [x] Start each new clip at zero, muted by default, looping and autoplaying. Remember mute preference locally. If autoplay is blocked, show Play. Preserve fullscreen on advance and prevent previous audio from leaking.
- [x] Add timeline scrubbing, elapsed and total time, play/pause, mute and speed controls. Show original/proxy status. Provide a metadata overlay with camera, capture time, resolution, duration, frame rate, codecs, bitrate and file size when available.
- [x] Stop playback before moving a file. Advance only after the server confirms success. On failure keep the current item and offer retry. Guard against key repeats and stale callbacks classifying the next item.

| Key in video viewer | Action |
| --- | --- |
| Left / Right | Previous / next clip |
| Shift + Left / Right | Seek five seconds, clamped to available duration |
| Space | Play or pause |
| M | Toggle mute |
| [ / ] | Decrease or increase playback speed |
| I | Show or hide video details |
| L / D / S / T / P | Existing classification destinations |
| U | Return to Unclassified where allowed in Library |

Route shortcuts through the existing keyboard hook. Respect typing targets, dialogs and focused player controls. Preserve Space for grid selection and Enter for opening the focused item. Test both keyboard and pointer use.

**Exit check** Cull ten clips using only the keyboard, switch to Photos and back, then restart. The correct item resumes and no hidden player continues running.

## 6. Phase 4 — Library and Posting

- [x] Extend LibraryView.tsx and justified layout inputs with display aspect ratio, poster, duration badge, play indicator and existing star control. Reserve space while dimensions load and preserve scroll position.
- [x] Reuse camera groups, Unknown device fallback, filename search, expanded search, Starred, group collapse, Select All, drag-and-drop, confirmation and bulk undo. Scope expanded search and selection to the active kind.
- [x] Mount one player in the open viewer. Grid cards use static posters only. Preserve selection and scroll position on close.
- [x] Compute Posting progress using video-only stem matches against Posted. Count each original once. Keep All, Pending and Posted filters, refresh and edit filename hints. Open the matched video read-only in the viewer without entering Compare.
- [x] Update labels, tooltips, empty states, confirmation text and error messages for the current media kind.

**Exit check** In a mixed shoot, every visible count, search result, selected item and move agrees with the toggle. Posted stays read-only. The photo edit comparison still works.

## 7. Phase 5 — Verification and release

[Local verification results and remaining browser and camera checks](../video-verification.md)

| Area | Required evidence |
| --- | --- |
| Go unit tests | Table-driven extension, probe parsing, rotation, ordering, session migration, cache invalidation and same-stem companion tests |
| Server integration | Kind validation, bucket isolation, bulk failure, undo, reset, Posted protections, range requests and directory switching during processing |
| Processing | Fake runner for deterministic failures and cancellations. Optional real FFmpeg tests using small generated temporary fixtures. |
| Browser walkthrough | Direct and proxy playback, autoplay denial, mute persistence, seeking, fullscreen, focus, mode switching and two tabs |
| Representative footage | H.264 MP4, HEVC MOV, portrait phone clip, silent clip, short clip, 4K high-frame-rate footage, HDR, damaged file and uppercase extensions |
| Resource limits | Large mixed shoot, cold and warm opens, low disk space, tool absence, interrupted jobs, rapid navigation and repeated folder switches |
| Photo regression | Existing warmup, HEIC, EXIF, RAW pairing, bursts, Compare, edit matching, export and legacy metadata |

- [x] Run `go test ./...`, `go test -race ./...` and `npm run build` from web for the frontend build. Exercise the packaged executable using scripts/build.sh.
- [x] Compare photo-only startup against the baseline. Record cold and warm time to first playable clip, seek responsiveness, peak memory, CPU and cache size on a documented test machine. Verify zero automatic full-folder transcodes and no repeated conversion for unchanged cached sources.
- [x] Compare original file contents before and after processing, moves and undo. Verify recovery after restarting mid-transcode and reopening the same folder.
- [x] Update README.md with installation and capability checks, supported candidate formats, shared directory behavior, shortcuts, cache cleanup, troubleshooting and video limitations. Document API changes.
- [ ] Release only after all phase exit checks pass and any browser or codec limitations are documented.

## 8. Phase 6 — Hardening and release readiness

### 6.1 File safety
- [x] Reject linked classification directories on either side of moves and undo. Keep supported photo links and avoid replacing dangling links.
- [x] Choose a shared free stem for a photo and its RAW companion before moving either file, including during undo. Cover conflicts and partial failure.
- [x] Verify the identity, size and modification time of the moved original and recorded RAW before undo. Leave missing or replaced files untouched.
- [x] Reserve stems occupied by unrelated ARWs even for unpaired photos, on both move and undo.

### 6.2 Consistent mutation results
- [x] Return committed move results even when the subsequent stats scan fails. Refresh counts separately and reconcile favorites after collision renames, reset and undo.
- [x] Report individual undo failures alongside restored items. Refresh the affected views and retain only failed records for retry.
- [x] Send the displayed revision for each video in a bulk move and validate the selection before moving any clip. Preserve the existing photo API.

### 6.3 Cache and recovery
- [x] Add a Videos-only cache usage and clear action with confirmation. Preserve active streams, photo data and originals.
- [x] Recover failed poster and metadata jobs after tool installation. Recheck current and visible previews without starting folder-wide transcodes.
- [ ] Revisit the default proxy budget after measurements on larger camera shoots.

### 6.4 Library
- [x] Prioritize posters in and near the current viewport, including after scrolling or searching.
- [x] Offer retry for a failed single video move without moving a different selection.

### 6.5 Verification

[Local test results and reproduction instructions](../video-verification.md#phase-6-regression-checks)
- [x] Add a reproducible [browser smoke test](../../scripts/smoke-media.cjs) on disposable media. Rerun Go, race, web and packaged photo/video checks.
- [ ] Verify real phone footage, Safari, Firefox, audio, hardware decode and HDR on target devices before distribution.

**Exit check** Normal photo workflows still pass. Collision, failed processing and recovery tests preserve originals and never redirect a move outside the shoot.

## 9. Suggested change sequence

Land each phase with its tests. Keep the public toggle hidden until the shared file-safety checks, player and Library paths are ready together.

1. Baseline fixtures, media types and filtered discovery.
2. Session compatibility, kind-aware operations, RAW guards and undo.
3. Tool detection, metadata, posters and cache lifecycle.
4. Range streaming, proxy generation and fallback handling.
5. Mode switch, player and Cull integration.
6. Library, Posting, end-to-end verification and release documentation.
7. File safety, recovery, Library hardening and reproducible release checks.
