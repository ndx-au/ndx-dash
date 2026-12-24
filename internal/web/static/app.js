const $ = selector => document.querySelector(selector)
const generation = Number(document.body.dataset.generation)
const tutorial = $('#tutorial')
const drawer = $('#drawer')
let selected, logController
function layout() {
  $('#side').hidden = drawer.hidden && !tutorial.open
}
function navigate() {
  logController?.abort()
  const section = [...document.querySelectorAll('section')].find(s => '#' + s.id === location.hash) || $('#welcome')
  for (const s of document.querySelectorAll('section')) s.hidden = s !== section
  for (const a of document.querySelectorAll('nav a')) {
    if (a.hash === '#' + section.id) a.setAttribute('aria-current', 'page')
    else a.removeAttribute('aria-current')
  }
  drawer.hidden = true
  selected = null
  layout()
  window.scrollTo(0,0)
}
tutorial.open = sessionStorage.tutorial === 'open'
tutorial.ontoggle = () => {
  sessionStorage.tutorial = tutorial.open ? 'open' : ''
  layout()
}
window.onhashchange = navigate
navigate()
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
function show(title, lines) {
  $('#direction').textContent = title
  $('#verdict').replaceChildren(...lines.map(text => {
    const p = document.createElement('p')
    p.textContent = text
    return p
  }))
  drawer.hidden = false
  layout()
  drawer.focus()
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
    ...(o.Value.Edges || []).map(g => g.From + ' → ' + g.To + ' / ' + g.Service + (g.Revoked ? ' · Revoked' : '')),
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
async function click(b) {
  const d = b.dataset
  if (d.fleet) return fleet(d.fleet)
  if (d.track) {
    tutorial.open = true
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
    selected = b
    const a = await post('why',d)
    if (selected !== b) return
    show('Edge grant · ' + d.from + ' → ' + d.to + ' / ' + d.service,
      [a.Verdict,a.Reason,...a.Checks.map(c => (c.Passed ? '✓ Pass · ' : '✗ Fail · ') + c.Name)])
    const state = await (await fetch('/api/onboarding')).json()
    if (state.Provenance.Generation !== generation) return location.reload()
    for (const li of tutorial.querySelectorAll('li')) li.querySelector('strong').textContent = state.States[li.dataset.check] === 'completed' ? '✓ Completed' : (state.States[li.dataset.check] || '')
    const counts = tutorial.querySelectorAll('p')
    counts[0].textContent = 'Practised in demo · ' + Object.keys(state.Progress.demo_completed || {}).length + '/4'
    counts[1].textContent = 'Verified on real target · ' + Object.keys(state.Progress.real_verified || {}).length + '/4'
  } else if (d.peer) {
    selected = b
    const flows = [...document.querySelectorAll('.edge')].filter(e => [e.dataset.from,e.dataset.to].includes(d.peer))
    show('Peer · ' + d.peer,flows.length ? flows.map(e => e.getAttribute('aria-label').slice(4)) : ['No recorded grants'])
  } else if (d.source) await reload('source/switch',d,'overview')
  else if (d.action) await reload('demo/action',d,d.action === 'revoke' ? 'dns' : '')
  else if (d.step) await reload('onboarding/step',d,d.step === 'source' ? 'topology' : '')
  else switch (b.id) {
    case 'close': drawer.hidden = true; layout(); selected?.focus(); selected = null; break
    case 'configured': await inspect(); break
    case 'hints': await reload('preferences/hints',{enabled:b.textContent.includes('OFF')}); break
    case 'help': tutorial.open = !tutorial.open; layout(); if (tutorial.open) tutorial.querySelector('summary').focus(); break
    case 'start':
      sessionStorage.tutorial = 'open'
      tutorial.open = true
      if (!$('[data-step="source"]')) await reload('source/switch',{source:'demo'},'overview')
      else location.hash = 'overview'
  }
}
document.addEventListener('click', e => {
  const button = e.target.closest('button')
  if (button) click(button).catch(fail)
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
  panel.textContent = 'Reading…'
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
    const warning = obs.Verification === 0 ? 'Unverified · ' : ''
    switch (path) {
      case 'overview':
        panel.textContent = warning + v.Identity.Product + ' · ' + (v.Operations || v.Features).join(', ') +
          '\nDurable ledger ' + v.durable_ledger + ' · Dynamic triggers ' + v.dynamic_triggers
        break
      case 'kits':
        panel.textContent = warning + v.Name + ' · ' + v.Revision + ' / ' + result.Flow.Value.Name +
          (obs.CompatMode ? ' · Compatibility mode' : '') + '\nAllowed origins ' + (v.Origins || []).join(', ') + '\n' + v.secret_ref +
          '\nTriggers ' + (v.Triggers || []).join(', ') + ' · Stores ' + (v.Stores || []).join(', ')
        break
      case 'license':
        panel.textContent = warning + [v.Tier,v.Edition,v.Product,v.Status].filter(Boolean).join(' / ') +
          ['Expires','Grace'].map(k => v[k].startsWith('0001') ? '' : '\n' + k + ' ' + v[k]).join('')
        break
      case 'executions': {
        panel.textContent = warning + v.ID + ' · ' + v.Flow + ' · Durable ' + v.Durable + ' · ' + v.Status
        const stream = await read('executions/' + encodeURIComponent(v.ID) + '/logs',signal)
        const reader = stream.body.pipeThrough(new TextDecoderStream()).getReader()
        let pending = ''
        const title = panel.textContent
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
            const line = JSON.parse(part)
            if (line.Provenance.Generation !== generation) return location.reload()
            lines.push(line.Value.Message)
            if (lines.length > 100) lines.shift()
          }
          panel.textContent = [title,...lines].join('\n')
        }
      }
    }
    await progress()
  } catch (error) {
    if (signal?.aborted) return
    panel.textContent = 'Read unavailable'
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
  } else data = await post('approvals/' + step)
  fleetProgress(data.States)
  if (data.Message) box.textContent = data.Message
  else if (!data.Requests?.length) box.textContent = 'No pending requests'
  for (const r of data.Requests || []) {
    const panel = document.createElement('div')
    panel.className = 'panel'
    const details = document.createElement('pre')
    details.textContent = [
      data.Banner, r.Issuer + ' · ' + r.ID + ' · C3 · Human approval required',
      'Requester · ' + r.Requester, 'Target · ' + r.Target, 'Operation · ' + r.Operation,
      'Sanitized arguments · ' + r.SecretRef, 'Kit · ' + r.KitRevision,
      'Allowed origin · ' + r.AllowedOrigin, 'Intent digest · ' + r.IntentDigest,
      'Profile · ' + r.ProfileID + ' / ' + r.Provenance.InstanceID + ' · Generation ' + generation,
      'Expires · ' + r.Expires
    ].filter(Boolean).join('\n')
    const timer = document.createElement('strong')
    const result = document.createElement('p')
    panel.append(details,timer,result)
    box.append(panel)
    const action = (label, fn) => {
      const b = document.createElement('button')
      b.textContent = label
      b.onclick = () => fn().catch(fail)
      panel.append(b)
    }
    async function decide(approve) {
      const vote = {ID:r.ID,ProfileID:r.ProfileID,Intent:r.IntentDigest,IntentDigest:r.IntentDigest,
        Provenance:r.Provenance,Nonce:r.Nonce,Approve:approve,Decision:approve?'approved':'denied'}
      const path = 'approvals/' + encodeURIComponent(r.ID)
      const receipt = await post(path + '/decide',vote)
      panel.querySelectorAll('button').forEach(b => b.remove())
      timer.remove()
      result.textContent = receipt.Message
      fleetProgress(receipt.States)
      if (data.Banner) action('Try replay', async () => {
        result.textContent = receipt.Message + '\n' + (await post(path + '/replay-test',vote)).Message
      })
    }
    if (r.Pending) {
      action(data.Banner?'Simulate approval':'Approve', () => decide(true))
      action(data.Banner?'Simulate denial':'Deny', () => decide(false))
      function remaining() {
        if (!timer.isConnected) return
        const seconds = Math.ceil((Date.parse(r.Expires) - (data.Banner?Date.parse(data.Now):Date.now()))/1000)
        timer.textContent = seconds > 0 ? seconds + 's remaining' + (data.Banner?' · demo clock':'') : 'Expired'
        if (seconds <= 0) panel.querySelectorAll('button').forEach(b => b.disabled = true)
        else if (!data.Banner) setTimeout(remaining,1000)
      }
      remaining()
    }
  }
}
