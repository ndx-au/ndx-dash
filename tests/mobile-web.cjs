// Run with a temporary build, playwright-core on NODE_PATH and CHROME pointing to Chromium.
// The test starts its own disconnected console and only exercises local sample data.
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
    const page = await browser.newPage({ viewport: { width: 390, height: 900 }, hasTouch: true })
    const errors = []
    page.on('pageerror', (e) => errors.push(e.message))
    page.on('request', (r) => {
      if (!r.url().startsWith(base)) errors.push(r.url())
    })
    page.setDefaultTimeout(4000)
    const at = (s) => page.locator(s)
    const click = (s) => at(s).click()
    const wait = (s) => at(s).waitFor()
    const go = async (id) => {
      await page.evaluate((id) => (location.hash = id), id)
      await wait('#' + id)
    }
    async function check() {
      const issues = await page.evaluate(() => {
        const bad = []
        if (document.documentElement.scrollWidth > innerWidth || document.body.offsetWidth > 440)
          bad.push('layout width')
        for (const el of document.querySelectorAll('button,a,input,select,summary,nav,.panel,td,dt,dd')) {
          const r = el.getBoundingClientRect()
          if (!r.width || el.checkVisibility() === false) continue
          if (
            r.left < -1 ||
            r.right > innerWidth + 1 ||
            (el.scrollWidth > el.clientWidth + 2 && !el.matches('input,select'))
          )
            bad.push(el.outerHTML.slice(0, 70))
          if (el.matches('a,button,summary,input,select') && (r.height < 44 || r.width < 44))
            bad.push([el.textContent.slice(0, 45), r.height, r.width])
        }
        return bad
      })
      if (issues.length) errors.push([page.url(), page.viewportSize().width, issues])
    }
    await page.goto(base)
    await wait('#welcome')
    await go('inspect')
    await check()
    await go('welcome')
    await click('#welcome [data-source=demo]')
    await wait('#overview')
    await wait('#pending')
    assert.equal(await at('#count').textContent(), '1')
    const capture = (name) => page.screenshot({ path: join(scratch, name + '.png') })
    await capture('overview')
    for (const label of ['Overview', 'Topology', 'Approvals', 'More']) {
      assert.equal(
        await page
          .getByRole('navigation')
          .getByRole('link', { name: new RegExp('^' + label) })
          .count(),
        1,
      )
    }
    for (const width of [320, 375, 390, 430, 768, 1440]) {
      await page.setViewportSize({ width, height: 844 })
      for (const section of [
        'overview',
        'topology',
        'dns',
        'sentinel',
        'approvals',
        'inspect',
        'welcome',
        'more',
        'learn',
      ]) {
        await go(section)
        await check()
      }
    }
    await page.setViewportSize({ width: 320, height: 844 })
    const devtools = await page.context().newCDPSession(page)
    await devtools.send('Page.setFontSizes', { fontSizes: { standard: 32 } })
    await go('overview')
    await check()
    await capture('large')
    assert.ok(
      await at('#overview h1').evaluate(
        (el) => el.offsetHeight <= Math.ceil(parseFloat(getComputedStyle(el).lineHeight)),
      ),
      'Overview heading split at 200% text size',
    )
    await go('dns')
    await at('#dns code.mono')
      .first()
      .evaluate((el) => (el.textContent = 'ndi:' + 'a'.repeat(100)))
    await check()
    await devtools.send('Page.setFontSizes', { fontSizes: { standard: 16 } })
    await page.setViewportSize({ width: 390, height: 900 })
    await click('nav a[href="#overview"]')
    await click('a[href="#grants"]')
    await wait('#grants')
    await at('.why-btn').focus()
    const y = await page.evaluate(() => scrollY)
    await page.keyboard.press('Enter')
    await wait('#drawer')
    await check()
    await capture('why')
    await page.getByRole('dialog', { name: /laptop.*crm.*https/ }).waitFor()
    await page.keyboard.press('Escape')
    await page.waitForFunction(() => document.activeElement.matches('.why-btn'))
    assert.equal(await page.evaluate(() => scrollY), y)
    await go('topology')
    await capture('topology')
    assert.equal(await page.getByRole('table', { name: 'Directional grants' }).count(), 1)
    await click('.peer-btn:first-of-type')
    await wait('#drawer')
    await click('#close')
    await click('nav a[href="#more"]')
    await click('#help')
    await wait('#tutorial')
    await check()
    await click('#dismiss')
    await click('.menu a[href="#welcome"]')
    await click('#start')
    await wait('#overview')
    await click('#progress')
    await wait('#tutorial')
    await click('#dismiss')
    await click('nav a[href="#more"]')
    await click('.menu a[href="#sentinel"]')
    for (const name of ['overview', 'kits', 'executions', 'license']) {
      await click('[data-read=' + name + ']')
      await wait('#sn-' + name + ' dl')
      await check()
    }
    await page.evaluate(() => scrollTo(0, 0))
    await capture('sentinel')
    await click('nav a[href="#approvals"]')
    for (const step of ['companion', 'origins', 'review']) {
      await click('[data-fleet=' + step + ']')
      await wait(step === 'review' ? '.approval-card' : '#inbox .scope-box')
    }
    await check()
    await at('.approval-card').scrollIntoViewIfNeeded()
    await capture('approvals')
    await click('.approval-actions .primary')
    await page.waitForFunction(() => document.querySelector('#count').textContent === '0')
    await click('.approval-actions button')
    await page.getByText(/ErrReplay/).waitFor()
    const action = async (name) => {
      await click('.demo-bar summary')
      await Promise.all([page.waitForEvent('load'), click('[data-action=' + name + ']')])
      await wait('#feedback')
    }
    await go('overview')
    await action('quorum')
    assert.equal(await at('.trust dd').textContent(), 'Unverified')
    await action('advance')
    await action('advance')
    await wait('.attention a')
    assert.match(await at('.attention a').textContent(), /expired/)
    await action('revoke')
    await wait('#dns')
    await go('overview')
    await page
      .locator('.attention')
      .getByText(/Revoked/)
      .waitFor()
    await action('stale')
    assert.equal(await at('.fresh dd').textContent(), 'Stale')
    await action('reset')
    assert.equal(await at('.fresh dd').textContent(), 'Fresh')
    await click('.exit-demo')
    await wait('#overview [data-source=demo]')
    assert.equal(await at('.metrics').count(), 0)
    if (errors.length) console.error(errors.slice(0, 8))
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
        console.log('Passed. Screenshots in', scratch)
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
