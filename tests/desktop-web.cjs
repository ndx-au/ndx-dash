// Run with a temporary build, playwright-core on NODE_PATH and CHROME pointing to Chromium.
// Tests desktop 3-zone operator workspace across 1280, 1440, and 1920px viewports.
const { spawn } = require('node:child_process')
const { mkdtempSync } = require('node:fs')
const { tmpdir } = require('node:os')
const { join } = require('node:path')
const { createInterface } = require('node:readline')
const { chromium } = require('playwright-core')
const assert = require('node:assert/strict')

async function run(base) {
  const browser = await chromium.launch({ executablePath: process.env.CHROME })
  try {
    const page = await browser.newPage({ viewport: { width: 1440, height: 900 } })
    const errors = []
    page.on('pageerror', (e) => errors.push('pageerror: ' + e.message))
    page.on('request', (r) => {
      if (!r.url().startsWith(base)) errors.push('external request: ' + r.url())
    })
    page.setDefaultTimeout(5000)
    const at = (s) => page.locator(s)
    const click = (s) => at(s).click()
    const wait = (s) => at(s).waitFor()
    const go = async (hash, sel) => {
      await page.evaluate((h) => (location.hash = h), hash)
      if (sel) await wait(sel)
    }
    const capture = (name) => page.screenshot({ path: join(scratch, name + '.png') })

    async function checkDesktopLayout() {
      const issues = await page.evaluate(() => {
        const bad = []
        if (document.body.offsetWidth <= 900)
          bad.push(`desktop body capped: offsetWidth=${document.body.offsetWidth}`)
        if (document.documentElement.scrollWidth > innerWidth)
          bad.push(`horizontal overflow: scrollWidth=${document.documentElement.scrollWidth} innerWidth=${innerWidth}`)
        // Verify short action buttons & topbar/nav/subtab buttons do not wrap onto multiple lines.
        const singleLineSelectors = [
          'nav[aria-label="Main"] a',
          '.topbar-btn',
          '.exit-demo',
          '.subtab-btn',
          '.filter-btn',
          '.why-btn',
          '.compact-btn',
        ]
        for (const sel of singleLineSelectors) {
          for (const el of document.querySelectorAll(sel)) {
            const r = el.getBoundingClientRect()
            if (!r.width || el.checkVisibility() === false) continue
            const range = document.createRange()
            let wrapped = false
            const walker = document.createTreeWalker(el, NodeFilter.SHOW_TEXT)
            while (walker.nextNode()) {
              const txt = walker.currentNode
              if (!txt.textContent.trim()) continue
              range.selectNodeContents(txt)
              if (range.getClientRects().length > 1) {
                wrapped = true
                break
              }
            }
            if (wrapped || r.height > 54) {
              bad.push(`button wrapped unexpectedly (${Math.round(r.height)}px): ${el.textContent.trim().slice(0, 40)}`)
            }
            if (r.left < -1 || r.right > innerWidth + 1) {
              bad.push(`offscreen control: ${el.textContent.trim().slice(0, 40)}`)
            }
          }
        }
        return bad
      })
      if (issues.length) errors.push([page.url(), page.viewportSize().width, issues])
    }

    await page.goto(base)
    await wait('#welcome')
    await checkDesktopLayout()

    // Enter Demo Mode.
    await click('#welcome [data-source=demo]')
    await wait('#mesh-overview')
    await wait('#pending')
    assert.equal(await at('#count').textContent(), '1')

    // Verify 4-pillar left navigation rail.
    assert.equal(await page.locator('nav[aria-label="Main"] a').count(), 4)
    for (const label of ['Mesh', 'Fleet', 'Ops-Base', 'Reviews']) {
      assert.equal(
        await page
          .getByRole('navigation', { name: 'Main' })
          .getByRole('link', { name: new RegExp('^' + label) })
          .count(),
        1,
      )
    }
    const railWidth = await at('.rail').evaluate((el) => Math.round(el.getBoundingClientRect().width))
    assert.ok(railWidth >= 200 && railWidth <= 240, `expected ~220px left rail, got ${railWidth}`)

    // Verify desktop layout across 1280, 1440, and 1920px viewports.
    for (const width of [1280, 1440, 1920]) {
      await page.setViewportSize({ width, height: 900 })
      for (const [hash, sel] of [
        ['mesh/overview', '#mesh-overview'],
        ['mesh/topology', '#mesh-topology'],
        ['mesh/infrastructure', '#mesh-infrastructure'],
        ['mesh/trust', '#mesh-trust'],
        ['fleet', '#fleet'],
        ['opsbase', '#opsbase'],
        ['reviews', '#reviews'],
      ]) {
        await go(hash, sel)
        await checkDesktopLayout()
      }
    }

    await page.setViewportSize({ width: 1440, height: 900 })

    // 1. Mesh Infrastructure: Directories (200 vs 403 + leader != quorum note) & Relays (Serving vs Draining).
    await go('mesh/infrastructure', '#mesh-infrastructure')
    const infraText = await at('#mesh-infrastructure').textContent()
    for (const want of [
      'Leader reports are per-directory local claims and do not prove verified quorum.',
      'syd-dir-01.acme.example:9443',
      '200 Authorized',
      'mel-dir-01.acme.example:9443',
      '403 Rejected',
      'syd-relay-01.acme.example:9444',
      'Serving',
      'syd-relay-02.acme.example:9444',
      'Draining',
      'ndx_netd_peers',
    ]) {
      assert.ok(infraText.includes(want), `Missing Mesh Infrastructure text: ${want}`)
    }
    await capture('desktop-infrastructure')

    // 2. Mesh Trust: PQ_STRICT policy vs Not reported by node + Checkpoint continuity + Bundle Inspector.
    await go('mesh/trust', '#mesh-trust')
    const trustText = await at('#mesh-trust').textContent()
    for (const want of ['PQ_STRICT', 'Not reported by node', 'ckpt-5000-acme-ops', 'crm.example', 'Bundle Inspector']) {
      assert.ok(trustText.includes(want), `Missing Mesh Trust text: ${want}`)
    }
    await capture('desktop-trust')

    // 3. Mesh Topology + Right Contextual Inspector (:why) preserving scroll position & unbroken button labels.
    await go('mesh/topology', '#mesh-topology')
    await at('.why-btn').scrollIntoViewIfNeeded()
    await at('.why-btn').focus()
    const scrollBefore = await page.evaluate(() => window.scrollY)
    await page.keyboard.press('Enter')
    await wait('#inspector')
    assert.equal(await at('#drawer').evaluate((el) => el.open), false, 'Desktop should use right inspector, not modal drawer')
    assert.ok((await at('#inspector').textContent()).includes('laptop is allowed to reach https on crm'))
    const scrollAfterOpen = await page.evaluate(() => window.scrollY)
    assert.equal(scrollAfterOpen, scrollBefore, 'Opening right inspector jumped scrollY')
    await checkDesktopLayout()
    await capture('desktop-why-inspector')
    await page.keyboard.press('Escape')
    await page.waitForFunction(() => document.querySelector('#inspector').hidden)
    await page.waitForFunction(() => document.activeElement.matches('.why-btn'))
    assert.equal(await page.evaluate(() => window.scrollY), scrollBefore, 'Closing right inspector jumped scrollY')

    // 4. Fleet multi-instance drill-down: filters, Summary, Kits & Flows (load_error), Executions (blobs=0), Logs, and no-license Operations Server.
    await click('nav[aria-label="Main"] a[href="#fleet"]')
    await wait('#fleet-detail')
    assert.equal(await page.locator('#fleet-rows tr').count(), 3)
    await click('[data-fleet-filter="companion"]')
    assert.equal(await page.locator('#fleet-rows tr').count(), 1)
    assert.ok((await at('#fleet-rows').textContent()).includes('Sentinel Companion Edition'))
    await click('[data-fleet-filter="server"]')
    assert.equal(await page.locator('#fleet-rows tr').count(), 2)
    await click('[data-fleet-filter="all"]')
    // Select Finance Automation -> Kits & Flows -> verify load_error row.
    await click('[data-fleet-select="fin-server"]')
    await click('[data-fleet-tab="kits"]')
    await page.locator('.load-error-row').waitFor()
    assert.ok((await at('#fleet-detail-body').textContent()).includes('broken-export'))
    // Executions -> Logs snapshot.
    await click('[data-fleet-tab="executions"]')
    await page.locator('[data-fleet-log-id="exec-fin-104"]').waitFor()
    await click('[data-fleet-log-id="exec-fin-104"]')
    await page.locator('#fleet-log-viewer .log-list li').first().waitFor()
    assert.ok((await at('#fleet-log-viewer').textContent()).includes('Ledger reconciliation complete'))
    // Select Operations (no license) -> verify Executions still visible!
    await click('[data-fleet-select="ops-server"]')
    await click('[data-fleet-tab="summary"]')
    await page.waitForFunction(() => document.querySelector('#fleet-detail-body').textContent.includes('License is optional'))
    await click('[data-fleet-tab="executions"]')
    await page.waitForFunction(() => document.querySelector('#fleet-detail-body').textContent.includes('run-1'))
    await checkDesktopLayout()
    await capture('desktop-fleet')

    // 5. Ops-Base filters + Right Inspector + Flag for Server Migration.
    await click('nav[aria-label="Main"] a[href="#opsbase"]')
    await page.locator('[data-ops-inspect="personal.daily-brief"]').waitFor()
    await click('[data-ops-filter="flagged"]')
    const flaggedBefore = await page.locator('#opsbase-rows tr').count()
    assert.equal(flaggedBefore, 1)
    await click('[data-ops-filter="personal"]')
    await click('[data-ops-inspect="personal.daily-brief"]')
    await wait('#inspector')
    await click('[data-ops-flag="personal.daily-brief"]')
    await page.locator('#opsbase-status').getByText(/draft candidate only/).waitFor()
    await click('#inspector-close')
    await click('[data-ops-filter="flagged"]')
    assert.equal(await page.locator('#opsbase-rows tr').count(), 2)
    await checkDesktopLayout()
    await capture('desktop-opsbase')

    // 6. Reviews (Pending, Recovery, History, C3 explanation, Approve + Replay).
    await click('nav[aria-label="Main"] a[href="#reviews"]')
    const revText = await at('#reviews').textContent()
    assert.ok(revText.includes('What is C3?'))
    assert.ok(revText.includes('Approval does not start execution'))
    await click('[data-review-tab="recovery"]')
    await wait('#reviews-recovery')
    await click('[data-review-tab="pending"]')
    await click('[data-fleet="review"]')
    await wait('#inbox .approval-card')
    await click('.approval-actions .primary')
    await page.waitForFunction(() => document.querySelector('#count').textContent === '0')
    await click('[data-review-tab="history"]')
    await page.locator('#review-history-list .approval-card').waitFor()
    await checkDesktopLayout()
    await capture('desktop-reviews')

    // 7. Cross-pillar Needs Attention popover, Tutorials dialog, Hints toggle, and Exit demo.
    await click('#attention-btn')
    await wait('#attention-popover')
    assert.ok((await at('#attention-popover').textContent()).includes('Finance Automation'))
    await at('#attention-popover a[href="#mesh/infrastructure"]').first().click()
    await wait('#mesh-infrastructure')
    assert.equal(await at('#attention-popover').evaluate((el) => el.hidden), true)

    await click('#help')
    await wait('#tutorial')
    await click('#dismiss')

    await Promise.all([page.waitForEvent('load'), click('#hints')])
    assert.ok((await at('#hints').textContent()).includes('Hints [OFF]'))

    await Promise.all([page.waitForEvent('load'), click('.exit-demo')])
    await wait('#mesh-overview [data-source=demo]')

    if (errors.length) console.error(JSON.stringify(errors.slice(0, 8), null, 2))
    assert.equal(errors.length, 0)
  } finally {
    await browser.close()
  }
}

const scratch = mkdtempSync(join(tmpdir(), 'desktop-'))
async function main() {
  if (!process.argv[2]) throw Error('Pass the path to ndx-dash')
  const server = spawn(process.argv[2], ['web', '--listen', '127.0.0.1:0', '--prefs', join(scratch, 'prefs')])
  try {
    for await (const line of createInterface({ input: server.stderr })) {
      const match = line.match(/listening on (127\.0\.0\.1:\d+)/)
      if (match) {
        await run('http://' + match[1] + '/')
        console.log('Desktop web suite passed. Screenshots in', scratch)
        return
      }
      console.error(line)
    }
    throw Error('Web console failed to start')
  } finally {
    server.kill()
  }
}
main().catch((e) => {
  console.error(e)
  process.exitCode = 1
})
