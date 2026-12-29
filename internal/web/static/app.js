const $ = selector => document.querySelector(selector)
const $$ = selector => [...document.querySelectorAll(selector)]
const generation = Number(document.body.dataset.generation)
const tutorial = $('#tutorial')
const drawer = $('#drawer')
const inspector = $('#inspector')
const shell = $('.shell')
const popover = $('#attention-popover')
const attentionBtn = $('#attention-btn')
const progressButton = $('#progress')
progressButton.hidden = sessionStorage.tutorial !== 'open'

let selected = null
let logController = null
let activeMeshTab = 'overview'
let fleetData = null
let fleetFilter = 'all'
let selectedFleetId = null
let activeFleetTab = 'summary'
let opsBaseData = null
let opsFilter = 'all'
const reviewHistory = []
const baseAttentionCount = $$('#attention-list .attention-row').length

const inventoryAnchors = new Set(['peers', 'services', 'grants'])
const meshSubtabs = new Set(['overview', 'topology', 'infrastructure', 'trust', 'learn'])

function isDesktop() {
  return window.matchMedia('(min-width: 1024px)').matches
}

function clearSelected() {
  for (const el of $$('.selected-row')) el.classList.remove('selected-row')
}

function closeInspector(restoreFocus = true) {
  const prev = selected
  const y = window.scrollY
  selected = null
  clearSelected()
  if (inspector && !inspector.hidden) {
    inspector.hidden = true
    shell?.classList.remove('has-inspector')
    if (isDesktop()) window.scrollTo(0, y)
  }
  if (drawer?.open) {
    drawer.close()
  }
  if (restoreFocus && prev && prev.isConnected) {
    prev.focus({preventScroll: true})
  }
}

function closePopover(restoreFocus = false) {
  if (!popover || popover.hidden) return
  popover.hidden = true
  attentionBtn?.setAttribute('aria-expanded', 'false')
  if (restoreFocus) attentionBtn?.focus({preventScroll: true})
}

