# Sorta

Sorta is a keyboard-driven photo and video culling app that runs on your computer. Open a shoot, sort photos into folders, compare similar frames, and export your picks. The Go executable serves the React interface in your browser. No account, upload, or database is required.

**Classifying a photo or video moves the original file.** Starring it marks a favorite without moving it. Sending a photo to **Disliked** keeps it on disk.

![Sorta Library showing ten liked photos grouped by Sony DSC-WX500 and ILCE-6400, with a Select All button beside each camera](docs/screenshots/library.jpg)

[Quick start](#quick-start) · [Videos](#videos) · [Cull](#cull) · [Library](#library) · [Compare](#compare) · [Export](#export) · [Shortcuts](#keyboard-shortcuts) · [Development](#development)

## Quick start

If you're building from source, follow the [build instructions](#development) first. Then run either command from the project directory.

```bash
./bin/sorta                        # Choose a folder in the browser
./bin/sorta ~/Pictures/my-trip     # Open a specific folder
```

Sorta opens [127.0.0.1:8080](http://127.0.0.1:8080) and prepares previews for the folder. It reads JPEG, PNG, WebP, HEIC, and HEIF images. Photos at the top level start in **Unclassified**. Sorta doesn't recursively import other subfolders.

To switch shoots, click the **folder name** just left of the fullscreen button. Hover to see the full path. Cancelling or choosing the same folder leaves your view intact.

Each running process has one active folder shared by all its tabs. Switching restores the destination folder's saved session and favorites. **Undo history clears when you switch folders or restart Sorta.**

## Videos

Use the **Photos / Videos** switch in the header. Both modes use the same category folders and decision keys. Each remembers its own place and has its own undo history. Video Library shows a still from about 10% into each clip and its duration when available. Click the still to play the clip with the same controls as Cull. Select or drag clips just as you would photos. Press `Esc` to return to your selection. In Posting, a green tick opens the matching video edit read-only.

When you enter **Videos**, Sorta checks the thumbnail cache and prepares missing stills for Unclassified and the five sorting folders. Choose **Browse anyway** to open your saved view immediately. Posted thumbnails load on demand. Thumbnail preparation never creates playback proxies.

Clips loop and start muted by default. Press `Space` to play or pause, `M` for sound, `Shift` + an arrow key to seek five seconds, `[` or `]` to adjust speed, and `I` to see clip details. Use **Original → Proxy** for a lighter playback copy.

Sorta lists MP4, MOV, M4V, MKV, AVI, WebM, MTS, M2TS and MXF files regardless of extension case. Playback depends on the codecs inside each file and your browser. A mixed folder remembers your last mode. Decisions, undo and reset apply to the active media type. Moving a video leaves same-named photo and RAW files alone. Compare, burst detection and export are photo-only.

### Video setup and troubleshooting

Browser-compatible originals can play and show Library stills without extra software. Sorta saves both browser-generated and FFmpeg thumbnails in the shoot’s `.sorta/cache/videos/thumbnail/` directory. Reopening Library, restarting Sorta, moving a clip or undoing a move reuses the saved still. Changing the source or clearing the cache prompts a fresh capture. For detailed metadata, wider codec support and proxies, install FFmpeg with FFprobe separately (on macOS with Homebrew, run `brew install ffmpeg`). Run `ffmpeg -version` and `ffprobe -version` in the terminal where you start Sorta. Restart Sorta after changing PATH. Check `GET /api/video/capabilities` for detected tools and encoders.

- If autoplay is blocked, click **Play**. Cull and Library always try the original first. If the browser cannot decode it, Sorta automatically requests a cached or newly generated proxy. You can also choose **Original → Proxy**. Conversion requires a working decoder, libx264 and AAC for audio. Damaged clips may remain unplayable.
- For missing posters, check for MJPEG support with `ffmpeg -encoders`. HDR previews require zscale and tonemap filters. Check originals for color accuracy and fine detail.
- If conversion fails, check available disk space and folder write permissions before retrying. Sorta limits cached proxies to 4 GiB by default. In Videos, open **Library → Tools → Video cache…** to see usage and clear inactive previews. Active streams stay available. Visible posters may regenerate as you browse. Keep `.sorta/meta.json` for sessions and favorites.

See [video processing](docs/video-processing.md) for cache management while Sorta is running and the full playback API.

## Cull

Use **Cull** for a first pass through Unclassified. Browse with `←` and `→`, or press a decision key to move the current photo and advance. The counts on the buttons show how many photos are in each destination.

![Cull showing a yellow flower in an oil lamp, the active folder, progress, and five classification buttons](docs/screenshots/cull.jpg)

| Key | Destination | Folder |
| --- | --- | --- |
| `U` | Unclassified, from Library or Compare | Top level of the active folder |
| `L` | Liked | `liked/` |
| `D` | Disliked | `disliked/` |
| `S` | Sharing | `sharing/` |
| `T` | Shortlisted | `shortlisted/` |
| `P` | Posting | `posting/` |

A matching Sony `.ARW` file moves with its photo. If either name is taken, Sorta chooses a common suffix for both files, including on undo. An unpaired photo also gets a suffix if its stem would match an unrelated RAW in the destination.

Undo checks the original and any recorded RAW against their filesystem identity, size and modification time. If a file is missing, changed or replaced, Sorta leaves the pair in place and continues with other items. The next Undo retries only the pending items. Restore the original files at their recorded locations before retrying.

Use real category directories because Sorta refuses moves through linked buckets. **Posted** is a separate archive managed in your file manager. Sorta can display photos in `posted/` but doesn't move them into or out of it.

Press `I` to see available EXIF details, including the camera, lens, exposure, and capture time. In Cull, the overlay closes when you advance.

<details>
<summary>View the EXIF overlay</summary>

![Cull with camera, focal length, aperture, shutter speed, ISO, and capture time displayed below a flower](docs/screenshots/cull-exif.jpg)

</details>

## Library

Choose a category at the top to browse its photos. Use **Starred** to narrow the grid to favorites, **Show names** to display filenames, or the magnifying glass to search by filename. If there are no matches in the current category, **Expand search** checks the others.

### Select photos by camera

Library and search results group photos by camera make and model. Each section starts expanded. Its heading stays visible as you scroll through the group. Photos without camera metadata appear under **Unknown device** at the end.

- Click a camera name to collapse or expand its section. Collapsing clears that section's selection.
- Click **Select All** beside a camera to add its photos to your selection. This opens the section if it's collapsed. **Deselect All** clears only that camera's photos.
- Use **Select All** in the toolbar to select across expanded groups in the current category. Selection respects Starred and filename search. Cross-category search results are for browsing.

![The DSC-WX500 section is collapsed and all five ILCE-6400 photos are selected, with available move destinations above the grid](docs/screenshots/selection.jpg)

To move photos, click a destination in the selection bar or drag the selection onto a category card. Sorta asks for confirmation before moving multiple photos. **Undo** reverses a bulk move as one operation.

### Track edits in Posting

Keep originals in `posting/` and save finished edits in `posted/`. Open **Posting** to see the pending count, progress bar, and percentage posted just above the camera groups. Switch between **All**, **Pending**, and **Posted**. A green tick at the bottom right of a thumbnail means Sorta found an edit. Hover over the tick to see its filename. Click the tick to compare the original on the left with the posted edit on the right. Double-click either photo to zoom, then drag to pan. Press `Esc` or click **Close** to return to your selection.

Sorta matches filenames within the active media type, ignoring capitalization and the final extension. For example, `DSC001.JPG` matches `dsc001.png` but not `DSC001-Edit.jpg`. Multiple edits of one original count once. The separate **Posted** category shows every image in the archive.

Sorta checks again when you open Posting or return to the browser. Use the refresh button to check immediately. Matching only reads filenames and never moves files.

### Inspect a photo

Click a thumbnail to open the viewer. Use the arrow keys to browse, `*` to toggle a favorite, or `Esc` to return to the grid. While the viewer is open, decision keys apply to the displayed photo even if you selected several in the grid.

<details>
<summary>View a photo in Library</summary>

![A starred photo of flower garlands open in the Library viewer with move and inspection controls](docs/screenshots/library-viewer.jpg)

</details>

## Compare

Select **two to four photos** in Library and click **Compare**. Click a frame or press `←` or `→` to change focus. The outlined frame receives the next move. Double-click a frame or choose **Open larger** to inspect it.

![Three flower arrangements side by side in Compare, with the middle frame outlined](docs/screenshots/compare.jpg)

For a sequence of rapid shots, choose **Tools → Detect bursts**. Sorta groups three or more frames when consecutive capture times are at most one second apart. **Keep** moves the chosen frame to Liked and the rest of its burst to Disliked. This action is hidden when a group shows only part of the burst.

## Export

Open **Liked**, **Shortlisted**, **Posting**, or **Sharing**, then choose **Tools → Export**. Choose **Selected photos** to export only your picks, or **All photos** to export the entire category. The menu also offers JSON filename lists.

Choose **Original quality** for exact copies or **Compress to ≤15MB** for JPEG copies. Enter a destination folder and confirm the count. Sorta creates batches of up to 30 photos in `batch-001/`, `batch-002/`, and so on. The source files stay in place.

![Export Selected Photos dialog showing five selected photos, two quality options, and a destination folder](docs/screenshots/export.jpg)

## Keyboard shortcuts

Use the [decision keys](#cull) in Cull, Library, and Compare. In the Library grid, a move applies to the selection, or to the focused photo if nothing is selected.

| Input | Action |
| --- | --- |
| `←` / `→` | Browse in Cull or the viewer, or change focus in Compare |
| `Backspace`, `⌘Z` or `Ctrl+Z` | Undo the last move in Cull or Library |
| `*` | Star or unstar an open photo |
| `I` / `O` | Toggle EXIF / reveal the open photo in the file manager |
| `F` / hold `Esc` | Toggle fullscreen in Cull or Library / exit fullscreen |
| `Space` / `Enter` | Toggle selection / open the focused Library thumbnail |
| `⌘` or `Ctrl` + click | Toggle an individual thumbnail |
| `Shift` + click | Add a range to the selection |
| `Option` or `Alt` + click | Toggle a row in the Library grid |
| `⌘A` or `Ctrl+A` | Select all visible photos in the Library grid |

## Local storage

The category folders hold the photos. Sorta saves session position, favorites, and preview status in `.sorta/meta.json` under the active folder. It can regenerate the JPEG previews in `.sorta/cache/`.

**Tools → Reset all to Unclassified** moves photos from all five classification folders back to the top level. It leaves Posted alone.

## Development

Build with Go 1.25.4 or newer, Node.js, and npm. Preview generation uses `sips` on macOS and ImageMagick's `magick` command on other platforms. HEIC support depends on the installed image converters.

```bash
npm ci --prefix web
./scripts/build.sh
go test ./...
```

The build script compiles the frontend, embeds it in the Go executable, and writes `bin/sorta`. For live UI development, start the API and Vite in separate terminals from the repository root.

```bash
# Terminal 1
go run ./cmd/sorta -no-open ~/Pictures/my-trip
```

```bash
# Terminal 2
npm run dev --prefix web
```

Open [localhost:5173](http://localhost:5173). Vite proxies `/api` and `/photos` to the Go server on port 8080.

<details>
<summary>Local HTTP API</summary>

Read `GET /api/config` first. Send its `directoryId` as the `X-Sorta-Directory` header on subsequent API calls. A stale ID returns `409 DIRECTORY_CHANGED`. Refresh the configuration and discard the old view before issuing further actions.

For browsing, sessions, favorites, reveal, classification, undo and reset, append `?kind=video` to work with clips. Omitting `kind` defaults to `photo`. Other values return HTTP 400. Use `GET /api/session?startup=1` to resolve the initial mode and `PUT /api/session?kind=video&activate=1` to remember a switch. See the [video routes](docs/video-processing.md#request-flow) for range streaming, preparation, status and cache cleanup.

Include `rev` from the video listing on single-clip action and move requests. For `POST /api/photos/move-bulk?kind=video`, include each clip’s `revision` with its `filename` and `from` bucket. Missing revisions return HTTP 400. A stale selection returns HTTP 409 before any files move. Changes detected during a batch appear in its per-file results. Photo requests keep their existing format.

Undo returns HTTP 200 with `count` and `photos` for restored files. Check `failures` for pending entries with a filename, bucket and error code. Partial undo sets `success` to false. Successful mutations may omit `stats` if scanning fails after a move. Refresh counts with `GET /api/stats` and keep the move result.

| Operation | Routes |
| --- | --- |
| Choose or set a folder | `POST /api/config/choose`, `PUT /api/config` |
| Browse | `GET /api/photos`, `GET /api/library/{bucket}`, `GET /api/posting-status`, `GET /api/stats` |
| Previews | `GET /photos/{filename}`, `GET /photos/{bucket}/{filename}` with optional `?size=thumb` |
| Inspect | `GET /api/photos/{filename}/exif`, `POST /api/photos/{filename}/reveal` |
| Session and favorites | `GET` or `PUT /api/session`, `GET /api/favorites`, `PUT /api/photos/{filename}/star` |
| Classify or move | `POST /api/photos/{filename}/action`, `POST /api/photos/move`, `POST /api/photos/move-bulk` |
| Bursts | `POST /api/library/{bucket}/detect-bursts`, `POST /api/photos/{filename}/burst-keep` |
| Undo, reset, export | `POST /api/undo`, `POST /api/photos/reset-unclassified`, `POST /api/export` |

Bucket names are `root`, `liked`, `shortlisted`, `posting`, `sharing`, `disliked`, and `posted`.

</details>
