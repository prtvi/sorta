// Run after scripts/build.sh with playwright-core, Chrome and FFmpeg available.
// Uses only a freshly generated temporary shoot.
const assert = require('node:assert/strict')
const { spawn, execFileSync } = require('node:child_process')
const { once } = require('node:events')
const fs = require('node:fs')
const os = require('node:os')
const path = require('node:path')
const { chromium } = require('playwright-core')

async function smoke() {
  const root = fs.mkdtempSync(path.join(os.tmpdir(), 'sorta-smoke-'))
  const file = name => path.join(root, name)
  const generate = (...args) => execFileSync('ffmpeg', ['-v', 'error', '-f', 'lavfi', '-i',
    'testsrc2=size=320x180:rate=24', ...args], { cwd: root })
  let server, browser
  try {
    generate('-frames:v', '1', 'a.jpg')
    // Only the frames around 10% are blue. A first-frame or midpoint poster is red.
    generate('-t', '2', '-vf', "drawbox=color=red:t=fill,drawbox=color=blue:t=fill:enable='between(t,0.15,0.26)'",
      '-c:v', 'libx264', '-metadata', 'creation_time=2024-05-06T12:30:00Z', 'a.MP4')
    fs.copyFileSync(file('a.jpg'), file('b.jpg'))
    fs.copyFileSync(file('a.MP4'), file('b.MP4'))
    fs.writeFileSync(file('a.ARW'), 'sidecar')
    const originals = new Map(fs.readdirSync(root).map(name => [name, fs.readFileSync(file(name))]))
    const checkOriginals = () => {
      for (const [name, data] of originals) assert.deepEqual(fs.readFileSync(file(name)), data)
    }
    for (const bucket of ['shortlisted', 'posted']) {
      fs.mkdirSync(file(bucket))
      fs.copyFileSync(file('a.MP4'), file(bucket + '/other.mp4'))
    }
    const noTools = process.env.SORTA_TEST_NO_VIDEO_TOOLS === '1'
    // Keep the photo preview tools available even when hiding the video tools.
    const imageTools = file('image-tools')
    if (noTools) {
      fs.mkdirSync(imageTools)
      for (const tool of ['sips', 'magick', 'convert']) {
        const program = process.env.PATH.split(path.delimiter).map(dir => path.resolve(dir, tool)).find(fs.existsSync)
        if (program) fs.symlinkSync(program, path.join(imageTools, tool))
      }
    }
    server = spawn(path.resolve(__dirname, '../bin/sorta'), ['-no-open', '-addr', '127.0.0.1:0', root], {
      env: noTools ? { ...process.env, PATH: imageTools } : process.env,
    })
    const url = await new Promise((resolve, reject) => {
      server.once('error', reject)
      server.once('exit', code => reject(Error('Server exited with code ' + code)))
      server.stderr.on('data', data => {
        const match = String(data).match(/http:\/\/127\.0\.0\.1:\d+/)
        if (match) resolve(match[0])
      })
    })
    browser = await chromium.launch({
      ...(process.env.CHROME_PATH ? { executablePath: process.env.CHROME_PATH } : { channel: 'chrome' }),
      args: ['--disable-accelerated-video-decode', '--disable-gpu', '--disable-audio-output'],
    })
    const page = await browser.newPage()
    const errors = []
    page.on('pageerror', err => errors.push(err.message))
    page.setDefaultTimeout(20000)
    const button = name => page.getByRole('button', { name, exact: true }).first()
    const tile = name => page.locator('.photo-tile[title="' + name + '"]')
    await page.goto(url)
    await page.waitForFunction(() => document.querySelector('img.viewer-img')?.naturalWidth > 0)
    await button('Library').click()
    const modifier = process.platform === 'darwin' ? 'Meta' : 'Control'
    for (const name of ['a.jpg', 'b.jpg']) await tile(name).click({ modifiers: [modifier] })
    await button('Compare').waitFor()
    assert.equal(await page.locator('video').count(), 0)
    const previews = fs.readdirSync(file('.sorta/cache')).filter(name => name.endsWith('.jpg'))
    assert(previews.length > 0)

    let proxyRequests = 0
    page.on('request', req => {
      if (req.method() === 'POST' && new URL(req.url()).pathname.endsWith('/proxy')) proxyRequests++
    })
    // A pessimistic container hint must never skip a working original.
    await page.evaluate(() => { HTMLMediaElement.prototype.canPlayType = () => '' })
    const posterDir = file('.sorta/cache/videos/thumbnail')
    assert(!fs.existsSync(posterDir), 'Photos must not prepare video thumbnails')
    // Hold the first batch so even tiny fixtures reliably show startup progress.
    let release
    const gate = new Promise(resolve => { release = resolve })
    await page.route('**/api/video/status?*', async route => {
      await gate
      await route.continue()
    }, { times: 1 })
    await button('Videos').click()
    await page.getByText('Preparing video thumbnails').waitFor()
    await page.getByText('3 videos', { exact: true }).waitFor()
    await button('Browse anyway').waitFor()
    assert.equal(await page.locator('video').count(), 0)
    release()
    await page.waitForFunction(() => document.querySelector('video')?.currentTime > 0)
    assert.equal(fs.readdirSync(posterDir).filter(n => n.endsWith('.jpg')).length, 3)
    assert.equal(proxyRequests, 0)
    async function checkVideoInfo() {
      await page.keyboard.press('i')
      const info = page.locator('.clip-info')
      await info.waitFor()
      const name = await info.locator('strong').innerText()
      const kb = Number((originals.get(name).length / 1000).toFixed(2))
      assert.equal(await info.locator('div').first().innerText(), `Original file size · ${kb} KB`)
      await info.getByText(/^Modified · /).waitFor()
      await info.getByText('Duration · 00:02', { exact: true }).waitFor()
      await info.getByText('Resolution · 320 × 180').waitFor()
      if (!noTools) {
        await info.getByText('Recorded · 2024-05-06 12:30:00').waitFor()
        await info.getByText('Video codec · H264').waitFor()
        await info.getByText('Frame rate · 24 fps').waitFor()
      }
      await page.keyboard.press('i')
      await info.waitFor({ state: 'hidden' })
    }
    await button('Original → Proxy').waitFor({ state: noTools ? 'detached' : 'visible' })
    await checkVideoInfo()
    assert.equal(await button('Recheck').count(), 0)
    assert.equal(await page.getByText(/Install FFmpeg and FFprobe/).count(), 0)
    const speed = page.getByLabel('Playback speed')
    await page.keyboard.press(']')
    assert.equal(await speed.inputValue(), '1.25')
    const first = await page.locator('video').evaluate(v => v.currentSrc)
    await page.keyboard.press('ArrowRight')
    await page.waitForFunction(src => {
      const v = document.querySelector('video')
      return v?.currentTime > 0 && v.currentSrc !== src
    }, first)
    assert.equal(await page.locator('video').evaluate(v => v.playbackRate), 1.25)
    assert.equal(await speed.inputValue(), '1.25')
    await speed.selectOption('1.5')
    console.log('Prepared root and classified thumbnails before Cull, leaving Posted on demand.')
    await button('Library').click()
    const poster = tile('a.MP4').locator('img')
    await poster.waitFor()
    const [red, , blue] = await poster.evaluate(async img => {
      await img.decode()
      const ctx = document.createElement('canvas').getContext('2d')
      ctx.drawImage(img, 0, 0, 1, 1)
      return Array.from(ctx.getImageData(0, 0, 1, 1).data)
    })
    assert(blue > 200 && red < 50, 'Expected the blue frame at 10%')
    // Both paths should converge on the same disk cache, even with no FFmpeg.
    await tile('a.MP4').locator('img[src*="/thumbnail?"]').waitFor()
    await tile('b.MP4').locator('img[src*="/thumbnail?"]').waitFor()
    const snapshots = () => fs.readdirSync(posterDir).filter(n => !n.startsWith('.')).sort()
      .map(n => [n, fs.statSync(path.join(posterDir, n)).mtimeMs])
    const cached = snapshots()
    assert.equal(cached.length, 3)
    let captures = 0
    page.on('request', req => {
      if (req.method() === 'PUT' && new URL(req.url()).pathname.endsWith('/thumbnail')) captures++
    })
    await button('Photos').click()
    await tile('a.jpg').waitFor()
    await button('Videos').click()
    await tile('a.MP4').locator('img[src*="/thumbnail?"]').waitFor()
    await poster.evaluate(img => img.decode())
    assert.equal(captures, 0)
    assert.deepEqual(snapshots(), cached)
    console.log('Reused all disk thumbnails after reopening Library.')
    await tile('a.MP4').click()
    await page.waitForFunction(() => {
      const player = document.querySelector('.library-viewer video')
      return player?.currentTime > 0 && !player.paused && player.muted && player.loop
    })
    assert.equal(await page.locator('video').evaluate(v => v.playbackRate), 1.5)
    assert.equal(await speed.inputValue(), '1.5')
    await button('Original → Proxy').waitFor({ state: noTools ? 'detached' : 'visible' })
    await checkVideoInfo()
    await button('Close').click()
    await page.locator('video').waitFor({ state: 'detached' })
    assert.equal(proxyRequests, 0)
    if (!noTools) {
      // Simulate an unsupported original in the browser only. FFmpeg still
      // receives the valid source, and the availability check can succeed.
      const stream = '**/api/video/root/a.MP4/stream?*'
      const attempts = []
      await page.route(stream, route => {
        const req = route.request()
        if (req.method() !== 'GET') return route.continue()
        if (new URL(req.url()).searchParams.get('variant') === 'proxy') {
          attempts.push('proxy')
          return route.continue()
        }
        attempts.push('original')
        return route.fulfill({ status: 200, contentType: 'video/mp4', body: 'undecodable' })
      })
      await tile('a.MP4').click()
      await page.waitForFunction(() => {
        const v = document.querySelector('video')
        return v?.currentSrc.includes('variant=proxy') && v.currentTime > 0
      })
      assert.equal(attempts[0], 'original')
      assert(attempts.includes('proxy'))
      assert.equal(proxyRequests, 1)
      await button('Close').click()
      await page.unroute(stream)
      await tile('a.MP4').click()
      await page.waitForFunction(() => {
        const v = document.querySelector('video')
        return v?.currentTime > 0 && !v.currentSrc.includes('variant=proxy')
      })
      assert.equal(proxyRequests, 1)
      await button('Close').click()
      console.log('Passed original-first playback, automatic proxy fallback and original on reopen.')
    }
    console.log('Passed 10% still and Library playback', noTools ? 'without video tools' : 'with video tools')
    assert.equal(await page.locator('video').count(), 0)
    await button('Tools ▾').click()
    const dialog = page.waitForEvent('dialog')
    const opening = page.getByRole('menuitem', { name: 'Video cache…' }).click()
    const confirmation = await dialog
    assert.match(confirmation.message(), /Proxies/)
    await confirmation.accept()
    await opening
    await page.getByText(/Video cache cleared/).waitFor()
    for (const name of previews) assert(fs.existsSync(file('.sorta/cache/' + name)))
    checkOriginals()

    // A stale second selection must not move the first video.
    const selectBoth = async () => {
      for (const name of ['a.MP4', 'b.MP4']) await tile(name).click({ modifiers: [modifier] })
      await page.locator('.selection-bar').getByText('Liked', { exact: true }).click()
    }
    await selectBoth()
    fs.renameSync(file('b.MP4'), file('held'))
    fs.copyFileSync(file('held'), file('b.MP4'))
    await button('Move 2 Videos').click()
    await page.getByText(/A selected clip changed/).waitFor()
    checkOriginals()
    await selectBoth()
    await button('Move 2 Videos').click()
    await tile('b.MP4').waitFor({ state: 'detached' })
    fs.renameSync(file('liked/b.MP4'), file('pending'))
    const undo = page.locator('.library-toolbar-actions button').first()
    await undo.click()
    await page.getByText(/Restored 1.*1 pending/).waitFor()
    await tile('a.MP4').waitFor()
    assert.equal(await tile('b.MP4').count(), 0)
    fs.renameSync(file('pending'), file('liked/b.MP4'))
    await undo.click()
    await tile('b.MP4').waitFor()
    checkOriginals()

    await tile('a.MP4').click()
    await page.locator('video').waitFor()
    await page.route('**/api/photos/move?kind=video&rev=*', route =>
      route.fulfill({ status: 500, json: { error: { message: 'Test move failure' } } }), { times: 1 })
    await page.keyboard.press('l')
    await button('Retry moving a.MP4 to Liked').waitFor()
    checkOriginals()
    await button('Retry moving a.MP4 to Liked').click()
    await tile('a.MP4').waitFor({ state: 'detached' })
    assert.deepEqual(fs.readFileSync(file('liked/a.MP4')), originals.get('a.MP4'))
    assert(fs.existsSync(file('a.ARW')))
    await button('Close').click()
    await undo.click()
    await tile('a.MP4').waitFor()
    checkOriginals()
    await button('Photos').click()
    await tile('a.jpg').waitFor()
    assert.equal(await page.locator('video').count(), 0)
    await tile('a.jpg').click()
    await page.locator('.library-viewer').waitFor()
    await page.keyboard.press('l')
    await tile('a.jpg').waitFor({ state: 'detached' })
    for (const name of ['a.jpg', 'a.ARW']) {
      assert.deepEqual(fs.readFileSync(file('liked/' + name)), originals.get(name))
    }
    assert(fs.existsSync(file('a.MP4')))
    await button('Close').click()
    await undo.click()
    await tile('a.jpg').waitFor()
    checkOriginals()
    await button('Close').click()
    // Skipping a fresh batch must let the saved view open immediately.
    fs.copyFileSync(file('a.MP4'), file('new.mp4'))
    let unblock
    const held = new Promise(resolve => { unblock = resolve })
    await page.route('**/api/video/status?*', async route => {
      await held
      await route.abort().catch(() => {})
    }, { times: 1 })
    await button('Videos').click()
    await button('Browse anyway').click()
    unblock()
    await tile('new.mp4').waitFor()
    await page.locator('.thumb-warmup').waitFor({ state: 'detached' })
    console.log('Skipped a new warmup batch and resumed Library.')
    assert.deepEqual(errors, [])
    console.log('Passed photo selection and RAW pairing, video playback, cache cleanup, stale selections, partial undo, move retry, undo and mode restoration.')
  } finally {
    if (browser) await browser.close()
    if (server?.pid && server.exitCode === null && !server.signalCode) {
      const exited = once(server, 'exit')
      server.kill()
      await exited
    }
    fs.rmSync(root, { recursive: true, force: true })
  }
}
smoke().catch(error => { console.error(error); process.exitCode = 1 })
