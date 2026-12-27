// Run with a temporary build, playwright-core on NODE_PATH and CHROME pointing to Chromium.
// Tests mobile operator console viewports (320, 375, 390, 430px) against local sample data.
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
    const page = await browser.newPage({ viewport: { width: 390, height: 844 }, hasTouch: true })
    const errors = []
    page.on('pageerror', (e) => errors.push('pageerror: ' + e.message))
    page.on('request', (r) => {
      if (!r.url().startsWith(base)) errors.push('external request: ' + r.url())
    })
    page.setDefaultTimeout(5000)
    const at = (s) => page.locator(s)
    const click = (s) => at(s).click()
    const wait = (s) => at(s).waitFor()
    const go = async (hash, visibleSelector) => {
      await page.evaluate((h) => (location.hash = h), hash)
      if (visibleSelector) await wait(visibleSelector)
    }

    async function check() {
      const issues = await page.evaluate(() => {
        const bad = []
        if (document.documentElement.scrollWidth > innerWidth || document.body.offsetWidth > 440)
          bad.push(`layout width: scroll=${document.documentElement.scrollWidth} inner=${innerWidth} body=${document.body.offsetWidth}`)
        for (const el of document.querySelectorAll('button,a,input,select,summary,nav,.panel,td,dt,dd')) {
          const r = el.getBoundingClientRect()
          if (!r.width || el.checkVisibility() === false) continue
          if (
            r.left < -1 ||
            r.right > innerWidth + 1 ||
            (el.scrollWidth > el.clientWidth + 2 && !el.matches('input,select'))
          )
            bad.push('overflow: ' + el.outerHTML.slice(0, 80))
          if (el.matches('a,button,summary,input,select') && (r.height < 44 || r.width < 44))
            bad.push(['touch-target', el.textContent.trim().slice(0, 40), Math.round(r.height), Math.round(r.width)])
        }
        return bad
      })
      if (issues.length) errors.push([page.url(), page.viewportSize().width, issues])
    }

    const capture = (name) => page.screenshot({ path: join(scratch, name + '.png') })

    await page.goto(base)
    await wait('#welcome')
    await go('inspect', '#inspect-block')
    await check()
    await go('welcome', '#welcome')
    await click('#welcome [data-source=demo]')
    await wait('#mesh-overview')
    await wait('#pending')
    assert.equal(await at('#count').textContent(), '1')
    await capture('mobile-overview')

    // Exactly 4 primary pillar links in bottom nav.
    const navLinks = await page.locator('nav[aria-label="Main"] a').count()
    assert.equal(navLinks, 4, 'Expected exactly 4 primary nav pillars')
    for (const label of ['Mesh', 'Fleet', 'Ops-Base', 'Reviews']) {
      assert.equal(
        await page
          .getByRole('navigation', { name: 'Main' })
          .getByRole('link', { name: new RegExp('^' + label) })
          .count(),
        1,
        'Missing pillar ' + label,
      )
    }

    // Check mobile viewports across all 4 pillars, Mesh sub-tabs, and Welcome.
    for (const width of [320, 375, 390, 430]) {
      await page.setViewportSize({ width, height: 844 })
      for (const [hash, sel] of [
        ['mesh/overview', '#mesh-overview'],
        ['mesh/topology', '#mesh-topology'],
        ['mesh/infrastructure', '#mesh-infrastructure'],
        ['mesh/trust', '#mesh-trust'],
        ['fleet', '#fleet'],
        ['opsbase', '#opsbase'],
        ['reviews', '#reviews'],
        ['welcome', '#welcome'],
        ['learn', '#mesh-learn'],
      ]) {
        await go(hash, sel)
        await check()
      }
    }

    // 200% font size test at 320px.
    await page.setViewportSize({ width: 320, height: 844 })
    const devtools = await page.context().newCDPSession(page)
    await devtools.send('Page.setFontSizes', { fontSizes: { standard: 32 } })
    await go('mesh/overview', '#mesh-overview')
    await check()
    await capture('mobile-large')
    assert.ok(
      await at('#mesh h1').evaluate(
        (el) => el.offsetHeight <= Math.ceil(parseFloat(getComputedStyle(el).lineHeight)),
      ),
      'Mesh heading split at 200% text size',
    )
    await go('dns', '#dns-block')
    await at('#dns-table code.mono')
      .first()
      .evaluate((el) => (el.textContent = 'ndi:' + 'a'.repeat(100)))
    await check()
    await devtools.send('Page.setFontSizes', { fontSizes: { standard: 16 } })

    // Keyboard focus & scroll restoration on :why drawer.
    await page.setViewportSize({ width: 390, height: 844 })
    await click('nav[aria-label="Main"] a[href="#mesh"]')
    await click('a[href="#grants"]')
    await wait('#grants')
    await at('.why-btn').focus()
    const y = await page.evaluate(() => scrollY)
    await page.keyboard.press('Enter')
    await wait('#drawer')
    await check()
    await capture('mobile-why')
    await page.getByRole('dialog', { name: /laptop.*crm.*https/ }).waitFor()
    await page.keyboard.press('Escape')
    await page.waitForFunction(() => document.activeElement.matches('.why-btn'))
    assert.equal(await page.evaluate(() => scrollY), y)

    // Peer details drawer.
    await click('.peer-btn:first-of-type')
    await wait('#drawer')
    await click('#close')

    // Needs attention popover.
    await click('#attention-btn')
    await wait('#attention-popover')
    await check()
    await click('#attention-close')

    // Fleet multi-instance drill-down + legacy Sentinel tutorial supervision.
    await click('nav[aria-label="Main"] a[href="#fleet"]')
    await wait('#fleet-detail')
    await click('[data-fleet-tab="kits"]')
    await page.locator('.load-error-row').waitFor()
    await check()
    await click('[data-fleet-tab="executions"]')
    await click('[data-fleet-log-id="exec-fin-104"]')
    await page.locator('#fleet-log-viewer .log-list li').first().waitFor()
    await check()
    await capture('mobile-fleet')

    // Ops-Base kit inspector drawer + Flag for Server Migration.
    await click('nav[aria-label="Main"] a[href="#opsbase"]')
    await page.locator('[data-ops-inspect="personal.daily-brief"]').click()
    await wait('#drawer')
    await check()
    await click('#close')

    // Reviews C3 flow + replay protection.
    await click('nav[aria-label="Main"] a[href="#reviews"]')
    for (const step of ['companion', 'origins', 'review']) {
      await click('[data-fleet=' + step + ']')
      await wait(step === 'review' ? '#inbox .approval-card' : '#inbox .scope-box')
    }
    await check()
    await at('#inbox .approval-card').scrollIntoViewIfNeeded()
    await capture('mobile-reviews')
    await click('.approval-actions .primary')
    await page.waitForFunction(() => document.querySelector('#count').textContent === '0')
    await click('.approval-actions button')
    await page.getByText(/ErrReplay/).waitFor()

    // Demo controls & Exit demo.
    const action = async (name) => {
      await click('.demo-bar summary')
      await Promise.all([page.waitForEvent('load'), click('[data-action=' + name + ']')])
      await wait('#feedback')
    }
    await go('mesh/overview', '#mesh-overview')
    await action('quorum')
    assert.equal(await at('.trust dd').textContent(), 'Unverified')
    await action('advance')
    await action('advance')
    await wait('.attention a')
    assert.match(await at('.attention a').textContent(), /expired/)
    await action('revoke')
    await wait('#mesh-trust')
    await go('mesh/overview', '#mesh-overview')
    await page.locator('.attention').getByText(/Revoked/).waitFor()
    await action('stale')
    assert.equal(await at('.fresh dd').textContent(), 'Stale')
    await action('reset')
    assert.equal(await at('.fresh dd').textContent(), 'Fresh')

    await click('.exit-demo')
    await wait('#mesh-overview [data-source=demo]')
    assert.equal(await at('.metrics').count(), 0)

    if (errors.length) console.error(JSON.stringify(errors.slice(0, 8), null, 2))
    assert.equal(errors.length, 0)
  } finally {
    await browser.close()
  }
}

const scratch = mkdtempSync(join(tmpdir(), 'mobile-'))
async function main() {
  if (!process.argv[2]) throw Error('Pass the path to ndx-dash')
  const server = spawn(process.argv[2], ['web', '--listen', '127.0.0.1:0', '--prefs', join(scratch, 'prefs')])
  try {
    for await (const line of createInterface({ input: server.stderr })) {
      const match = line.match(/listening on (127\.0\.0\.1:\d+)/)
      if (match) {
        await run('http://' + match[1] + '/')
        console.log('Mobile web suite passed. Screenshots in', scratch)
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