function parseRoute(rawHash) {
  const raw = (rawHash || '').replace(/^#/, '') || document.body.dataset.home || 'mesh'
  if (raw === 'welcome') return {section: 'welcome', pillar: null}
  if (raw === 'fleet' || raw === 'sentinel') return {section: 'fleet', pillar: 'fleet'}
  if (raw === 'opsbase') return {section: 'opsbase', pillar: 'opsbase'}
  if (raw === 'reviews' || raw === 'approvals') return {section: 'reviews', pillar: 'reviews'}
  if (raw === 'overview' || raw === 'mesh' || raw === 'mesh/overview') return {section: 'mesh', pillar: 'mesh', meshTab: 'overview'}
  if (raw === 'learn' || raw === 'mesh/learn') return {section: 'mesh', pillar: 'mesh', meshTab: 'learn'}
  if (raw === 'topology' || raw === 'mesh/topology') return {section: 'mesh', pillar: 'mesh', meshTab: 'topology'}
  if (inventoryAnchors.has(raw)) return {section: 'mesh', pillar: 'mesh', meshTab: 'topology', anchor: raw}
  if (raw === 'infrastructure' || raw === 'mesh/infrastructure') return {section: 'mesh', pillar: 'mesh', meshTab: 'infrastructure'}
  if (raw === 'trust' || raw === 'mesh/trust') return {section: 'mesh', pillar: 'mesh', meshTab: 'trust'}
  if (raw === 'dns') return {section: 'mesh', pillar: 'mesh', meshTab: 'trust', anchor: 'dns-block'}
  if (raw === 'inspect') return {section: 'mesh', pillar: 'mesh', meshTab: 'trust', anchor: 'inspect-block'}
  if (raw.startsWith('mesh/')) {
    const sub = raw.slice(5)
    return {section: 'mesh', pillar: 'mesh', meshTab: meshSubtabs.has(sub) ? sub : 'overview'}
  }
  return {section: 'mesh', pillar: 'mesh', meshTab: 'overview'}
}

function setMeshTab(tab) {
  activeMeshTab = meshSubtabs.has(tab) ? tab : 'overview'
  for (const panel of $$('[data-mesh-panel]')) {
    panel.hidden = panel.dataset.meshPanel !== activeMeshTab
  }
  for (const btn of $$('[data-mesh-tab]')) {
    const active = btn.dataset.meshTab === activeMeshTab
    btn.setAttribute('aria-selected', active ? 'true' : 'false')
  }
}

function setReviewTab(tab) {
  for (const panel of $$('[data-review-panel]')) {
    panel.hidden = panel.dataset.reviewPanel !== tab
  }
  for (const btn of $$('[data-review-tab]')) {
    btn.setAttribute('aria-selected', btn.dataset.reviewTab === tab ? 'true' : 'false')
  }
}

function navigate() {
  logController?.abort()
  closePopover(false)
  const route = parseRoute(location.hash)
  const sections = $$('article > section')
  const section = sections.find(s => s.id === route.section) || $('#mesh') || $('#welcome')
  for (const s of sections) s.hidden = s !== section
  for (const a of $$('nav[aria-label="Main"] a')) {
    if (route.pillar && a.dataset.pillar === route.pillar) a.setAttribute('aria-current', 'page')
    else a.removeAttribute('aria-current')
  }
  if (section.id === 'mesh') {
    setMeshTab(route.meshTab || 'overview')
  }
  if (section.id === 'fleet') {
    loadFleet().catch(fail)
  }
  if (section.id === 'opsbase') {
    loadOpsBase().catch(fail)
  }
  closeInspector(false)
  tutorial?.close()

  const heading = route.anchor ? document.getElementById(route.anchor) : section.querySelector('h1')
  if (heading) {
    heading.tabIndex = -1
    heading.focus({preventScroll: true})
  }
  if (route.anchor && heading) heading.scrollIntoView()
  else window.scrollTo(0, 0)
}

drawer.onclose = () => {
  const prev = selected
  selected = null
  clearSelected()
  if (prev && prev.isConnected) prev.focus({preventScroll: true})
}

tutorial.addEventListener('click', event => {
  if (event.target.closest('a,button')) tutorial.close()
})

document.addEventListener('keydown', event => {
  if (event.key !== 'Escape') return
  if (popover && !popover.hidden) {
    event.preventDefault()
    closePopover(true)
    return
  }
  if (inspector && !inspector.hidden) {
    event.preventDefault()
    closeInspector(true)
  }
})

window.onhashchange = navigate
navigate()

let countVersion = 0
async function refreshCount() {
  if (document.body.dataset.review !== 'true') return
  const version = ++countVersion
  let count
  try {
    const response = await fetch('/api/approvals?count=1', {headers:{
      'X-CSRF-Token': document.body.dataset.token, 'X-Generation': String(generation)
    }})
    if (response.ok) count = (await response.json()).pending
  } catch {
    // Missing feed is distinct from empty inbox.
  }
  if (version !== countVersion) return
  setCount(count)
}

function setCount(count) {
  if ($('#count')) {
    $('#count').textContent = count ?? '—'
    $('#count').title = count == null ? 'Approval count unavailable' : 'Pending requests'
  }
  if ($('#pending')) {
    $('#pending').hidden = !count
    $('#pending').textContent = count ? String(count) : ''
  }
  const existing = $('#attention-reviews-row')
  if (count > 0) {
    if (!existing && $('#attention-list')) {
      $('#attention-empty')?.remove()
      const row = el('a', {id: 'attention-reviews-row', className: 'attention-row sev-warn', href: '#reviews'},
        el('span', {className: 'pillar-tag', textContent: 'Reviews'}),
        el('span', {className: 'attention-title', textContent: count + ' pending C3 human approval request(s)'}),
        el('span', {'aria-hidden': 'true', textContent: '›'})
      )
      $('#attention-list').prepend(row)
    } else if (existing) {
      existing.querySelector('.attention-title').textContent = count + ' pending C3 human approval request(s)'
    }
  } else {
    existing?.remove()
  }
  const total = baseAttentionCount + (count > 0 ? 1 : 0)
  const pill = $('#attention-count')
  if (pill) {
    pill.hidden = total === 0
    pill.textContent = String(total)
  }
}

refreshCount()
document.addEventListener('visibilitychange', () => {
  if (!document.hidden) refreshCount()
})

function fail(error) {
  $('#error').textContent = error.message
  $('#error').scrollIntoView({block:'center'})
}

function authHeaders() {
  return {'X-CSRF-Token': document.body.dataset.token, 'X-Generation': String(generation)}
}

async function getJSON(url, signal) {
  const response = await fetch(url, {headers: authHeaders(), signal})
  if (!response.ok) throw Error(await response.text())
  return response.json()
}

async function post(path, input = {}) {
  $('#error').textContent = ''
  const headers = {'X-CSRF-Token': document.body.dataset.token}
  let body = input
  if (!(input instanceof FormData)) {
    headers['Content-Type'] = 'application/json'
    body = JSON.stringify({...input, generation})
  }
  const response = await fetch('/api/' + path, {method:'POST', headers, body})
  if (!response.ok) throw Error(await response.text())
  return response.json()
}

function el(tag, props = {}, ...children) {
  const node = document.createElement(tag)
  for (const [k, v] of Object.entries(props)) {
    if (k === 'className') node.className = v
    else if (k === 'textContent') node.textContent = v
    else node.setAttribute(k, v)
  }
  for (const c of children) {
    if (c == null) continue
    node.append(typeof c === 'string' ? document.createTextNode(c) : c)
  }
  return node
}

function metaDL(pairs) {
  const dl = el('dl', {className: 'meta-grid'})
  for (const [k, v] of pairs) {
    if (v === '' || v == null) continue
    dl.append(el('div', {}, el('dt', {textContent: k}), el('dd', {textContent: String(v)})))
  }
  return dl
}

function showNodes(title, nodes) {
  if (isDesktop() && inspector) {
    const y = window.scrollY
    $('#inspector-title').textContent = title
    $('#inspector-body').replaceChildren(...nodes)
    inspector.hidden = false
    shell?.classList.add('has-inspector')
    inspector.scrollTop = 0
    window.scrollTo(0, y)
    $('#inspector-close')?.focus({preventScroll: true})
    return
  }
  $('#direction').textContent = title
  $('#verdict').replaceChildren(...nodes)
  drawer.showModal()
  drawer.scrollTop = 0
}

async function reload(path, input, hash) {
  events?.close()
  try { await post(path, input) } catch (error) { subscribe(); throw error }
  if (hash) location.hash = hash
  location.reload()
}

async function inspectBundle(data) {
  $('#result').textContent = ''
  const o = await post('inspect', data)
  const s = o.Status
  $('#result').textContent = [
    'SourceOffline · ' + s.Verification + ' · ' + s.Freshness,
    'Generation ' + s.Generation + ' · ' + s.PeerCount + ' peers · ' + s.ServiceCount + ' services',
    ...(s.Warnings || []),
    ...(o.Value.Edges || []).map(g => (g.FromName || g.From) + ' → ' + (g.ToName || g.To) + ' / ' + g.Service + (g.Revoked ? ' · Revoked' : '')),
    JSON.stringify(o.Value, null, 2)
  ].join('\n')
}

if ($('form')) $('form').onsubmit = e => {
  e.preventDefault()
  inspectBundle(new FormData(e.target)).catch(fail)
}
if ($('#cluster-select')) $('#cluster-select').onchange = e => {
  reload('clusters/switch', {cluster_id: e.target.value}, 'mesh/overview').catch(fail)
}

function editionName(product) {
  if (product === 'server') return 'Sentinel Server Edition'
  if (product === 'companion') return 'Sentinel Companion Edition'
  return product ? 'NDX Sentinel (' + product + ')' : 'NDX Sentinel'
}

function renderWhy(a, d) {
  const fromName = a.FromName || d.fromName || d.from
  const toName = a.ToName || d.toName || d.to
  const cls = a.Allowed ? 'verdict-pill verdict-ok' : (a.Verdict === 'Stale' || a.Verdict === 'Unknown / Out of Scope' ? 'verdict-pill verdict-warn' : 'verdict-pill verdict-bad')
  const nodes = [
    el('span', {className: cls, textContent: a.Verdict}),
    el('p', {textContent: a.PlainEnglish || a.Reason}),
  ]
  const details = a.CheckDetails || (a.Checks || []).map(c => ({Name: c.Name, Passed: c.Passed, Summary: ''}))
  const ul = el('ul', {className: 'check-list'})
  for (const c of details) {
    ul.append(el('li', {},
      el('strong', {textContent: (c.Passed ? '✓ Pass · ' : '✗ Fail · ') + c.Name}),
      c.Summary ? el('small', {textContent: c.Summary}) : null
    ))
  }
  nodes.push(el('h3', {textContent: 'Verification checks'}), ul)
  nodes.push(el('details', {},
    el('summary', {textContent: 'Technical identifiers'}),
    el('p', {}, el('strong', {textContent: 'Source: '}), el('code', {textContent: fromName + ' (' + (a.FromID || d.from) + ')'})),
    el('p', {}, el('strong', {textContent: 'Target: '}), el('code', {textContent: toName + ' (' + (a.ToID || d.to) + ')'})),
    el('p', {}, el('strong', {textContent: 'Service: '}), el('code', {textContent: a.Service || d.service}))
  ))
  showNodes(fromName + ' → ' + toName + ' · ' + (a.Service || d.service), nodes)
}

// --- Pillar 2: Multi-Instance Fleet ---

async function loadFleet(force = false) {
  if (document.body.dataset.sentinel !== 'true') return
  if (fleetData && !force) {
    renderFleetTable()
    return
  }
  fleetData = await getJSON('/api/fleet')
  if (fleetData.generation && fleetData.generation !== generation) return location.reload()
  renderFleetTable()
  const instances = filteredFleet()
  if (instances.length && !selectedFleetId) {
    selectFleetInstance(instances[0].target_id)
  }
}

function filteredFleet() {
  const list = fleetData?.instances || []
  if (fleetFilter === 'all') return list
  return list.filter(i => i.edition === fleetFilter)
}

function renderFleetTable() {
  const tbody = $('#fleet-rows')
  if (!tbody) return
  const list = filteredFleet()
  if (!list.length) {
    tbody.replaceChildren(el('tr', {role: 'row'},
      el('td', {role: 'cell', 'data-label': 'Fleet', colspan: '7', textContent: 'No Sentinel instances match this edition filter.'})
    ))
    return
  }
  const rows = list.map(inst => {
    const licText = inst.license ? (inst.license.Status + (inst.license.Tier ? ' · ' + inst.license.Tier : '')) : 'Optional (none)'
    const kitText = inst.kit_count + ' kits · ' + inst.run_count + ' runs' + (inst.load_error_count > 0 ? ' · ' + inst.load_error_count + ' error' : '')
    const btn = el('button', {
      className: 'compact-btn' + (selectedFleetId === inst.target_id ? ' primary' : ''),
      'data-fleet-select': inst.target_id,
      textContent: 'Inspect'
    })
    const tr = el('tr', {role: 'row', className: selectedFleetId === inst.target_id ? 'selected-row' : ''},
      el('td', {role: 'cell', 'data-label': 'Instance'},
        el('strong', {textContent: inst.name}),
        inst.error ? el('small', {className: 'verdict-bad', textContent: inst.error}) : el('small', {textContent: inst.freshness + ' · ' + inst.source_label})
      ),
      el('td', {role: 'cell', 'data-label': 'Edition'},
        el('span', {className: 'status-pill ' + (inst.edition === 'server' ? 'status-ok' : 'status-neutral'), textContent: inst.edition_label || editionName(inst.edition)})
      ),
      el('td', {role: 'cell', 'data-label': 'Transport', className: 'nowrap', textContent: inst.transport}),
      el('td', {role: 'cell', 'data-label': 'Coverage', className: 'nowrap'},
        el('span', {className: 'status-pill status-neutral', textContent: inst.coverage_label || inst.coverage})
      ),
      el('td', {role: 'cell', 'data-label': 'Kits / Runs', className: 'nowrap'},
        el('span', {textContent: kitText})
      ),
      el('td', {role: 'cell', 'data-label': 'License', className: 'nowrap', textContent: licText}),
      el('td', {role: 'cell', 'data-label': 'Inspect', className: 'nowrap'}, btn)
    )
    return tr
  })
  tbody.replaceChildren(...rows)
}

function selectFleetInstance(id) {
  selectedFleetId = id
  renderFleetTable()
  const inst = (fleetData?.instances || []).find(i => i.target_id === id)
  const detail = $('#fleet-detail')
  if (!inst || !detail) return
  detail.hidden = false
  $('#fleet-detail-name').textContent = inst.name
  $('#fleet-detail-meta').textContent = [
    inst.edition_label || editionName(inst.edition),
    inst.transport,
    'Coverage: ' + (inst.coverage_label || inst.coverage),
    inst.freshness,
    inst.source_label
  ].filter(Boolean).join(' · ')
  setFleetTab(activeFleetTab)
}

function setFleetTab(tab) {
  activeFleetTab = tab
  for (const btn of $$('[data-fleet-tab]')) {
    btn.setAttribute('aria-selected', btn.dataset.fleetTab === tab ? 'true' : 'false')
  }
  const inst = (fleetData?.instances || []).find(i => i.target_id === selectedFleetId)
  if (!inst) return
  if (tab === 'summary') renderFleetSummary(inst)
  else if (tab === 'kits') loadFleetKits(inst).catch(fail)
  else if (tab === 'executions') loadFleetExecutions(inst, 0).catch(fail)
}

function signalLabel(state) {
  switch (state) {
    case 'ok': return 'OK'
    case 'not_configured': return 'Not configured'
    case 'unavailable': return 'API unavailable'
    case 'policy_denied': return 'Policy denied'
    case 'auth_failed': return 'Auth failed'
    case 'unreachable': return 'Unreachable'
    case 'decode_error': return 'Decode error'
    case 'stale': return 'Stale'
    case 'unsupported_over_fabric': return 'Unsupported over fabric'
    default: return 'Error'
  }
}

function signalClass(state) {
  if (state === 'ok') return 'status-ok'
  if (state === 'unsupported_over_fabric') return 'status-neutral'
  if (state === 'policy_denied' || state === 'auth_failed' || state === 'stale') return 'status-warn'
  return 'status-bad'
}

function renderFleetSummary(inst) {
  const body = $('#fleet-detail-body')
  const groups = {}
  for (const [k, v] of Object.entries(inst.capabilities || {}).sort((a, b) => a[0].localeCompare(b[0]))) {
    const [prefix] = k.split('.')
    const group = prefix ? prefix.charAt(0).toUpperCase() + prefix.slice(1) : 'General'
    ;(groups[group] ||= []).push([k, Boolean(v)])
  }
  const capCards = Object.entries(groups).map(([group, entries]) =>
    el('div', {className: 'group-card'},
      el('h3', {textContent: group}),
      el('ul', {className: 'cap-list'},
        ...entries.map(([k, v]) => el('li', {},
          el('code', {textContent: k}),
          el('span', {className: 'status-pill ' + (v ? 'status-ok' : 'status-neutral'), textContent: v ? 'Enabled' : 'Disabled'})
        ))
      )
    )
  )
  const licBlock = inst.license
    ? el('div', {className: 'group-card'},
        el('h3', {textContent: 'License (optional)'}),
        metaDL([
          ['Edition', editionName(inst.license.Product || inst.edition)],
          ['Tier / Plan', [inst.license.Tier, inst.license.Edition].filter(Boolean).join(' / ')],
          ['Status', inst.license.Status],
          ['Expires', inst.license.Expires && !inst.license.Expires.startsWith('0001') ? inst.license.Expires.slice(0, 10) : 'Not set']
        ])
      )
    : el('div', {className: 'group-card'},
        el('h3', {textContent: 'License (optional)'}),
        el('p', {className: 'muted', textContent: 'No license payload reported by this instance. License is optional and never hides kits or executions.'})
      )

  const signalEntries = Object.entries(inst.signals || {})
  const signalsBlock = signalEntries.length ? el('div', {className: 'group-card'},
    el('h3', {textContent: 'Observation signals'}),
    el('ul', {className: 'cap-list'},
      ...signalEntries.map(([name, state]) => el('li', {},
        el('code', {textContent: name.replace(/_/g, ' ')}),
        el('span', {className: 'status-pill ' + signalClass(state), textContent: signalLabel(state)})
      ))
    )
  ) : null

  body.replaceChildren(...[
    inst.error ? el('p', {className: 'warning', textContent: inst.error}) : null,
    metaDL([
      ['Edition', inst.edition_label || editionName(inst.edition)],
      ['Transport', inst.transport],
      ['Coverage', inst.coverage_label || inst.coverage],
      ['Credential scope', inst.credential_scope ? inst.credential_scope : 'Unspecified'],
      ['Health / Ready', (inst.healthy ? 'Healthy' : 'Unhealthy') + ' · ' + (inst.ready ? 'Ready' : 'Not ready')],
      ['Durable ledger', inst.ledger_available ? 'Available' : 'Unavailable'],
      ['Principal / Version', [inst.principal, inst.version].filter(Boolean).join(' · ') || '—']
    ]),
    signalsBlock,
    el('h3', {textContent: 'Grouped capabilities'}),
    capCards.length ? el('div', {className: 'cap-grid'}, ...capCards) : el('p', {className: 'muted', textContent: 'No capability flags reported.'}),
    licBlock
  ].filter(Boolean))
}

async function loadFleetKits(inst) {
  const body = $('#fleet-detail-body')
  body.replaceChildren(el('p', {className: 'muted', textContent: 'Loading kits and flows…'}))
  const data = await getJSON('/api/fleet/' + encodeURIComponent(inst.target_id) + '/kits')
  const kitRows = (data.kits || []).map(k => {
    const isErr = Boolean(k.load_error)
    return el('tr', {role: 'row', className: isErr ? 'load-error-row' : ''},
      el('td', {role: 'cell', 'data-label': 'Kit'},
        el('strong', {textContent: k.display_name || k.kit_name}),
        k.revision ? el('small', {textContent: k.revision}) : (k.version ? el('small', {textContent: 'v' + k.version}) : null)
      ),
      el('td', {role: 'cell', 'data-label': 'State', className: 'nowrap'},
        el('span', {className: 'status-pill ' + (isErr ? 'status-bad' : (k.enabled ? 'status-ok' : 'status-warn')), textContent: isErr ? 'Load error' : (k.enabled ? 'Enabled' : 'Disabled')})
      ),
      el('td', {role: 'cell', 'data-label': 'Details'},
        isErr
          ? el('span', {className: 'verdict-bad', textContent: k.load_error})
          : el('span', {textContent: [k.description, k.origins?.length ? 'Origins: ' + k.origins.join(', ') : '', k.secret_refs?.length ? 'Secrets: ' + k.secret_refs.join(', ') : ''].filter(Boolean).join(' · ') || 'Loaded'})
      )
    )
  })
  const flowRows = (data.flows || []).map(f =>
    el('tr', {role: 'row'},
      el('td', {role: 'cell', 'data-label': 'Flow'}, el('strong', {textContent: f.name}), el('small', {textContent: f.id})),
      el('td', {role: 'cell', 'data-label': 'Kit'}, el('code', {textContent: f.kit_id || '—'})),
      el('td', {role: 'cell', 'data-label': 'Consequence', className: 'nowrap'},
        el('span', {className: 'status-pill ' + (f.consequence === 'C3' ? 'status-warn' : 'status-neutral'), textContent: f.consequence || '—'})
      )
    )
  )
  body.replaceChildren(
    el('div', {className: 'table-wrap'},
      el('table', {role: 'table'},
        el('caption', {textContent: 'Kits (' + (data.kits?.length || 0) + ')'}),
        el('thead', {role: 'rowgroup'}, el('tr', {role: 'row'},
          el('th', {role: 'columnheader', scope: 'col', textContent: 'Kit'}),
          el('th', {role: 'columnheader', scope: 'col', textContent: 'State'}),
          el('th', {role: 'columnheader', scope: 'col', textContent: 'Details'})
        )),
        el('tbody', {role: 'rowgroup'}, ...(kitRows.length ? kitRows : [el('tr', {role: 'row'}, el('td', {role: 'cell', colspan: '3', textContent: 'No kits installed.'}))]))
      )
    ),
    el('div', {className: 'table-wrap'},
      el('table', {role: 'table'},
        el('caption', {textContent: 'Flows (' + (data.flows?.length || 0) + ')'}),
        el('thead', {role: 'rowgroup'}, el('tr', {role: 'row'},
          el('th', {role: 'columnheader', scope: 'col', textContent: 'Flow'}),
          el('th', {role: 'columnheader', scope: 'col', textContent: 'Kit'}),
          el('th', {role: 'columnheader', scope: 'col', textContent: 'Consequence'})
        )),
        el('tbody', {role: 'rowgroup'}, ...(flowRows.length ? flowRows : [el('tr', {role: 'row'}, el('td', {role: 'cell', colspan: '3', textContent: 'No flows exported.'}))]))
      )
    )
  )
}

async function loadFleetExecutions(inst, cursor = 0) {
  const body = $('#fleet-detail-body')
  body.replaceChildren(el('p', {className: 'muted', textContent: 'Loading executions (blobs=0)…'}))
  const data = await getJSON('/api/fleet/' + encodeURIComponent(inst.target_id) + '/executions?limit=20&cursor=' + cursor)
  const rows = (data.executions || []).map(ex => {
    const statusCls = ex.status === 'failed' ? 'status-bad' : (ex.status === 'awaiting_approval' ? 'status-warn' : 'status-ok')
    const btn = el('button', {
      className: 'compact-btn',
      'data-fleet-log-target': inst.target_id,
      'data-fleet-log-id': ex.execution_id,
      textContent: 'Logs'
    })
    return el('tr', {role: 'row'},
      el('td', {role: 'cell', 'data-label': 'Run ID'}, el('code', {textContent: ex.execution_id})),
      el('td', {role: 'cell', 'data-label': 'Kit / Flow'}, el('strong', {textContent: ex.flow}), el('small', {textContent: ex.kit || ''})),
      el('td', {role: 'cell', 'data-label': 'Status', className: 'nowrap'},
        el('span', {className: 'status-pill ' + statusCls, textContent: ex.status}),
        ex.error_message ? el('small', {className: 'verdict-bad', textContent: ex.error_message}) : null
      ),
      el('td', {role: 'cell', 'data-label': 'Logs', className: 'nowrap'}, btn)
    )
  })
  const logBox = el('div', {id: 'fleet-log-viewer', className: 'group-card'},
    el('h3', {textContent: 'Execution log snapshot'}),
    el('p', {className: 'muted', textContent: 'Select Logs on any execution row to inspect its bounded JSON log snapshot.'})
  )
  const pager = data.next_cursor
    ? el('button', {className: 'compact-btn', 'data-fleet-next-cursor': String(data.next_cursor), textContent: 'Next page'})
    : null
  body.replaceChildren(...[
    el('p', {className: 'muted', textContent: 'Paginated execution ledger (blobs=0 · Coverage: ' + (data.coverage_label || data.coverage) + ').'}),
    el('div', {className: 'table-wrap'},
      el('table', {role: 'table'},
        el('caption', {textContent: 'Executions (' + (data.executions?.length || 0) + ')'}),
        el('thead', {role: 'rowgroup'}, el('tr', {role: 'row'},
          el('th', {role: 'columnheader', scope: 'col', textContent: 'Run ID'}),
          el('th', {role: 'columnheader', scope: 'col', textContent: 'Kit / Flow'}),
          el('th', {role: 'columnheader', scope: 'col', textContent: 'Status'}),
          el('th', {role: 'columnheader', scope: 'col', textContent: 'Logs'})
        )),
        el('tbody', {role: 'rowgroup'}, ...(rows.length ? rows : [el('tr', {role: 'row'}, el('td', {role: 'cell', colspan: '4', textContent: 'No executions recorded.'}))]))
      )
    ),
    pager,
    logBox
  ].filter(Boolean))
}

async function loadFleetExecutionLogs(targetId, executionId) {
  const viewer = $('#fleet-log-viewer')
  if (!viewer) return
  viewer.replaceChildren(el('h3', {textContent: 'Execution log snapshot · ' + executionId}), el('p', {className: 'muted', textContent: 'Loading logs…'}))
  const data = await getJSON('/api/fleet/' + encodeURIComponent(targetId) + '/executions/' + encodeURIComponent(executionId) + '/logs')
  const items = (data.logs || []).map((line, i) =>
    el('li', {textContent: (i + 1) + '. [' + (line.level || 'info').toUpperCase() + '] ' + line.message})
  )
  viewer.replaceChildren(
    el('h3', {textContent: 'Execution log snapshot · ' + executionId}),
    el('small', {textContent: 'Source: ' + data.source_label}),
    items.length ? el('ul', {className: 'log-list'}, ...items) : el('p', {className: 'muted', textContent: 'No log lines recorded for this execution.'})
  )
}

// --- Pillar 3: Ops-Base Yin-Yang Kit Lifecycle ---

async function loadOpsBase(force = false) {
  if (opsBaseData && !force) {
    renderOpsBaseTable()
    return
  }
  opsBaseData = await getJSON('/api/opsbase')
  renderOpsBaseTable()
}

function filteredOpsBase() {
  const kits = opsBaseData?.kits || []
  if (opsFilter === 'all') return kits
  if (opsFilter === 'flagged') return kits.filter(k => Boolean(k.candidate))
  return kits.filter(k => k.stage === opsFilter)
}

function badgeForLevel(kind, value) {
  if (kind === 'risk') {
    return value === 'high' ? 'status-bad' : value === 'medium' ? 'status-warn' : 'status-ok'
  }
  if (kind === 'readiness') {
    return value === 'ready' ? 'status-ok' : value === 'needs_work' ? 'status-warn' : 'status-neutral'
  }
  return value === 'high' ? 'status-ok' : 'status-neutral'
}

function renderOpsBaseTable() {
  const tbody = $('#opsbase-rows')
  if (!tbody) return
  if (!opsBaseData?.configured) {
    tbody.replaceChildren(el('tr', {role: 'row'},
      el('td', {role: 'cell', 'data-label': 'Ops-Base', colspan: '6', textContent: 'No Ops-Base repository configured yet (P12 live backend wiring ready). Enter Demo Mode to explore the Yin-Yang Kit Lifecycle.'})
    ))
    return
  }
  const list = filteredOpsBase()
  if (!list.length) {
    tbody.replaceChildren(el('tr', {role: 'row'},
      el('td', {role: 'cell', 'data-label': 'Ops-Base', colspan: '6', textContent: 'No kits in this lifecycle stage.'})
    ))
    return
  }
  const rows = list.map(kit =>
    el('tr', {role: 'row'},
      el('td', {role: 'cell', 'data-label': 'Kit'},
        el('strong', {textContent: kit.name}),
        el('small', {textContent: kit.revision + (kit.candidate ? ' · Flagged (' + kit.candidate.state + ')' : '')})
      ),
      el('td', {role: 'cell', 'data-label': 'Stage', className: 'nowrap'},
        el('span', {className: 'status-pill status-neutral', textContent: kit.stage})
      ),
      el('td', {role: 'cell', 'data-label': 'Demand', className: 'nowrap'},
        el('span', {className: 'status-pill ' + badgeForLevel('demand', kit.demand), textContent: kit.demand})
      ),
      el('td', {role: 'cell', 'data-label': 'Readiness', className: 'nowrap'},
        el('span', {className: 'status-pill ' + badgeForLevel('readiness', kit.readiness), textContent: kit.readiness})
      ),
      el('td', {role: 'cell', 'data-label': 'Risk', className: 'nowrap'},
        el('span', {className: 'status-pill ' + badgeForLevel('risk', kit.risk), textContent: kit.risk})
      ),
      el('td', {role: 'cell', 'data-label': 'Inspect', className: 'nowrap'},
        el('button', {className: 'compact-btn', 'data-ops-inspect': kit.id, textContent: 'Inspect'})
      )
    )
  )
  tbody.replaceChildren(...rows)
}

function inspectOpsBaseKit(kitId, triggerBtn) {
  const kit = (opsBaseData?.kits || []).find(k => k.id === kitId)
  if (!kit) return
  clearSelected()
  selected = triggerBtn
  triggerBtn?.closest('tr')?.classList.add('selected-row')
  const nodes = [
    metaDL([
      ['Stage', kit.stage],
      ['Source', kit.source_label || '—'],
      ['Revision', kit.revision || '—'],
      ['Tested revision', (kit.tested_revision || 'None') + (kit.tests_match_revision ? ' (matches)' : ' (stale)')],
      ['Demand', kit.demand],
      ['Readiness', kit.readiness],
      ['Risk', kit.risk],
      ['Deployed targets', (kit.deployed_targets || []).join(', ') || 'None']
    ])
  ]
  if (kit.pulse) {
    nodes.push(el('div', {className: 'group-card'},
      el('h3', {textContent: 'Companion pulse (' + kit.pulse.window_days + 'd)'}),
      el('p', {textContent: kit.pulse.runs + ' runs (' + kit.pulse.successful + ' succeeded) across ' + kit.pulse.active_days + ' active days · Tests: ' + kit.pulse.test_status + ' (' + kit.pulse.test_count + ')'})
    ))
  }
  if (kit.overlap_kit_ids?.length) {
    nodes.push(el('p', {className: 'warning', textContent: 'Overlap detected with existing kit(s): ' + kit.overlap_kit_ids.join(', ')}))
  }
  if (kit.candidate) {
    nodes.push(el('div', {className: 'scope-box'},
      el('strong', {textContent: 'Server Migration Candidate (' + kit.candidate.state + ')'}),
      el('p', {textContent: 'Destination: ' + kit.candidate.destination_target + ' · ' + kit.candidate.reason}),
      el('small', {textContent: 'Draft candidate only — flagging never mutates or deploys to any Sentinel Server.'})
    ))
  } else {
    nodes.push(el('p', {className: 'muted', textContent: 'Flagging records a draft migration candidate only — it does not deploy or mutate any Sentinel Server.'}))
    nodes.push(el('button', {className: 'primary', 'data-ops-flag': kit.id, textContent: 'Flag for Server Migration'}))
  }
  showNodes('Kit · ' + kit.name, nodes)
}

// --- Click & Action Delegation ---

async function handleButton(b) {
  const d = b.dataset
  if (b.id === 'attention-btn') {
    const open = popover.hidden
    popover.hidden = !open
    attentionBtn.setAttribute('aria-expanded', open ? 'true' : 'false')
    return
  }
  if (b.id === 'attention-close') {
    closePopover(true)
    return
  }
  if (b.id === 'inspector-close' || b.id === 'close') {
    closeInspector(true)
    return
  }
  if (d.meshTab) {
    location.hash = 'mesh/' + d.meshTab
    return
  }
  if (d.reviewTab) {
    setReviewTab(d.reviewTab)
    return
  }
  if (d.fleetFilter) {
    fleetFilter = d.fleetFilter
    for (const btn of $$('[data-fleet-filter]')) {
      btn.setAttribute('aria-selected', btn.dataset.fleetFilter === fleetFilter ? 'true' : 'false')
    }
    renderFleetTable()
    return
  }
  if (d.fleetSelect) {
    selectFleetInstance(d.fleetSelect)
    return
  }
  if (d.fleetTab) {
    setFleetTab(d.fleetTab)
    return
  }
  if (d.fleetNextCursor) {
    const inst = (fleetData?.instances || []).find(i => i.target_id === selectedFleetId)
    if (inst) await loadFleetExecutions(inst, Number(d.fleetNextCursor))
    return
  }
  if (d.fleetLogTarget && d.fleetLogId) {
    await loadFleetExecutionLogs(d.fleetLogTarget, d.fleetLogId)
    return
  }
  if (d.opsFilter) {
    opsFilter = d.opsFilter
    for (const btn of $$('[data-ops-filter]')) {
      btn.setAttribute('aria-selected', btn.dataset.opsFilter === opsFilter ? 'true' : 'false')
    }
    renderOpsBaseTable()
    return
  }
  if (d.opsInspect) {
    inspectOpsBaseKit(d.opsInspect, b)
    return
  }
  if (d.opsFlag) {
    const res = await post('opsbase/flag', {kit_id: d.opsFlag, destination_target: 'Operations'})
    opsBaseData = {...opsBaseData, kits: res.kits}
    $('#opsbase-status').replaceChildren(el('div', {className: 'scope-box', textContent: res.message}))
    renderOpsBaseTable()
    inspectOpsBaseKit(d.opsFlag, selected)
    return
  }
  if (d.fleet) return fleetReview(d.fleet)
  if (d.track) {
    progressButton.hidden = false
    sessionStorage.tutorial = 'open'
    if (d.track === 'yinyang') {
      if (!$('[data-fleet="companion"]')) return reload('source/switch', {source: 'demo'}, 'reviews')
      location.hash = 'reviews'
      return fleetReview('companion')
    }
    if (!$('#sn-overview')) return reload('source/switch', {source: 'demo'}, 'fleet')
    if ($('[data-fleet="companion"]')) await post('demo/action', {action: 'server'})
    location.hash = 'fleet'
    return
  }
  if (b.id === 'advance-run') {
    await post('demo/action', {action: 'execution'})
    return supervise('executions')
  }
  if (d.read) return supervise(d.read)
  if (d.from) {
    clearSelected()
    selected = b
    const row = b.closest('tr') || b
    row.classList.add('selected-row')
    const a = await post('why', {from: d.from, to: d.to, service: d.service})
    if (selected !== b) return
    renderWhy(a, d)
    const state = await (await fetch('/api/onboarding')).json()
    if (state.Provenance.Generation !== generation) return location.reload()
    for (const li of tutorial.querySelectorAll('li')) li.querySelector('strong').textContent = state.States[li.dataset.check] === 'completed' ? '✓ Completed' : (state.States[li.dataset.check] || '')
    const counts = tutorial.querySelectorAll('p')
    counts[0].textContent = 'Practised in demo · ' + Object.keys(state.Progress.demo_completed || {}).length + '/4'
    counts[1].textContent = 'Verified on real target · ' + Object.keys(state.Progress.real_verified || {}).length + '/4'
  } else if (d.peer) {
    clearSelected()
    selected = b
    const row = b.closest('tr') || b
    row.classList.add('selected-row')
    const peerName = d.peerName || d.peer
    const flows = $$('.edge').filter(e => [e.dataset.from, e.dataset.to].includes(d.peer))
    const nodes = [
      el('p', {}, el('strong', {textContent: 'Full device ID: '}), el('code', {textContent: d.peer})),
      el('h3', {textContent: 'Connected grants (' + flows.length + ')'}),
      ...(flows.length ? flows.map(e => el('p', {textContent: e.getAttribute('aria-label').slice(4)})) : [el('p', {textContent: 'No recorded grants for this peer.'})])
    ]
    showNodes('Peer · ' + peerName, nodes)
  } else if (d.source) await reload('source/switch', {source: d.source}, 'mesh/overview')
  else if (d.action) await reload('demo/action', {action: d.action}, d.action === 'revoke' ? 'mesh/trust' : '')
  else if (d.step) await reload('onboarding/step', {step: d.step}, d.step === 'source' ? 'mesh/topology' : '')
  else switch (b.id) {
    case 'progress':
    case 'help': tutorial.showModal(); break
    case 'dismiss': tutorial.close(); break
    case 'configured': await inspectBundle(); break
    case 'hints': await reload('preferences/hints', {enabled: b.textContent.includes('OFF')}); break
    case 'start':
      sessionStorage.tutorial = 'open'
      progressButton.hidden = false
      if (!$('[data-step="source"]')) await reload('source/switch', {source: 'demo'}, 'mesh/overview')
      else location.hash = 'mesh/overview'
  }
}

document.addEventListener('click', e => {
  if (popover && !popover.hidden && !e.target.closest('#attention-popover,#attention-btn')) {
    closePopover(false)
  }
  const button = e.target.closest('button')
  if (button) {
    handleButton(button).catch(fail)
    return
  }
  const link = e.target.closest('nav[aria-label="Main"] a')
  if (link && link.hash === location.hash) navigate()
  if (e.target.closest('#attention-popover a')) closePopover(false)
})

let events
function subscribe() {
  const cursor = BigInt(document.body.dataset.cursor || '0')
  events = new EventSource('/api/events')
  events.addEventListener('resync', () => location.reload())
  for (const topic of ['source','cluster','clock','relay','quorum','grant','reset','snapshot']) {
    events.addEventListener(topic, e => {
      if (BigInt(e.lastEventId) > cursor || JSON.parse(e.data).Provenance.Generation !== generation) {
        events.close()
        location.reload()
      }
    })
  }
}
subscribe()

// --- Legacy Guided Tutorial 2 (Sentinel Supervision) ---

async function supervise(path) {
  const panel = $('#sn-' + path)
  const headers = authHeaders()
  async function read(route, signal) {
    const response = await fetch('/api/sentinel/' + route, {headers, signal})
    if (!response.ok) throw Error(await response.text())
    return response
  }
  async function progress() {
    const state = await (await fetch('/api/onboarding')).json()
    if (state.Provenance.Generation !== generation) return location.reload()
    for (const item of $$('#sn-list li')) {
      item.querySelector('strong').textContent = state.States[item.dataset.check] || ''
    }
    const p = state.SentinelProgress
    $('#sn-progress').textContent = 'Demo ' + Object.keys(p.demo_completed || {}).length +
      '/4 · Verified ' + Object.keys(p.real_verified || {}).length + '/4'
  }
  panel.replaceChildren(el('p', {className: 'muted', textContent: 'Reading…'}))
  $('#error').textContent = ''
  let signal
  if (path === 'executions') {
    logController?.abort()
    logController = new AbortController()
    signal = logController.signal
  }
  try {
    const result = await (await read(path, signal)).json()
    const obs = result.Kit || result
    if (obs.Provenance.Generation !== generation) return location.reload()
    const v = obs.Value
    const sourceLabel = obs.Banner ? 'DEMO · Synthetic' : ('LIVE · ' + obs.Provenance.ProfileID)
    const warnNode = obs.Verification === 0 ? el('p', {className: 'warning', textContent: 'Unverified transport — treat as advisory.'}) : null
    switch (path) {
      case 'overview': {
        const ed = editionName(v.Identity.Product)
        if ($('#sn-edition')) $('#sn-edition').textContent = ed
        if ($('#sn-instance')) $('#sn-instance').textContent = v.Identity.ID || obs.Provenance.InstanceID
        const ops = v.Operations || v.Features || []
        const workflowOps = ops.filter(x => ['kits','flows','executions','logs'].includes(x))
        const govOps = ops.filter(x => !workflowOps.includes(x))
        panel.replaceChildren(
          ...(warnNode ? [warnNode] : []),
          metaDL([
            ['Edition', ed],
            ['Instance', v.Identity.ID || obs.Provenance.InstanceID],
            ['Data source', sourceLabel]
          ]),
          el('div', {className: 'group-grid'},
            el('div', {className: 'group-card'},
              el('h3', {textContent: 'Workflows & Durability'}),
              el('p', {textContent: 'Supported operations: ' + (workflowOps.length ? workflowOps.join(', ') : ops.join(', '))}),
              el('p', {textContent: 'Durable execution ledger: ' + (v.durable_ledger ? 'Enabled' : 'Disabled')})
            ),
            el('div', {className: 'group-card'},
              el('h3', {textContent: 'Triggers & Governance'}),
              el('p', {textContent: 'Dynamic external triggers: ' + (v.dynamic_triggers ? 'Enabled (Server Edition)' : 'Disabled (local Companion mode)')}),
              el('p', {textContent: 'Governance APIs: ' + (govOps.length ? govOps.join(', ') : 'Read-only status')})
            )
          )
        )
        break
      }
      case 'kits': {
        panel.replaceChildren(
          ...(warnNode ? [warnNode] : []),
          metaDL([
            ['Kit', v.Name + ' (' + v.Revision + ')'],
            ['Flow', result.Flow.Value.Name],
            ['Data source', sourceLabel + (obs.CompatMode ? ' · Compatibility mode' : '')],
            ['Allowed outbound origins', (v.Origins || []).join(', ') || 'None'],
            ['Opaque secret handle', v.secret_ref || 'None'],
            ['Triggers', (v.Triggers || []).join(', ') || 'Manual'],
            ['Stores', (v.Stores || []).join(', ') || 'None']
          ])
        )
        break
      }
      case 'license': {
        panel.replaceChildren(
          ...(warnNode ? [warnNode] : []),
          metaDL([
            ['Edition', editionName(v.Product)],
            ['Tier / Plan', [v.Tier, v.Edition].filter(Boolean).join(' / ')],
            ['Status', v.Status],
            ['Data source', sourceLabel],
            ['Expires', v.Expires && !v.Expires.startsWith('0001') ? v.Expires : 'Not set'],
            ['Grace period', v.Grace && !v.Grace.startsWith('0001') ? v.Grace : 'None']
          ])
        )
        break
      }
      case 'executions': {
        const summary = metaDL([
          ['Run ID', v.ID],
          ['Flow', v.Flow],
          ['Current status', v.Status],
          ['Durable ledger', v.Durable ? 'Yes (survives restart)' : 'No'],
          ['Data source', sourceLabel]
        ])
        const logHeading = el('h3', {textContent: 'Execution logs'})
        const logList = el('ul', {className: 'log-list'})
        panel.replaceChildren(...(warnNode ? [warnNode] : []), summary, logHeading, logList)
        const stream = await read('executions/' + encodeURIComponent(v.ID) + '/logs', signal)
        const reader = stream.body.pipeThrough(new TextDecoderStream()).getReader()
        let pending = ''
        const lines = []
        await progress()
        while (true) {
          const {done, value} = await reader.read()
          if (signal.aborted) return
          if (done) {
            if (!lines.length) throw Error('No logs available')
            return
          }
          const parts = (pending + value).split('\n')
          pending = parts.pop()
          for (const part of parts) {
            if (!part) continue
            const line = JSON.parse(part)
            if (line.Provenance.Generation !== generation) return location.reload()
            lines.push({msg: line.Value.Message, at: line.Value.Time})
            if (lines.length > 100) lines.shift()
          }
          logList.replaceChildren(...lines.map((row, idx) =>
            el('li', {textContent: (idx + 1) + '. ' + row.msg + (row.at && !row.at.startsWith('0001') ? '  [' + row.at + ']' : '')})
          ))
        }
      }
    }
    await progress()
  } catch (error) {
    if (signal?.aborted) return
    panel.replaceChildren(el('p', {className: 'warning', textContent: 'Read unavailable'}))
    throw error
  }
}

// --- Pillar 4: Reviews (C3 Approvals) ---

function fleetProgress(states) {
  let count = 0
  for (const li of $$('#fleet-list li')) {
    const state = states[li.dataset.check] || ''
    li.querySelector('strong').textContent = state
    if (state === 'completed') count++
  }
  $('#fleet-progress').textContent = 'Demo ' + count + '/4'
}

function renderReviewHistory() {
  const list = $('#review-history-list')
  if (!list) return
  if (!reviewHistory.length) {
    list.replaceChildren(el('p', {className: 'muted', textContent: 'Decisions recorded during this session appear here.'}))
    return
  }
  list.replaceChildren(...reviewHistory.map(item =>
    el('div', {className: 'approval-card'},
      el('div', {className: 'approval-head'},
        el('span', {className: 'status-pill ' + (item.approved ? 'status-ok' : 'status-bad'), textContent: item.approved ? 'Approved (consent recorded)' : 'Denied'}),
        el('small', {textContent: item.target})
      ),
      el('p', {textContent: item.operation}),
      el('small', {textContent: item.receipt})
    )
  ))
}

async function fleetReview(step) {
  const box = $('#inbox')
  box.replaceChildren()
  let data
  if (step === 'review') {
    data = await getJSON('/api/approvals')
    const now = data.Banner ? Date.parse(data.Now) : Date.now()
    countVersion++
    setCount((data.Requests || []).filter(r => r.Pending && Date.parse(r.Expires) > now).length)
  } else data = await post('approvals/' + step)
  fleetProgress(data.States)
  if (data.Message) {
    box.append(el('div', {className: 'scope-box', textContent: data.Message}))
  } else if (!data.Requests?.length) {
    box.append(el('p', {textContent: 'No pending C3 approval requests.'}))
  }
  for (const r of data.Requests || []) {
    const card = el('div', {className: 'approval-card'})
    const isDemo = Boolean(data.Banner)
    card.append(
      el('div', {className: 'approval-head'},
        el('span', {className: isDemo ? 'badge badge-demo' : 'badge badge-live', textContent: isDemo ? 'SIMULATED DECISION (Demo)' : 'LIVE C3 DECISION'}),
        el('span', {className: 'verdict-pill verdict-warn', textContent: 'C3 · Human approval required'})
      ),
      el('h2', {textContent: r.Requester + ' wants to "' + r.Operation + '" on ' + r.Target}),
      metaDL([
        ['Requested by', r.Requester + ' (via ' + r.Issuer + ')'],
        ['Affected target', r.Target],
        ['Proposed action', r.Operation],
        ['Kit & allowed origin', r.KitRevision + ' · ' + r.AllowedOrigin],
        ['Opaque secret handle', r.SecretRef],
        ['Decision scope', isDemo ? 'Simulated only (no real system touched)' : ('Live profile ' + r.ProfileID)]
      ]),
      el('p', {className: 'warning', textContent: 'Approval records your consent only. It does not start execution.'}),
      el('details', {},
        el('summary', {textContent: 'Technical binding details'}),
        metaDL([
          ['Request ID', r.ID],
          ['Intent digest', r.IntentDigest],
          ['Profile / Instance', r.ProfileID + ' / ' + r.Provenance.InstanceID],
          ['Generation', generation],
          ['Expires', r.Expires]
        ])
      )
    )
    const timer = el('p', {className: 'muted'})
    const result = el('p', {className: 'demo-state'})
    const actions = el('div', {className: 'approval-actions'})
    card.append(timer, actions, result)
    box.append(card)
    const action = (label, primary, fn) => {
      const b = el('button', {className: primary ? 'primary' : '', textContent: label})
      b.onclick = () => fn().catch(fail)
      actions.append(b)
    }
    async function decide(approve) {
      const vote = {ID:r.ID, ProfileID:r.ProfileID, Intent:r.IntentDigest, IntentDigest:r.IntentDigest,
        Provenance:r.Provenance, Nonce:r.Nonce, Approve:approve, Decision:approve?'approved':'denied'}
      const path = 'approvals/' + encodeURIComponent(r.ID)
      const receipt = await post(path + '/decide', vote)
      actions.replaceChildren()
      timer.remove()
      result.textContent = receipt.Message
      reviewHistory.unshift({approved: approve, target: r.Target, operation: r.Operation, receipt: receipt.Message})
      renderReviewHistory()
      fleetProgress(receipt.States)
      refreshCount()
      if (isDemo) action('Test replay protection (try submitting again)', false, async () => {
        result.textContent = receipt.Message + ' — ' + (await post(path + '/replay-test', vote)).Message
      })
    }
    if (r.Pending) {
      action(isDemo ? 'Simulate approval (records consent only)' : 'Approve (records consent only)', true, () => decide(true))
      action(isDemo ? 'Simulate denial' : 'Deny request', false, () => decide(false))
      function remaining() {
        if (!timer.isConnected) return
        const seconds = Math.ceil((Date.parse(r.Expires) - (isDemo ? Date.parse(data.Now) : Date.now()))/1000)
        timer.textContent = seconds > 0 ? 'Expires in ' + seconds + 's' + (isDemo ? ' (demo clock)' : '') : 'Expired'
        if (seconds <= 0) {
          actions.querySelectorAll('button').forEach(b => b.disabled = true)
          if (!isDemo && r.Pending) refreshCount()
        }
        else if (!isDemo) setTimeout(remaining, 1000)
      }
      remaining()
    }
  }
}
