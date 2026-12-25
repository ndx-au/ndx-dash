const $ = selector => document.querySelector(selector)
const generation = Number(document.body.dataset.generation)
const tutorial = $('#tutorial')
const drawer = $('#drawer')
let selected, logController
const inventory = new Set(['peers', 'services', 'grants'])
const mainTabs = new Set(['overview', 'topology', 'approvals'])
const progressButton = $('#progress')
progressButton.hidden = sessionStorage.tutorial !== 'open'

function clearSelected() {
  for (const el of document.querySelectorAll('.selected-row')) el.classList.remove('selected-row')
}
function navigate() {
  logController?.abort()
  const id = location.hash.slice(1) || document.body.dataset.home
  const target = inventory.has(id) ? 'topology' : id
  const sections = [...document.querySelectorAll('article > section')]
  const section = sections.find(s => s.id === target) || $('#welcome')
  for (const s of sections) s.hidden = s !== section
  const tab = mainTabs.has(section.id) ? section.id : section.id === 'learn' ? 'overview' : 'more'
  for (const a of document.querySelectorAll('nav a')) {
    if (a.hash === '#' + tab) a.setAttribute('aria-current', 'page')
    else a.removeAttribute('aria-current')
  }
  drawer.close()
  tutorial.close()
  clearSelected()
  selected = null
  const heading = inventory.has(id) ? document.getElementById(id) : section.querySelector('h1')
  heading.tabIndex = -1
  heading.focus({preventScroll: true})
  if (inventory.has(id)) heading.scrollIntoView()
  else window.scrollTo(0, 0)
}
drawer.onclose = () => {
  clearSelected()
  selected?.focus({preventScroll: true})
  selected = null
}
tutorial.addEventListener('click', event => {
  if (event.target.closest('a,button')) tutorial.close()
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
    // A missing feed is different from an empty inbox.
  }
  if (version !== countVersion) return
  setCount(count)
}
function setCount(count) {
  if ($('#count')) {
    $('#count').textContent = count ?? '—'
    $('#count').title = count == null ? 'Approval count unavailable' : 'Pending requests'
  }
  $('#pending').hidden = !count
  $('#pending').textContent = count ? String(count) : ''
}
refreshCount()
document.addEventListener('visibilitychange', () => {
  if (!document.hidden) refreshCount()
})
function fail(error) {
  $('#error').textContent = error.message
  $('#error').scrollIntoView({block:'center'})
}
async function post(path, input = {}) {
  $('#error').textContent = ''
  const headers = {'X-CSRF-Token': document.body.dataset.token}
  let body = input
  if (!(input instanceof FormData)) {
    headers['Content-Type'] = 'application/json'
    body = JSON.stringify({...input,generation})
  }
  const response = await fetch('/api/' + path, {method:'POST',headers,body})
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
function showNodes(title, nodes) {
  $('#direction').textContent = title
  $('#verdict').replaceChildren(...nodes)
  drawer.showModal()
  drawer.scrollTop = 0
}
function show(title, lines) {
  showNodes(title, lines.map(text => el('p', {textContent: text})))
}
async function reload(path, input, hash) {
  events.close()
  try { await post(path, input) } catch (error) { subscribe(); throw error }
  if (hash) location.hash = hash
  location.reload()
}
async function inspect(data) {
  $('#result').textContent = ''
  const o = await post('inspect',data)
  const s = o.Status
  $('#result').textContent = [
    'SourceOffline · ' + s.Verification + ' · ' + s.Freshness,
    'Generation ' + s.Generation + ' · ' + s.PeerCount + ' peers · ' + s.ServiceCount + ' services',
    ...(s.Warnings || []),
    ...(o.Value.Edges || []).map(g => (g.FromName || g.From) + ' → ' + (g.ToName || g.To) + ' / ' + g.Service + (g.Revoked ? ' · Revoked' : '')),
    JSON.stringify(o.Value,null,2)
  ].join('\n')
}
if ($('form')) $('form').onsubmit = e => {
  e.preventDefault()
  inspect(new FormData(e.target)).catch(fail)
}
if ($('#cluster-select')) $('#cluster-select').onchange = e => {
  reload('clusters/switch',{cluster_id:e.target.value},'overview').catch(fail)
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
    const li = el('li', {},
      el('strong', {textContent: (c.Passed ? '✓ Pass · ' : '✗ Fail · ') + c.Name}),
      c.Summary ? el('small', {textContent: c.Summary}) : null
    )
    ul.append(li)
  }
  nodes.push(el('h3', {textContent: 'Verification checks'}), ul)
  const tech = el('details', {},
    el('summary', {textContent: 'Technical identifiers'}),
    el('p', {}, el('strong', {textContent: 'Source: '}), el('code', {textContent: fromName + ' (' + (a.FromID || d.from) + ')'})),
    el('p', {}, el('strong', {textContent: 'Target: '}), el('code', {textContent: toName + ' (' + (a.ToID || d.to) + ')'})),
    el('p', {}, el('strong', {textContent: 'Service: '}), el('code', {textContent: a.Service || d.service}))
  )
  nodes.push(tech)
  showNodes(fromName + ' → ' + toName + ' · ' + (a.Service || d.service), nodes)
}
async function click(b) {
  const d = b.dataset
  if (d.fleet) return fleet(d.fleet)
  if (d.track) {
    progressButton.hidden = false
    sessionStorage.tutorial = 'open'
    if (d.track === 'yinyang') {
      if (!$('[data-fleet="companion"]')) return reload('source/switch',{source:'demo'},'approvals')
      location.hash = 'approvals'
      return fleet('companion')
    }
    if (!$('#sn-overview')) return reload('source/switch',{source:'demo'},'sentinel')
    if ($('[data-fleet="companion"]')) await post('demo/action',{action:'server'})
    location.hash = 'sentinel'
    return
  }
  if (b.id === 'advance-run') {
    await post('demo/action',{action:'execution'})
    return supervise('executions')
  }
  if (d.read) return supervise(d.read)
  if (d.from) {
    clearSelected()
    selected = b
    const row = b.closest('tr') || b
    row.classList.add('selected-row')
    const a = await post('why',{from: d.from, to: d.to, service: d.service})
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
    const flows = [...document.querySelectorAll('.edge')].filter(e => [e.dataset.from,e.dataset.to].includes(d.peer))
    const nodes = [
      el('p', {}, el('strong', {textContent: 'Full device ID: '}), el('code', {textContent: d.peer})),
      el('h3', {textContent: 'Connected grants (' + flows.length + ')'}),
      ...(flows.length ? flows.map(e => el('p', {textContent: e.getAttribute('aria-label').slice(4)})) : [el('p', {textContent: 'No recorded grants for this peer.'})])
    ]
    showNodes('Peer · ' + peerName, nodes)
  } else if (d.source) await reload('source/switch',{source: d.source},'overview')
  else if (d.action) await reload('demo/action',{action: d.action},d.action === 'revoke' ? 'dns' : '')
  else if (d.step) await reload('onboarding/step',{step: d.step},d.step === 'source' ? 'topology' : '')
  else switch (b.id) {
    case 'close': drawer.close(); break
    case 'progress':
    case 'help': tutorial.showModal(); break
    case 'configured': await inspect(); break
    case 'hints': await reload('preferences/hints',{enabled:b.textContent.includes('OFF')}); break
    case 'start':
      sessionStorage.tutorial = 'open'
      progressButton.hidden = false
      if (!$('[data-step="source"]')) await reload('source/switch',{source:'demo'},'overview')
      else location.hash = 'overview'
  }
}
document.addEventListener('click', e => {
  const button = e.target.closest('button')
  if (button) click(button).catch(fail)
  const link = e.target.closest('nav a')
  if (link && link.hash === location.hash) navigate()
})
let events
function subscribe() {
  const cursor = BigInt(document.body.dataset.cursor)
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

function metaDL(pairs) {
  const dl = el('dl', {className: 'meta-grid'})
  for (const [k, v] of pairs) {
    if (v === '' || v == null) continue
    dl.append(el('div', {}, el('dt', {textContent: k}), el('dd', {textContent: String(v)})))
  }
  return dl
}

async function supervise(path) {
  const panel = $('#sn-' + path)
  const headers = {'X-CSRF-Token':document.body.dataset.token,'X-Generation':String(generation)}
  async function read(route,signal) {
    const response = await fetch('/api/sentinel/' + route,{headers,signal})
    if (!response.ok) throw Error(await response.text())
    return response
  }
  async function progress() {
    const state = await (await fetch('/api/onboarding')).json()
    if (state.Provenance.Generation !== generation) return location.reload()
    for (const item of document.querySelectorAll('#sn-list li')) {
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
    const result = await (await read(path,signal)).json()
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
        const stream = await read('executions/' + encodeURIComponent(v.ID) + '/logs',signal)
        const reader = stream.body.pipeThrough(new TextDecoderStream()).getReader()
        let pending = ''
        const lines = []
        await progress()
        while (true) {
          const {done,value} = await reader.read()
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

function fleetProgress(states) {
  let count = 0
  for (const li of document.querySelectorAll('#fleet-list li')) {
    const state = states[li.dataset.check] || ''
    li.querySelector('strong').textContent = state
    if (state === 'completed') count++
  }
  $('#fleet-progress').textContent = 'Demo ' + count + '/4'
}
async function fleet(step) {
  const box = $('#inbox')
  box.replaceChildren()
  let data
  if (step === 'review') {
    const response = await fetch('/api/approvals', {headers:{
      'X-CSRF-Token':document.body.dataset.token, 'X-Generation':String(generation)
    }})
    if (!response.ok) throw Error(await response.text())
    data = await response.json()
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
      const vote = {ID:r.ID,ProfileID:r.ProfileID,Intent:r.IntentDigest,IntentDigest:r.IntentDigest,
        Provenance:r.Provenance,Nonce:r.Nonce,Approve:approve,Decision:approve?'approved':'denied'}
      const path = 'approvals/' + encodeURIComponent(r.ID)
      const receipt = await post(path + '/decide',vote)
      actions.replaceChildren()
      timer.remove()
      result.textContent = receipt.Message
      fleetProgress(receipt.States)
      refreshCount()
      if (isDemo) action('Test replay protection (try submitting again)', false, async () => {
        result.textContent = receipt.Message + ' — ' + (await post(path + '/replay-test',vote)).Message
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
        else if (!isDemo) setTimeout(remaining,1000)
      }
      remaining()
    }
  }
}