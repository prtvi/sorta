# Phase 5 verification

Local packaged build compared with the photo-only revision `d5ef793`. No release was published. The results below describe one run per condition and are useful for spotting large regressions. Small differences are within the uncertainty of this check.

The Chrome smoke test now checks video startup with and without FFmpeg, including cached thumbnail reuse, skipping to Library, exclusion of Posted and absence of proxy generation during warmup. The Phase 5 timings below predate thumbnail warmup and exclude its cost.

## Environment and method

- macOS 13.7.8, Intel i5-7360U, four logical CPUs, 8 GiB RAM. Go 1.25.4, Node 22.19, headless Chrome 159.0.8154.113 via Playwright. GPU, accelerated video decoding and audio output disabled. FFmpeg N-92718 and FFprobe N-109856 were supplied on the test PATH.
- Build each revision with `./scripts/build.sh` (includes `npm run build` in web). Start `bin/sorta -no-open -addr 127.0.0.1:0 <shoot>`. Open a fresh browser context at the printed URL. Cold means no Sorta preview cache. Warm means a new process on the same cached folder. OS caches were left alone.
- For each photo run use a separate shoot with 300 copies of the same 17,013-byte JPEG. For Videos use 300 JPEGs, 700 short silent MP4s, one 12-second 640 × 360 H.264/AAC MP4 and one second of 3840 × 2160 HEVC MOV at 60 fps. Save Videos as the initial mode with the 12-second clip selected.
- Time navigation to a decoded viewer image or advancing video clock. Measure Shift + Right to a completed five-second seek with a decoded frame. Sample Sorta and direct children with ps every 150 ms through 1.8 seconds after interaction. CPU and RSS are sampled peaks, excluding Chrome. CPU can exceed 100% across cores. Cache totals are logical file bytes under .sorta/cache.

| Build and mode | Cache | First image or playback | Seek | CPU | RSS (KiB) | Cache bytes |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| Baseline Photos | Cold | 67,351 ms | — | 180.4% | 263,380 | 44,696,700 |
| Current Photos | Cold | 66,731 ms | — | 183.8% | 233,912 | 44,696,700 |
| Baseline Photos | Warm | 572 ms | — | 24.2% | 14,076 | 44,696,700 |
| Current Photos | Warm | 544 ms | — | 22.8% | 13,740 | 44,696,700 |
| Current Videos | Cold | 1,342 ms | 119 ms | 19.0% | 24,548 | 16,267 |
| Current Videos | Warm | 594 ms | 112 ms | 38.7% | 12,432 | 16,267 |

All six opens produced zero proxies. Photo warmup generated the same 600 previews in each build. Repeated synthetic files exercise listing and scheduling but do not predict throughput for a varied camera shoot.

## Verification results

- Both `go test -count=1 ./...` and `go test -race -count=1 ./...` passed. The verbose run recorded 100 passing top-level tests. Coverage includes media filtering, RAW companions, legacy sessions, EXIF, bursts, export, undo, partial bulk failures, reset, Posted protections, streams, job cancellation, retry and cache reuse. Real FFmpeg tests passed for conversion, rotation and HDR. Disk exhaustion was simulated by returning ENOSPC after writing partial output.
- The macOS HEIC fixture generator failed with sips error 13, so that Go test skipped. With both video tools absent from PATH, the packaged photo viewer decoded a disposable copy of the system HEIC wallpaper at 2048 pixels wide. Capability guidance and direct MP4 playback also worked without video tools.
- Chrome passed direct and explicit proxy playback, simulated autoplay denial followed by Play, mute persistence on reload, focus in the speed selector, fullscreen, rapid navigation and two tabs in different modes. Original bytes matched before classification, in Liked and after undo.
- The mixed Library walkthrough covered static posters, a damaged clip, rotated MOV, grouping, search, selection, bulk moves, drag, reset, undo, scroll restoration and read-only matched edits. Photo Compare and photo edit matching still worked.
- During HEVC conversion, terminate Sorta with SIGTERM after a proxy work file appears. The process exited with no partial proxy. Restart and switch away and back twice during preparation. Both switches removed work files. A subsequent request completed an 87,151-byte proxy. Restarting and requesting it again left its modification time unchanged. The original names and SHA-256 checksums across all 1,002 files matched before and after processing.

## Release boundaries

This run used generated video fixtures including simulated phone rotation. Real phone metadata, HDR display fidelity, audible sound, hardware decode, Safari and Firefox remain unverified. Browser codec support and installed FFmpeg filters vary. SIGKILL and power loss bypass shutdown cleanup. Stale temporary files are excluded from playback and cleaned on later use after a day. Check representative camera originals on target browsers before wider distribution.

## Phase 6 regression checks

Run these checks from the repository root with Go, Node, Chrome, FFmpeg (including libx264) and FFprobe installed. The browser check uses Playwright Core as a test-only dependency. Set CHROME_PATH if Chrome is outside its usual location.

```sh
go test -count=1 ./...
go test -race -count=1 ./...
./scripts/build.sh
tools=$(mktemp -d)
npm install --prefix "$tools" playwright-core
NODE_PATH="$tools/node_modules" node scripts/smoke-media.cjs
SORTA_TEST_NO_VIDEO_TOOLS=1 NODE_PATH="$tools/node_modules" node scripts/smoke-media.cjs
```

The second run hides FFmpeg and FFprobe from Sorta while keeping them available to generate fixtures. With tools available, the test simulates a browser decode failure and verifies one proxy request, then reopens the same clip and verifies original playback. Both runs check a blue frame around 10% of an otherwise red clip, reopen Library and verify that both cached JPEG modification times stay unchanged with zero additional browser captures, then open a clip and verify muted, looping playback. The Go cache integration test starts a fresh server on the same shoot, checks the exact saved JPEG through a move and undo, and rejects a stale write after the source changes.

The script generates a disposable shoot, verifies photo selection and the Compare control, starts video playback, clears inactive video previews, rejects a stale video batch, retries a partial undo, simulates a failed Library move and checks a photo and RAW move together and return on undo. It compares the originals byte for byte and checks photo previews remain present. The server listens on a random loopback port. No existing shoot is required.

Additional Go cases cover linked buckets, RAW collision suffixes, unpaired photos next to unrelated RAW files, missing companions, unavailable statistics after successful moves, stale bulk selections and dependency recovery. Undo tests replace JPEG, MOV and ARW files with different files of the same size and modification time, then put the originals back and retry. Photo and video partial undo tests check the restored items and pending failures separately.

The local Go and race suites, packaged build and Chrome smoke test passed. In an additional 120-clip test, missing tools initially produced unavailable posters. After FFmpeg and FFprobe became available on the running process’s PATH, **Recheck** restored posters. Scrolling to the bottom issued visible-priority requests for the final rows. The mixed Library walkthrough passed again, including bulk undo, selection, drag and drop, Posting, photo edit comparison and scoped reset. The packaged viewer also decoded the HEIC fixture and played a compatible original without video tools.

The 4 GiB proxy budget remains provisional pending measurements on large real camera shoots. The browser and hardware limitations above still apply.
