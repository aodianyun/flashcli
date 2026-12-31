import { tr, locale, setLanguage } from './i18n.js'
import { previewDevice } from './preview.js'
import { formatAnswer, testQuestion } from './answers.js'
import {
  scenes,
  sceneMatch,
  groupModels,
  todayMetrics,
  recentApps,
  chatContext,
  checks,
  diagnose,
  downloadAdvice,
  localVersion,
  validJob,
  mergeDownloads,
  transferProgress,
} from './workflows.js'
import { mountScope, scopeFit } from './market.js'
import { appGuide, appName, bindApps, clients, detectApps, appModelChoices, sourceMark } from './apps.js'
import { ic, modelMark, modelSprite } from './icons.js'
import { mountUsage, endToEndRate, requestSuccess, outcomeLabel, recordModel } from './usage.js'
import {
  validId,
  list,
  call,
  loginPath,
  verifyAccess,
  validateInventory,
  loginPayload,
  address,
  mergeModels,
  short,
  rootId,
  isLive,
  available,
  methods,
  removable,
  stopReason,
  warmReason,
  endpoint,
  states,
  usageStats,
  storageBytes,
} from './model.js'

const $ = (s) => document.querySelector(s),
  dialog = $('dialog')
const esc = (x) =>
  String(x ?? '—').replace(
    /[&<>"']/g,
    (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c],
  )
const num = (x) => (Number.isFinite(x) ? x.toLocaleString(locale, { maximumFractionDigits: 1 }) : '—')
const pct = (x) => (Number.isFinite(x) ? num(x) + '%' : '—')
function size(n) {
  if (!Number.isFinite(n)) return '—'
  const i = n <= 0 ? 0 : Math.min(4, Math.floor(Math.log(n) / Math.log(1024)))
  return num(n / 1024 ** i) + ' ' + ['B', 'KiB', 'MiB', 'GiB', 'TiB'][i]
}
const now = () => new Date().toLocaleTimeString(locale, { hour12: false })
const b = (action, text, icon = '', cls = 'btn', id = '', disabled = false) =>
  `<button type="button" class="${cls}" data-action="${action}" data-id="${esc(id)}" ${disabled ? 'disabled' : ''}>${ic(icon, 16)}${text}</button>`
const nav = (i, title) => b('nav', title, 'ChevronRight', 'link forward', i)
const kv = (k, v) => `<div class="kv"><span>${k}</span><span>${esc(v)}</span></div>`
const tag = (s, cls = '') => `<span class="tag ${cls}">${esc(tr(states[s]) || s || tr('未知'))}</span>`
const status = (s) =>
  tag(
    s,
    ['done', 'ready', 'preloaded'].includes(s)
      ? 'ok'
      : ['busy', 'starting', 'preloading', 'running'].includes(s)
        ? 'busy'
        : s === 'failed'
          ? 'bad'
          : '',
  )
const empty = (title, msg, link = '') =>
  `<div class="empty">${ic('Box', 32)}<b>${title}</b><p>${msg}</p>${link}</div>`
const metric = (label, value, icon) =>
  `<article class="metric"><div class="flex">${ic(icon, 18)}${label}</div><strong>${value}</strong></article>`
const logo = (dark = false) => `<img src="./FlashCLI.svg${dark ? '#flash-cli-wordmark' : ''}" alt="FlashCLI">`
let toastTimer
function tell(msg) {
  const el = $('#toast')
  el.textContent = msg
  el.hidden = false
  clearTimeout(toastTimer)
  toastTimer = setTimeout(() => (el.hidden = true), 3500)
}
const pages = ['运行概览', '用量统计', '本地模型', '模型广场', '下载任务', '应用接入', '模型测试', '系统管理']
const symbols = ['LayoutGrid', 'Chart', 'Box', 'Layers', 'Download', 'Cable', 'Pulse', 'Settings']
let session = null,
  scopePanel = null,
  usagePanel = null,
  view = 0,
  mode = 0
function getSaved() {
  try {
    return localStorage.getItem('flashcli.lastOrigin') || ''
  } catch {
    return ''
  }
}
function issue(err) {
  return (err.message === 'Failed to fetch' ? tr('控制台服务已断开，请重新启动。') : err.message) || tr('操作失败')
}
// Simulated metadata stays in its original form so it can follow language changes.
const deviceLabel = (value) => session?.demo ? tr(value) : value
function languagePicker() {
  return `<label class="language-picker">${ic('Globe', 16)}<span>${locale === 'en' ? 'English' : '中文'}</span>${ic('ChevronDown', 13)}
    <select id="language" aria-label="${tr('界面语言')}">
      <option lang="zh-CN" value="zh-CN" ${locale === 'zh-CN' ? 'selected' : ''}>简体中文</option>
      <option lang="en" value="en" ${locale === 'en' ? 'selected' : ''}>English</option>
    </select></label>`
}
function languageMetadata() {
  document.documentElement.lang = locale
  document.title = (offline ? tr('离线演示') + ' · ' : '') + 'FlashCLI · ' + tr('本地模型控制台')
}
function switchLanguage(next) {
  if (next === locale) return
  setLanguage(next)
  languageMetadata()
  $('#toast').hidden = true
  if (!session) {
    const previousMode = mode
    const form = $('#login')
    const helpOpen = !$('#connect-help').hidden
    const appsOpen = $('#local-apps')?.open
    gate($('#url').value, $('#auth-mode').value)
    if (!device) setMode(previousMode, false)
    for (const name of ['username', 'password', 'token']) $('#' + name).value = form.querySelector('#' + name).value
    $('#remember').checked = form.querySelector('#remember').checked
    if (helpOpen) $('#help-toggle').click()
    if (appsOpen) $('#local-apps').open = true
  } else {
    if (session.defaultPrompt) session.testText = tr('请用一句话介绍你的能力。')
    // Keep the mounted panel and its handlers, including date and request filters.
    const screen = $('#screen')
    shell()
    $('#screen').replaceWith(screen)
    $('h1').textContent = tr(pages[view])
    const active = document.querySelectorAll('nav button')[view]
    active.classList.add('on')
    active.setAttribute('aria-current', 'page')
    healthBar()
    if (usagePanel) usagePanel.localize()
    else render()
  }
  $('#language').focus({ preventScroll: true })
}
const device = document.body.dataset.transport === 'device'
const localApps = { installed: null, scanning: false, failed: false, canOpenAingDesk: false }
const defaultUrl = 'http://127.0.0.1:8790'
function gate(url = getSaved() || defaultUrl, authMode = 'account') {
  scopePanel?.dispose()
  scopePanel = null
  usagePanel?.dispose()
  usagePanel = null
  session?.abort.abort()
  if (session) session.token = ''
  session = null
  dialog.close()
  dialog.replaceChildren()
  document.body.className = ''
  if (device) url = location.origin
  mode = /localhost|127\.0\.0\.1|\[::1\]/.test(url) ? 0 : 1
  $('#app').innerHTML = `<main id="gate">
   <section class="intro"><div>
     ${logo(true)}
     <h1>${tr('本地模型控制台')}</h1>
     <p>${tr('连接 AIHost，集中管理本地模型和推理服务。')}<br>${tr('查看主机运行状态，跟踪各应用的调用记录与用量。')}</p>
     <ul>
       <li>${ic('Cpu', 19)}${tr('实时监控算力与内存')}</li>
       <li>${ic('Layers', 19)}${tr('下载、加载与测试模型')}</li>
       <li>${ic('Cable', 19)}${tr('接入第三方应用')}</li>
     </ul>
   </div></section>
   <form id="login" class="login" autocomplete="off">
   <div class="login-tools">${logo()}${languagePicker()}
     <div class="auth-picker">${ic('Lock', 16)}
       <select id="auth-mode" aria-label="${tr('身份验证方式')}"><option value="account">${tr('账号登录')}</option><option value="token">${tr('访问令牌')}</option><option value="none">${tr('免鉴权连接')}</option></select>
       ${ic('ChevronDown', 14)}
     </div>
   </div>
   <div class="login-heading"><h2>${tr('连接 FlashServer')}</h2><p id="guide"></p></div>
   <div class="seg" role="group" aria-label="${tr('连接方式')}">${[tr('本机'), tr('局域网'), tr('数据线直连')].map((s, i) => b('mode', s, ['Monitor', 'Wifi', 'Cable'][i], '', i)).join('')}</div>
   <div class="login-field"><label for="url">${tr('服务地址')}</label>
     <div>${ic('Server', 17)}<input id="url" required autocomplete="off" autocapitalize="none" spellcheck="false" value="${esc(url)}" placeholder="${tr('http://设备地址:8790')}"></div>
   </div>
   <div class="account-fields">
     <div class="login-field"><label for="username">${tr('账号')}</label>
       <div>${ic('User', 17)}<input id="username" value="admin" maxlength="128" autocapitalize="none" autocomplete="off" spellcheck="false" placeholder="${tr('请输入设备账号')}"></div>
     </div>
     <div class="login-field"><label for="password">${tr('密码')}</label>
       <div>${ic('Lock', 17)}<input id="password" type="password" autocomplete="off" spellcheck="false" autocapitalize="none" placeholder="${tr('请输入设备密码')}">
         <button type="button" id="reveal-password" aria-controls="password" aria-label="${tr('显示密码')}">${ic('EyeOff', 17)}</button>
       </div>
     </div>
   </div>
   <div class="login-field" id="token-field" hidden><label for="token">${tr('访问令牌')}</label>
     <div>${ic('Lock', 17)}<input id="token" type="password" autocomplete="off" placeholder="${tr('仅本次连接使用')}"></div>
   </div>
   <small id="anonymous-note" hidden>${tr('仅适用于明确关闭鉴权的设备。')}</small>
   <div class="login-options">
     <label class="inline"><input type="checkbox" id="remember" ${getSaved() ? 'checked' : ''}>${tr('仅记住服务地址')}</label>
     <button type="button" id="help-toggle" aria-controls="connect-help" aria-expanded="false">${tr('连接帮助')}</button>
   </div>
   <p id="connect-help" hidden>${tr('请先完成主机配网和初始化，确认 FlashServer 已启动。默认端口为 8790，也可粘贴以 /v1 结尾的地址。IPv6 地址请用方括号包裹。仅监听回环地址时，其他电脑无法访问。请使用可信网络，优先选择 HTTPS。控制台不保存密码或令牌。')}</p>
   <div class="error" id="reason" role="alert"></div><button class="primary" id="submit" type="submit"></button>
   ${device ? '' : `<div class="login-divider">${tr('或者')}</div>` + b('preview', tr('跳过连接，体验演示'), 'Play', 'btn preview')}
   ${
     device || offline
       ? ''
       : `<details id="local-apps"><summary aria-live="polite">${tr('正在识别本机应用…')}</summary>
   <p></p><small>${tr('仅检查本机常用安装位置，结果留在本机。')}</small> ${b('scanApps', tr('重新识别'), 'RefreshCw', 'link')}</details>`
   }
   </form></main>`
  $('#help-toggle').onclick = () => {
    const help = $('#connect-help')
    help.hidden = !help.hidden
    $('#help-toggle').setAttribute('aria-expanded', String(!help.hidden))
  }
  $('#reveal-password').onclick = () => showPassword($('#password').type === 'password')
  setMode(mode, false)
  if (device) {
    $('#login .seg').hidden = true
    $('#remember').closest('label').hidden = true
    $('#url').readOnly = true
    $('#guide').textContent = tr('已选中当前主机，连接后即可管理本地模型。')
    $('#connect-help').textContent =
      tr('请检查设备上的 FlashServer 是否就绪，并确认管理接口和推理网关使用同一来源。')
  }
  $('#auth-mode').value = authMode
  $('#auth-mode').onchange = updateCredentials
  $('#url').oninput = updateCredentials
  $('#username').oninput = updateCredentials
  updateCredentials()
  $('#login').onsubmit = connect
  scanApps()
}
function showPassword(visible) {
  $('#password').type = visible ? 'text' : 'password'
  const button = $('#reveal-password')
  button.setAttribute('aria-label', visible ? tr('隐藏密码') : tr('显示密码'))
  button.innerHTML = ic(visible ? 'Eye' : 'EyeOff', 17)
}
function updateCredentials() {
  const auth = $('#auth-mode').value
  const account = auth === 'account'
  $('.account-fields').hidden = !account
  $('#token-field').hidden = auth !== 'token'
  $('#anonymous-note').hidden = auth !== 'none'
  $('#username').required = $('#password').required = account
  $('#token').required = auth === 'token'
  $('#password').value = $('#token').value = $('#reason').textContent = ''
  showPassword(false)
  $('#submit').textContent = account ? tr('登录并连接') : tr('检测并连接')
}
function setMode(i, clear = true) {
  mode = i
  document.querySelectorAll('#login .seg button').forEach((el, j) => {
    el.classList.toggle('on', i === j)
    el.setAttribute('aria-pressed', String(i === j))
  })
  $('#guide').textContent = [
    tr('连接本机服务，管理这台电脑上的模型。'),
    tr('请填写同一可信局域网内主机的 IP 地址和服务端口。'),
    tr('请用数据线连接支持网络直连的设备，填写厂商提供的地址。'),
  ][i]
  if (clear) {
    $('#url').value = mode ? '' : defaultUrl
    updateCredentials()
  }
}
async function connect(event) {
  event.preventDefault()
  const form = $('#login'),
    btn = $('#submit')
  if (btn.disabled) return
  showPassword(false)
  const authMode = $('#auth-mode').value
  const conn = { device, authMode, token: authMode === 'token' ? $('#token').value.trim() : '' }
  const save = $('#remember').checked
  try {
    conn.url = address($('#url').value)
    const loopback = ['127.0.0.1', 'localhost', '[::1]'].includes(new URL(conn.url).hostname)
    if (!device && mode !== 0 && loopback) throw Error(tr('本机地址请使用“本机”连接。'))
    if (!device && !loopback && mode === 0) throw Error(tr('请切换至“局域网”或“数据线直连”并填写主机地址。'))
    const credentials = authMode === 'account' ? loginPayload($('#username').value, $('#password').value) : null
    if (authMode === 'token' && !conn.token) throw Error(tr('请输入访问令牌。'))
    $('#password').value = $('#token').value = ''
    form.querySelectorAll('button,input,select').forEach((x) => (x.disabled = true))
    $('#reason').textContent = ''
    btn.textContent = tr('正在检查设备…')
    const health = await call(conn, '/health')
    if (health.status !== 'ok') throw Error(tr('设备健康检查未通过，请核对地址。'))
    let snapshot = {}
    if (credentials) {
      btn.textContent = tr('正在登录…')
      const result = await call(conn, loginPath, credentials)
      conn.token = result.token
    } else {
      btn.textContent = tr('正在验证设备访问权限…')
      snapshot = await verifyAccess(conn)
    }
    if (!device)
      try {
        if (save) localStorage.setItem('flashcli.lastOrigin', conn.url)
        else localStorage.removeItem('flashcli.lastOrigin')
      } catch {}
    begin(conn, health, snapshot)
  } catch (err) {
    $('#reason').textContent = issue(err)
    form.querySelectorAll('button,input,select').forEach((x) => (x.disabled = false))
    btn.textContent = authMode === 'account' ? tr('重新登录') : tr('重新连接')
  }
}
function begin(conn, health, { local, system } = {}) {
  session = {
    ...conn,
    onUnauthorized() {
      if (session !== this) return
      gate(this.url, this.authMode)
      $('#reason').textContent = this.authMode === 'none' ? tr('设备要求鉴权，请使用账号或令牌连接。') : tr('登录已失效，请重新连接。')
    },
    health,
    local,
    system,
    pending: new Map(),
    synced: { local: local ? Date.now() : 0, system: system ? Date.now() : 0 },
    models: mergeModels(local),
    jobs: new Map(),
    jobFilter: '',
    submitting: new Set(),
    warming: new Map(),
    stats: [],
    expanded: new Set(),
    turns: [],
    concise: true,

    diagnostics: [],
    rejected: [],
    abort: new AbortController(),
    filter: '',
    marketQ: '',
    page: 1,
    updated: now(),
    failures: {},
    testText: tr('请用一句话介绍你的能力。'),
    defaultPrompt: true,
  }
  if (conn.demo)
    session.jobs.set('demo_failed', {
      id: 'demo_failed',
      model: 'Qwen/Qwen3-14B:1.0.0',
      state: 'failed',
      error: 'checksum',
      events: [{ phase: '校验', message: '模拟文件校验失败，可重试体验下载。' }],
    })
  shell()
  go(0)
  refresh({ initial: true })
  loadJobs(session)
}
function shell() {
  $('#app').innerHTML =
    `${modelSprite}<div id="veil" data-action="menu"></div><aside><div class="brand">${logo()}</div><nav aria-label="${tr('管理页面')}">${pages.map((s, i) => ([0, 2, 5].includes(i) ? '<small>' + { 0: tr('监控'), 2: tr('模型管理'), 5: tr('开发与运维') }[i] + '</small>' : '') + b('nav', tr(s), symbols[i], '', i)).join('')}</nav>
   <button class="node" data-action="disconnect">${ic('Server')}<span>${session.demo ? tr('FlashCLI 演示') : 'FlashServer'}<br><small>${session.demo ? (offline ? tr('重置演示') : tr('退出演示')) : device ? tr('断开连接') : tr('切换或断开连接')}</small></span>${ic('ChevronRight', 15)}</button></aside>
  <main><header><div class="flex"><button class="mobile" data-action="menu" aria-label="${tr('菜单')}">${ic('Menu', 20)}</button><h1></h1></div><div class="flex"><small class="wide" id="time"></small><div id="online"></div>${languagePicker()}<button type="button" class="btn" data-action="refresh" aria-label="${tr('刷新')}">${ic('RefreshCw',16)}<span>${tr('刷新')}</span></button></div></header><div id="alert" role="alert"></div><div id="screen"></div></main>`
}
const api = (s, path, body) => (s.demo ? s.demo(path, body) : call(s, path, body, s.abort.signal))
// Opening the marketplace can coincide with the regular gateway poll.
function readGateway(s) {
  return (s.gatewayRequest ??= api(s, '/v1/models').finally(() => {
    s.gatewayRequest = null
  }))
}
function stoppedModel(m) {
  return { ...m, resident: 'stopped', active_requests: 0, vram_bytes: 0, devices: [] }
}
// The inventory can take tens of seconds. Each source has its own request and
// completion time, so a slow scan never holds up the scheduler or telemetry.
function syncResource(s, key, path, interval = 0) {
  if (s.pending.has(key)) return s.pending.get(key)
  if (Date.now() - (s.synced[key] || 0) < interval) return
  const started = Date.now()
  const released = key === 'local' ? new Set(s.released) : null
  const request = async () => {
    try {
      const data = key === 'gateway' ? await readGateway(s) : await api(s, path)
      if (session !== s) return
      if (key === 'local') validateInventory(data)
      if (key === 'gateway' && !Array.isArray(data.data)) throw Error(tr('网关清单格式不兼容'))
      if (key === 'scheduler' && !data.slots && !Array.isArray(data.resident) && !Array.isArray(data.queue))
        throw Error(tr('调度快照格式不兼容'))
      s[key] = data
      delete s.failures[key]
      if (key === 'local') for (const id of released) s.released.delete(id)
      if (key === 'gateway') s.catalogError = ''
      if (['local', 'system', 'scheduler'].includes(key)) s.updated = now()
    } catch (err) {
      if (session !== s) return
      s.failures[key] = issue(err)
      if (key !== 'local') s[key] = null
    } finally {
      s.pending.delete(key)
      // Keep live metrics on the five-second clock. Give heavier reads a
      // full cooldown after they finish, even when the server is slow.
      s.synced[key] = key === 'system' || key === 'scheduler' ? started : Date.now()
    }
    if (key === 'local' || key === 'scheduler') {
      s.models = mergeModels(s.local, s.scheduler)
      if (s.released?.size) s.models = s.models.map((m) => s.released.has(m.model) ? stoppedModel(m) : m)
      if (key === 'scheduler') for (const [id, job] of s.warming) checkWarm(s, id, job)
    }
    updateSnapshot(s, key)
    // Only a mutation can invalidate an in-flight inventory. Navigation,
    // automatic polls and repeated Refresh clicks all share the same read.
    if (key === 'local' && s.inventoryChanged) {
      s.inventoryChanged = false
      syncResource(s, 'local', path)
    }
  }
  const reading = request()
  s.pending.set(key, reading)
  return reading
}

function updateSnapshot(s, key) {
  if (s !== session) return
  const inventory = key === 'local' || key === 'scheduler'
  if (inventory || key === 'system' || key === 'gateway') scopePanel?.sync()
  if (inventory && view === 3 && $('#catalog') && !$('#catalog').contains(document.activeElement))
    $('#catalog').innerHTML = catalogRows()
  healthBar()
  if ([2, 5, 6].includes(view) && (!s.local || $('#inventory-wait'))) {
    if (key === 'local') render()
    return
  }
  if (view === 5 && (inventory || key === 'system') && (
    s.apps.auth !== s.system?.auth ||
    s.apps.modelKey !== JSON.stringify(appModelChoices(s.models, s.apps.active === 'manual'))
  )) render()
  if (view === 6 && inventory && !$('#screen select') && s.models.some((m) => available(m) && methods(m).length))
    render()
  if ((view === 0 && key !== 'storage') || view === 7 || (view === 4 && key === 'local') ||
    (view === 2 && inventory && !$('#screen :is(input,select,textarea):focus')))
    render()
}

function refresh({ automatic = false, initial = false, changed = false } = {}) {
  const s = session
  if (!s) return
  if (view === 0 || view === 2) refreshOverview(s)
  if (changed && s.pending.has('local')) s.inventoryChanged = true
  const slow = automatic || initial ? 30000 : 0
  return Promise.all([
    syncResource(s, 'system', '/api/v1/system', automatic || initial ? 4500 : 0),
    syncResource(s, 'scheduler', '/api/v1/scheduler', automatic ? 4500 : 0),
    syncResource(s, 'history', '/api/v1/system/history?seconds=300', slow),
    syncResource(s, 'local', '/api/v1/models', s.failures.local && automatic ? 10000 : slow),
    syncResource(s, 'storage', '/api/v1/storage', slow),
    syncResource(s, 'gateway', '/v1/models', slow),
  ])
}
function healthBar() {
  const s = session
  $('#online').innerHTML = s.demo
    ? tag(tr('演示模式'), 'demo')
    : s.failures.local && s.failures.system && s.failures.scheduler
      ? tag(tr('已断开'), 'bad')
      : tag(tr('已连接'), 'ok')
  $('#time').textContent = s.demo ? tr('模拟数据 · 未连接设备') : `${tr('最后同步')} ` + s.updated
  $('#alert').innerHTML = s.failures.local
    ? `<div class="error">${s.local ? tr('模型同步失败，显示上次清单。') : tr('未能读取模型清单。')} ${esc(s.failures.local)}　${b('retryModels', tr('重试'), 'RefreshCw', 'link', '', s.pending.has('local'))}</div>`
    : ''
}
function go(i, fromTest = false) {
  scopePanel?.dispose()
  scopePanel = null
  usagePanel?.dispose()
  usagePanel = null
  view = i
  document.body.className = ''
  dialog.close()
  $('h1').textContent = tr(pages[i])
  document.querySelectorAll('nav button').forEach((el, j) => {
    el.classList.toggle('on', i === j)
    if (i === j) el.setAttribute('aria-current', 'page')
    else el.removeAttribute('aria-current')
  })
  healthBar()
  if (i === 1) {
    const s = session
    usagePanel = mountUsage($('#screen'), {
      get: (path, signal) =>
        s.demo ? s.demo(path) : call(s, path, null, AbortSignal.any([s.abort.signal, signal])),
      localModels: () => s.models,
      tests: usage,
      fromTest,
      esc,
      num,
      ic,
      kv,
      popup,
      dialog,
    })
  } else render()
  window.scrollTo(0, 0)
  if (i === 0 || i === 2) refreshOverview(session)
  if (i === 4) {
    loadJobs(session)
    track()
  }
  if (i === 3 && !session.catalog) marketLoad(session.gateway)
}
function render() {
  if (!session) return
  scopePanel?.dispose()
  scopePanel = null
  if (view === 1 && usagePanel) return usagePanel.updateTests()
  if ([2, 5, 6].includes(view) && !session.local) {
    $('#screen').innerHTML = '<article id="inventory-wait">' + inventoryStatus(session) + '</article>'
    return
  }
  if (view === 3 && !device) {
    const s = session
    const tabs = [tr('设备目录'), tr('魔搭社区')]
      .map(
        (name, i) =>
          `<button type="button" class="${!!s.scopeOpen === !!i ? 'on' : ''}" aria-pressed="${!!s.scopeOpen === !!i}" data-action="marketSource" data-id="${i}">${name}</button>`,
      )
      .join('')
    $('#screen').innerHTML =
      `<div class="seg market-switch" role="group" aria-label="${tr('模型来源')}">${tabs}</div>${s.scopeOpen ? '<section id="scope"></section>' : market()}`
    if (s.scopeOpen)
      scopePanel = mountScope($('#scope'), s, {
        esc,
        ic,
        b,
        options,
        nav,
        size,
        num,
        status,
        reloadGateway: () => marketLoad(),
        readPacks: (page, signal) =>
          call(
            s,
            '/api/v1/catalog?page=' + page + '&page_size=100',
            null,
            AbortSignal.any([s.abort.signal, signal]),
          ),
        downloading: (id) => activeDownload(s, id),
        download: (id, button) => mutate('confirmDownload', id, button),
      })
    return
  }
  if (view === 5) {
    const s = session
    s.apps ??= { active: 'cherry', filter: '全部', search: '', custom: '', installed: null }
    if (!s.demo && !device) {
      Object.assign(s.apps, localApps)
      if (!s.apps.installed && s.apps.filter === '已安装') s.apps.filter = '全部'
    }
    const props = {
      modelLabel: modelLabels(s),
      esc,
      ic,
      b,
      copyline,
      empty,
      nav,
      tag,
      methods,
      endpoint,
      list,
      requestSuccess,
    }
    $('#screen').innerHTML = appGuide(s, props)
    bindApps($('#connect-apps'), s, props, render, (path, body) => api(s, path, body))
    bindModelPickers(props.modelLabel)
    return
  }
  $('#screen').innerHTML = [overview, usage, library, market, jobs, null, testing, system][view]()
  if (view === 6 && session.sending)
    document.querySelectorAll('#testID,#kind').forEach((e) => (e.disabled = true))
  if (view === 6) bindModelPickers(modelLabels(session))
}

function meter(title, ratio, caption, type = '') {
  return `<div class="meter ${type}"><div class="between"><span>${esc(title)}</span><b>${esc(caption)}</b></div>${Number.isFinite(ratio) ? `<div class="bar"><i style="width:${Math.max(0, Math.min(100, ratio))}%"></i></div>` : ''}</div>`
}
function memory(title, used, total) {
  return meter(
    title,
    total > 0 && Number.isFinite(used) ? (100 * used) / total : null,
    size(used) + ' / ' + size(total),
  )
}
function resources() {
  const { system: sys, failures } = session
  if (!sys && !failures.system) return empty(tr('正在同步设备信息'), '')
  if (!sys) return empty(tr('无法读取硬件资源'), esc(failures.system || tr('正在同步设备信息')))
  const cpu = sys.cpu || {}
  return (
    meter('CPU', cpu.usage_pct, pct(cpu.usage_pct)) +
    memory(tr('系统内存'), cpu.mem_used_bytes, cpu.mem_total_bytes) +
    list(sys.gpu)
      .map(
        (g) =>
          meter(g.name || 'GPU', g.utilization_gpu_pct, pct(g.utilization_gpu_pct), 'gpu') +
          memory(
            g.unified_memory ? tr('共享内存（已计入系统）') : tr('显存'),
            g.memory_used_bytes,
            g.memory_total_bytes,
          ),
      )
      .join('') +
    (sys.gpu_error ? `<p>${tr('设备未能读取 GPU 指标')}</p>` : '') +
    diskMeter(sys.disk)
  )
}
function diskMeter(disk) {
  if (!disk) return ''
  const { used_bytes: used, total_bytes: total, free_bytes: free } = disk
  const ratio = Number.isFinite(disk.used_pct)
    ? disk.used_pct
    : total > 0 && Number.isFinite(used)
      ? (100 * used) / total
      : null
  return `<div class="host-disk">${meter(tr('模型所在磁盘'), ratio, pct(ratio))}
    <small>${tr('已用')} ${size(used)} / ${size(total)}　${tr('剩余')} ${size(free)}</small></div>`
}
function trend() {
  if (!session.history && !session.failures.history) return empty(tr('正在读取负载历史…'), '')
  const samples = list(session.history?.samples).slice(-300)
  if (samples.length < 2)
    return empty(tr('暂时没有历史采样'), esc(session.failures.history || tr('采集到两次以上设备读数后显示。')))
  const line = (arr, color) => {
    let d = '',
      draw = false
    arr.forEach((v, i) => {
      if (!Number.isFinite(v)) {
        draw = false
        return
      }
      d +=
        (draw ? ' L' : 'M') +
        ((i * 600) / (arr.length - 1)).toFixed(1) +
        ' ' +
        (116 - Math.min(100, Math.max(v, 0)) * 1.1).toFixed(1)
      draw = true
    })
    return `<path d="${d}" stroke="${color}" stroke-width="2.5" fill="none" vector-effect="non-scaling-stroke"/>`
  }
  const gpu = samples.map((x) => list(x.devices).find((d) => d.index === 0)?.utilization_gpu_pct)
  const cpu = samples.map((x) => x.cpu_usage_pct)
  return `<div class="load-legend"><span>CPU</span>${gpu.some(Number.isFinite) ? '<span>GPU 0</span>' : ''}</div>
  <div class="plot"><div class="axis"><span>100%</span><span>75%</span><span>50%</span><span>25%</span><span>0%</span></div>
  <svg viewBox="0 0 600 120" class="chart" role="img" aria-label="${tr('设备利用率变化')}" preserveAspectRatio="none">
  <path d="M0 6H600 M0 33.5H600 M0 61H600 M0 88.5H600 M0 116H600" stroke="var(--l)" stroke-dasharray="3 3" fill="none"/>
  ${line(cpu, 'var(--chart-blue)')}${line(gpu, 'var(--o)')}</svg></div>
  <div class="between time-axis"><small>${tr('较早')}</small><small>${tr('最近采样')}</small></div>`
}
const modelMemory = (m) => (m.vram_bytes > 0 ? size(m.vram_bytes) : '—')
const modelSpeed = (m) => {
  const rate = session.recentRates?.get(m.model)
  return Number.isFinite(rate) ? num(rate) + ' Token/s' : '—'
}
// Warm jobs are not download tasks. Only device snapshots mark models ready.
async function checkWarm(s, id, job) {
  if (!job || job.reading) return
  const current = s.models.find((m) => m.model === id)
  if (['ready', 'busy'].includes(current?.resident)) {
    s.warming.delete(id)
    tell(id + ' · ' + tr('已就绪'))
    return
  }
  if (!job.id) {
    if (Date.now() - job.at > 30000) {
      s.warming.delete(id)
      tell(tr('尚未确认模型就绪，请刷新查看状态。'))
    }
    return
  }
  job.reading = true
  try {
    const data = await api(s, '/api/v1/jobs/' + job.id)
    if (s !== session || s.warming.get(id) !== job) return
    if (data.type !== 'warm' || data.model !== id || (data.id && data.id !== job.id)) throw Error()
    if (data.state === 'running') return
    if (data.state === 'done') {
      s.warming.set(id, { at: Date.now() })
      refresh({ changed: true })
      return
    }
    if (!['failed', 'canceled'].includes(data.state)) throw Error()
    s.warming.delete(id)
    tell(id + ' · ' + (data.state === 'failed' ? tr('启动失败，请检查设备资源和运行环境。') : tr('启动已取消')))
  } catch {
    if (session !== s || s.warming.get(id) !== job) return
    if (++job.errors >= 3) {
      s.warming.delete(id)
      tell(tr('尚未确认模型就绪，请刷新查看状态。'))
    }
  } finally {
    job.reading = false
  }
}
function runButton(m, primary = false) {
  if (session.warming.has(m.model)) return ''
  if (isLive(m)) return stopButton(m)
  if (warmReason(m) || session.failures.local) return ''
  return b('warm', tr('运行'), primary ? 'Play' : '', primary ? 'primary' : 'link', m.model)
}
function stopButton(m) {
  if (!isLive(m)) return ''
  const reason = stopReason(m)
  return `<button type="button" class="link" data-action="stop" data-id="${esc(m.model)}"
    title="${esc(reason || tr('停止运行，保留本地文件'))}" ${reason ? 'disabled' : ''}>${tr('停止')}</button>`
}
function modelRow(m, live = false) {
  const id = m.model
  const running = isLive(m)
  const field = (label, value) => `<span class="reading"><small>${label}</small>${value}</span>`
  return `<div class="model-line">
    <button class="item" data-action="detail" data-id="${esc(id)}">
      ${modelMark(id, m.capabilities)}
      <span>${esc(short(id))}<small>${esc(id.split('/')[0])} · ${esc(deviceLabel(m.weights_source) || tr('来源未报告'))}</small></span>
    </button>
    <div class="model-state">${live ? '' : status(m.preload)}${status(session.warming.has(id) ? 'starting' : m.resident)}</div>
    ${field(tr('活跃请求'), running ? num(m.active_requests) : '—')}
    ${field(tr('显存占用'), running ? modelMemory(m) : '—')}
    ${field(tr('端到端输出'), running ? modelSpeed(m) : '—')}
    <div class="act">${runButton(m)}${methods(m).length && available(m) ? b('test', tr('测试'), '', 'link', id) : ''}${b('detail', tr('详情'), 'ChevronRight', 'link forward', id)}</div>
  </div>`
}
const modelColumns = () => `<div class="model-line model-head" aria-hidden="true"><span>${tr('模型名称 / 版本')}</span><span>${tr('状态')}</span><span>${tr('活跃请求')}</span><span>${tr('显存占用')}</span><span>${tr('端到端输出')}</span><span>${tr('操作')}</span></div>`
async function refreshOverview(s) {
  if (s.overviewBusy || (s.overviewAt && Date.now() - s.overviewAt < 30000)) return
  s.overviewBusy = true
  s.overviewAt = Date.now()
  const get = async (path) => {
    try {
      return await api(s, path)
    } catch {
      return null
    }
  }
  const [raw, logs] = await Promise.all([
    get('/api/v1/metrics/summary?range=today'),
    get('/api/v1/requests?limit=20&offset=0'),
  ])
  s.today = todayMetrics(raw)
  s.recentRates = new Map()
  for (const row of list(logs?.requests)) {
    const rate = endToEndRate(row)
    if (rate !== null && !s.recentRates.has(row.model)) s.recentRates.set(row.model, rate)
  }
  s.recent = Array.isArray(logs?.requests) ? recentApps(logs) : null
  s.overviewBusy = false
  if (session === s && view === 0) render()
  if (session === s && view === 2 && $('#local')) $('#local').innerHTML = libraryRows()
}
function dashboard(s, active) {
  const t = s.today || {}
  const busy =
    (!s.local && !Array.isArray(s.scheduler?.reservations) && !Array.isArray(s.scheduler?.resident)) ||
    s.failures.scheduler ||
    !s.scheduler ||
    !active.every((m) => Number.isFinite(m.active_requests))
      ? null
      : active.reduce((n, m) => n + m.active_requests, 0)
  const service = (key, name) => {
    return tag(
      name + (locale === 'en' ? ' · ' : '') + (s.failures[key] ? tr('异常') : s[key] ? tr('可用') : tr('同步中')),
      s.failures[key] ? 'bad' : s[key] ? 'ok' : '',
    )
  }
  return `<section class="device-summary">
    <div class="service-strip">
      <div class="kicker">AIHost</div>
      <div class="device-title"><h2>${esc(deviceLabel(s.system?.hostname) || 'FlashServer')}</h2>${nav(7, tr('设备诊断'))}</div>
      <div class="act">${service('system', tr('管理接口'))}${service('gateway', tr('网关清单'))}${service('scheduler', tr('调度器'))}<small>${tr('活跃请求')} <b>${num(busy)}</b></small></div>
    </div>
    <div class="stats">${metric(tr('今日 Token'), num(t.tokens), 'Layers')}${metric(tr('今日请求'), num(t.count), 'Activity')}
    ${metric(tr('平均首 Token'), Number.isFinite(t.first) ? num(t.first) + ' ms' : '—', 'Clock3')}${metric(tr('今日成功率'), pct(t.rate), 'CircleCheck')}</div>
    ${t.count == null ? '<small>' + (s.overviewBusy ? tr('正在读取今日用量…') : tr('今日用量不可用，可在系统管理中检测接口。')) + '</small>' : ''}
  </section>`
}
function inventoryStatus(s) {
  if (s.failures.local && !s.pending.has('local')) return empty(tr('未能读取模型清单。'), tr('仍可查看硬件资源和用量统计。'), nav(1, tr('用量统计')))
  return `<div class="inventory-status" role="status"><b>${tr('正在获取模型清单…')}</b>
    <small>${tr('后台同步中，可先查看硬件资源和用量统计。')}</small></div>`
}
function overview() {
  const s = session
  const recent = s.recent
    ?.map((row) => {
      const time = Date.parse(row.time)
      const capabilities = s.models.find((m) => m.model === row.model)?.capabilities
      return `<div class="row"><div class="item">${sourceMark(ic, row.app)}<span>${esc(appName(row.app))}
      <small>${recordModel(row.model, capabilities, esc)}</small></span></div><div class="act"><small>${Number.isFinite(time) ? esc(new Date(time).toLocaleString(locale, { hour12: false })) : tr('时间未知')}</small>
      ${tag(outcomeLabel(row), requestSuccess(row) === true ? 'ok' : requestSuccess(row) === false ? 'bad' : '')}</div></div>`
    })
    .join('')
  const running = s.models.filter(isLive)
  const queued = list(s.scheduler?.queue)
  const liveCount = s.local || running.length ? num(running.length) : '—'
  return `${dashboard(s, running)}
  <div class="duo monitors"><article><div class="between"><h2>${tr('设备负载')}</h2><small>${tr('近 5 分钟')}</small></div>${trend()}</article>
  <article><div class="between"><h2>${tr('硬件资源')}</h2>${nav(7, tr('设备详情'))}</div>${resources()}</article></div>
  <article class="running-list"><div class="between"><h2>${tr('正在运行的模型')} <small>${liveCount}</small></h2>${nav(2, tr('管理模型'))}</div>
  ${!s.local && !running.length ? inventoryStatus(s) : running.length ? modelColumns() + running.map((m) => modelRow(m, true)).join('') : empty(tr('当前没有运行中的模型'), tr('已下载的模型会在收到请求时由调度器启动。'), s.models.some(available) ? nav(6, tr('发送首次测试')) : nav(3, tr('查找可用模型')))}</article>
    <div class="duo"><article class="recent"><div class="between"><h2>${tr('最近调用应用')}</h2>${nav(1, tr('用量统计'))}</div>
    ${recent || '<p>' + (s.recent ? tr('暂无请求') : s.overviewBusy ? tr('正在读取…') : tr('请求记录暂不可用')) + '</p>'}
    <small>${tr('最近 20 条记录中每个来源的最后一次调用，最多展示 4 项。来源由客户端上报。')}</small></article>
    <article><div class="between"><h2>${tr('运行状态')}</h2>${nav(2, tr('管理模型'))}</div>
    ${kv(tr('运行中版本'), liveCount)}${kv(tr('已下载版本'), s.local ? num(s.models.filter((m) => m.preload === 'preloaded').length) : '—')}
    ${kv(tr('已占调度槽位'), num(s.scheduler?.slots?.used) + (s.scheduler?.slots?.max > 0 ? ' / ' + num(s.scheduler.slots.max) : ''))}
    ${kv(tr('等待调度'), num(s.scheduler?.waiters ?? s.scheduler?.queue?.length))}
    <div class="between queue"><h3>${tr('调度队列')}</h3>${nav(4, tr('下载任务'))}</div>
    ${s.failures.scheduler ? `<p>${tr('无法读取队列')}</p>` : !s.scheduler ? `<p>${tr('正在读取…')}</p>` : queued.map((m, i) => kv(`${tr('等待')} ` + (i + 1), m)).join('') || `<p>${tr('暂无排队模型')}</p>`}</article></div>
  <article><div class="between"><h2>${tr('连接其他应用')}</h2>${nav(5, tr('接入指南'))}</div>${copyline(session.url + '/v1')}</article>`
}
function usage() {
  const entries = session.stats
  const t = usageStats(entries)
  return `<div class="hint">${session.demo ? tr('以下为模拟用量。') : ''}${tr('仅统计本次连接中从「模型测试」发出的请求。重新加载页面或断开连接后清空。')}</div>
  <div class="stats">${metric(tr('测试请求'), t.count, 'Activity')}${metric(tr('请求成功'), t.ok, 'CircleCheck')}${metric(tr('输入 Token'), num(t.input), 'ArrowUp')}${metric(tr('生成 Token'), num(t.output), 'ArrowDown')}</div>
  <article><div class="between"><h2>${tr('本次测试记录')}</h2>${nav(6, tr('模型测试'))}</div>
  ${entries.map((r) => `<div class="row"><div class="item"><span>${esc(r.id)}<small>${r.time} · ${tr(r.kind)} · ${num(r.elapsed)} ms</small></span></div><div class="act"><small>${tr('输入')} ${num(r.input)}　${tr('输出')} ${num(r.output)}</small>${tag(r.ok ? tr('成功') : tr('未完成'), r.ok ? 'ok' : 'bad')}</div></div>`).join('') || empty(tr('暂无测试记录'), tr('成功响应提供的 Token 才会计入用量。'))}</article><p>${tr('向量请求不产生生成 Token，未返回的计数以“—”表示。这里的耗时包含连接与排队时间。')}</p>`
}
function libraryRows() {
  const s = session
  const groups = groupModels(s.models, s)
  if (!groups.length)
    return empty(tr('没有匹配的模型'), tr('请检查筛选条件，或从设备目录下载。'), nav(3, tr('前往模型广场')))
  return (
    modelColumns() +
    groups
      .map(([key, rows]) => {
        const single = rows.length === 1
        const expanded = single || s.expanded.has(key)
        const header = single
          ? ''
          : `<button class="family between" data-action="expand" data-id="${esc(key)}" aria-expanded="${expanded}">
      <span class="item">${modelMark(key, rows[0].capabilities)}<span>${esc(key)}<small>${rows.length} ${tr('个版本 ·')} ${rows.filter(isLive).length} ${tr('个运行中')}</small></span></span>
      <span class="link">${expanded ? tr('收起') : tr('展开')}${ic('ChevronRight', 16)}</span></button>`
        return `<section class="family-block">${header}${expanded ? rows.map((m) => modelRow(m)).join('') : ''}</section>`
      })
      .join('')
  )
}
function library() {
  const s = session
  const select = (id, label, values) =>
    `<select id="${id}" aria-label="${label}">${options(values, s[id])}</select>`
  return `<div class="stats">
    ${metric(tr('本地模型'), num(new Set(s.models.map((m) => rootId(m.model))).size), 'Box')}
    ${metric(tr('全部版本'), num(s.models.length), 'Layers')}
    ${metric(tr('已下载版本'), num(s.models.filter((m) => m.preload === 'preloaded').length), 'Download')}
    ${metric(tr('运行中版本'), num(s.models.filter(isLive).length), 'Pulse')}
    </div><article class="library"><div class="between"><h2>${tr('模型列表')}</h2>${b('nav', tr('获取模型'), 'Plus', 'primary', 3)}</div>
  <div class="tools"><input type="search" id="filter" aria-label="${tr('搜索本地模型')}" placeholder="${tr('搜索模型名称或版本')}" value="${esc(s.filter)}">
  ${select('libraryStatus', tr('运行和下载状态'), [
    ['', tr('全部状态')],
    ['live', tr('运行中')],
    ['idle', tr('未运行')],
    ['ready', tr('已下载')],
    ['pending', tr('准备中')],
  ])}
  ${select('libraryCap', tr('本地能力'), [
    ['', tr('所有能力')],
    ['openai.chat', tr('文本对话')],
    ['openai.embeddings', tr('向量检索')],
    ['other', tr('其他或未声明')],
  ])}
  ${select('librarySort', tr('本地排序'), [
    ['', tr('运行优先')],
    ['name', tr('名称排序')],
    ['recent', tr('最近使用')],
    ['size', tr('权重从大到小')],
  ])}
  ${b('resetLibrary', tr('重置'), '', 'link')}</div>
  <small>${tr('同一仓库的版本已合并显示。模型保存在 AIHost，首次调用时加载。')}</small>
  <div id="local">${libraryRows()}</div></article>`
}
function copyline(value) {
  return `<div class="copyline"><code class="modelID">${esc(value)}</code>${b('copy', tr('复制'), 'Copy', 'link', value)}</div>`
}
function popup(title, body, footer = '') {
  dialog.innerHTML = `<div class="stack"><div class="between"><h2 id="dialog-title">${title}</h2>${b('close', tr('关闭'), 'X', 'link')}</div>${body}<div class="error" id="modalerr"></div>${footer ? '<footer>' + footer + '</footer>' : ''}</div>`
  if (!dialog.open) dialog.showModal()
}
function detail(model) {
  const s = session,
    m = s.models.find((x) => x.model === model)
  if (!m) return tell(tr('清单已变更，请刷新'))
  const req = list(s.scheduler?.requirements).find((x) => x.model === model)
  const fit = scopeFit(s, { id: rootId(model) }, { id: model, local: m })
  const caps = list(m.capabilities)
  const minimum = (v) => (Number.isFinite(v) && v > 0 ? num(v) + ' MiB' : '—')
  const last = Date.parse(m.last_used)
  const live = isLive(m)
  const pending = s.warming.has(model)
  const noService = m.serve === false || m.availability?.reason === 'not_servable'
  const reason = !live && !pending && warmReason(m)
  const runtime = [
    kv(tr('运行变体'), deviceLabel(m.variant)),
    kv(tr('所需 GPU 数'), num(req?.gpu_count)),
    kv(tr('单卡最低显存'), minimum(req?.min_vram_mib)),
    kv(tr('额外显存预留'), Number.isFinite(s.scheduler?.vram_headroom_mib) ? num(s.scheduler.vram_headroom_mib) + ' MiB' : '—'),
    kv(tr('最低系统内存'), minimum(req?.min_ram_mib)),
    kv(tr('活跃请求'), num(m.active_requests)),
    kv(tr('驻留设备'), list(m.devices).join(locale === 'en' ? ', ' : '、') || '—'),
    kv(tr('最近使用'), Number.isFinite(last) && last > 0 ? new Date(last).toLocaleString(locale) : '—'),
    live ? kv(tr('显存占用'), modelMemory(m)) + kv(tr('最近端到端输出速度'), modelSpeed(m)) : '',
    req?.reason ? kv(tr('调度提示'), req.reason) : '',
  ].join('')
  const files = [
    kv(tr('权重来源'), deviceLabel(m.weights_source)),
    kv(tr('权重仓库'), m.weights_repo),
    kv(tr('权重修订'), m.weights_revision),
    kv(tr('模型包 / 权重'), size(m.bundle_bytes) + ' / ' + size(m.weights_bytes)),
    kv(tr('运行环境占用'), size(m.runtime_bytes)),
    kv(tr('运行时缓存'), size(m.runtime_cache_bytes)),
    kv(tr('设备磁盘可用'), size(s.system?.disk?.free_bytes)),
  ].join('')
  const compatible = !live && !fit.rank && !fit.blocked && m.availability?.state === 'compatible'
  const verdict = noService ? tr('无服务入口') : compatible ? tr('硬件匹配') : fit.label
  const note = s.failures.local ? tr('暂时无法同步设备状态，请恢复连接后重试。') :
    reason || (compatible ? tr('设备已确认兼容，启动时由调度器分配资源。') : fit.note)
  popup(
    `<span class="flex">${modelMark(model, caps)}${tr('本地模型详情')}</span>`,
    copyline(model) +
    `<div class="act model-verdict">${status(m.preload)}${status(pending ? 'starting' : m.resident)}
      ${tag(verdict, noService ? '' : compatible || fit.rank >= 3 ? 'ok' : fit.blocked ? 'bad' : '')}<p>${esc(note)}</p></div>
    <div class="model-facts">
      <section><h3>${tr('适配与资源')}</h3>${runtime}</section>
      <section><h3>${tr('模型文件')}</h3>${files}</section>
    </div>
    <div class="model-capabilities">${kv(tr('模型能力'), caps.join(locale === 'en' ? ', ' : '、') || (Array.isArray(m.capabilities) ? tr('未开放标准路由') : tr('未声明')))}
    <small>${live ? tr('显示设备最近 20 条请求中该版本最后一次有效输出的端到端速度。显存无法采集时显示“—”。') + ' ' : ''}${tr('共享资源不重复相加。硬件匹配仅代表预计可运行，调用权限需由设备确认。')}</small>
    ${live ? '<p>' + esc(stopReason(m) || tr('停止运行会释放占用的资源，保留模型文件及运行策略。')) + '</p>' : ''}</div>`,
    (removable(m) && !pending ? b('remove', tr('移除文件'), 'Trash2', 'danger', model) : '') +
    (available(m) && !noService ? b('use', tr('应用接入'), 'Cable', 'btn', model) : '') +
    (methods(m).length && available(m) && !noService ? b('test', tr('测试'), 'Play', 'btn', model) : '') +
    runButton(m, true),
  )
}
function system() {
  const s = session,
    sys = s.system || {},
    areas = list(s.storage?.areas)
  const cn = {
    models: tr('模型文件'),
    bundles: tr('模型包'),
    runtimes: tr('运行环境'),
    cache: tr('下载缓存'),
    runtime_cache: tr('运行时缓存'),
    stale_models: tr('旧模型缓存'),
  }
  return `<div class="cols"><article><div class="between"><h2>${tr('本地节点')}</h2>${b('disconnect', s.demo ? (offline ? tr('重置演示') : tr('退出演示')) : device ? tr('断开连接') : tr('切换设备'), 'Cable', 'link')}</div>
  ${kv(tr('主机'), deviceLabel(sys.hostname))}${kv(tr('服务地址'), s.url)}${kv('FlashServer', deviceLabel(sys.version) || s.health.version)}${kv(tr('系统'), [sys.os, sys.arch].filter(Boolean).join(' ') || '—')}${kv('CPU', deviceLabel(sys.cpu?.model))}${kv(tr('驱动版本'), sys.driver_version)}${kv(tr('本次连接'), s.demo ? tr('免连接演示') : s.authMode === 'account' ? tr('账号登录') : s.token ? tr('访问令牌') : tr('免鉴权连接'))}</article>
  <article><h2>${tr('资源占用')}</h2>${resources()}</article></div>
  <article><div class="between"><h2>${tr('本地存储')}</h2><b>${size(storageBytes(areas))}</b></div>${areas.map((x) => kv(esc(cn[x.name] || x.name) + (x.rollup ? tr('（已计入）') : ''), size(x.bytes))).join('') || `<p>${tr('未获取存储明细')}</p>`}</article>
  <article><div class="between"><h2>${tr('设备诊断')}</h2>${b('diagnose', s.checking ? tr('检测中…') : tr('检测接口'), 'Pulse', 'btn', '', !!s.checking)}</div>
  <p>${tr('检查 10 个只读接口，包含设备适配目录。不会发送推理请求或启动下载。网关可访问不代表推理成功。')}</p>
  ${
    s.diagnostics.length
      ? `<small>${s.demo ? tr('模拟检测') : tr('检测')} · ${esc(s.checkedAt)} · ${s.diagnostics.filter((d) => d.ok).length} / ${checks.length} ${tr('可用')}</small>
  <div class="check-grid">${s.diagnostics.map((d, i) => `<div class="row"><div class="item"><span>${tr(checks[i][0])}<small>${checks[i][1].split('?')[0]} · ${num(d.ms)} ms</small></span></div>${tag(d.state, d.ok ? 'ok' : 'bad')}</div>`).join('')}</div>`
      : ''
  }
  </article><article><h2>${tr('自动同步状态')}</h2>${[
    ['local', tr('模型清单')],
    ['gateway', tr('推理网关清单')],
    ['system', tr('系统信息')],
    ['history', tr('负载历史')],
    ['scheduler', tr('调度器')],
    ['storage', tr('存储')],
  ]
    .map(([k, n]) => kv(n, s.failures[k] || (s[k] ? tr('可用') : tr('等待同步'))))
    .join('')}</article>`
}

function matching(id) {
  return localVersion(session.models, id)
}
async function marketLoad(snapshot) {
  const s = session
  if (s.loading) return
  s.loading = true
  s.catalogError = ''
  if (view === 3 && !scopePanel) render()
  try {
    const gateway = snapshot ?? await readGateway(s)
    if (!Array.isArray(gateway.data)) throw Error(tr('网关未返回有效模型列表'))
    s.catalog = gateway.data.filter(
      (m) => typeof m.id === 'string' && m.id.includes('/') && !m.id.startsWith('flashcli-bundle/'),
    )
    s.gateway = gateway
    delete s.failures.gateway
  } catch (err) {
    s.catalogError = issue(err)
    s.catalog = []
  } finally {
    s.loading = false
    if (s === session && view === 3) {
      if (scopePanel) scopePanel.update()
      else render()
    }
  }
}
function market() {
  const s = session
  return `<article><div class="between"><h2>${tr('设备可用模型')}</h2>${b('reload', tr('更新目录'), 'RefreshCw', 'link')}</div><p>${tr('按 FlashServer 推理网关公布的模型 ID 列出，包括设备目录和本地模型。下载源与适配版本由设备解析。')}</p>
  <div class="tools"><input id="marketQ" type="search" aria-label="${tr('搜索网关模型')}" placeholder="${tr('搜索模型、发布方或能力')}" value="${esc(s.marketQ)}">
  <select id="scene" aria-label="${tr('使用场景')}">${options(scenes.map(([id, name]) => [id, tr(name)]), s.scene)}</select>
  <select id="cap"  aria-label="${tr('模型能力')}">${options(
    [
      ['', tr('所有能力')],
      ['openai.chat', tr('文本对话')],
      ['openai.embeddings', tr('向量检索')],
      ['openai.images', tr('图像')],
      ['openai.audio', tr('音频')],
      ['openai.video', tr('视频')],
    ],
    s.cap,
  )}</select>
  ${b('prepare', tr('按 ID 下载'), 'Plus', 'primary')}</div>
  <small>${s.scene === 'code' ? tr('编程辅助按对话能力与代码模型名称筛选，工具调用能力待确认。') : tr('按网关声明的能力筛选场景。实际效果需通过设备测试。')}</small>
  <div id="catalog">${catalogRows()}</div></article>`
}
function catalogRows() {
  const s = session
  if (s.loading) return empty(tr('正在读取网关目录'), tr('请稍候'))
  if (s.catalogError) return empty(tr('暂时无法获取目录'), esc(s.catalogError), b('reload', tr('重试'), 'RefreshCw'))
  const ids = new Set(list(s.catalog).map((entry) => entry.id))
  const all = list(s.catalog).filter((m) => {
    if (m.id.includes(':')) return true
    const local = matching(m.id)
    return !local || !available(local) || local.model === m.id || !ids.has(local.model)
  }).filter(
    (m) =>
      sceneMatch(m, s.scene) &&
      (m.id + ' ' + list(m.capabilities).join(' ')).toLowerCase().includes(s.marketQ.trim().toLowerCase()) &&
      (!s.cap || list(m.capabilities).some((c) => c.startsWith(s.cap))),
  )
  if (!all.length)
    return empty(tr('没有匹配的模型'), tr('请检查筛选条件和设备绑定状态，也可以填写已知的完整模型 ID。'))
  const pages = Math.ceil(all.length / 12)
  s.page = Math.max(1, Math.min(s.page, pages))
  return (
    all
      .slice((s.page - 1) * 12, s.page * 12)
      .map((m) => {
        const local = matching(m.id)
        return `<div class="row"><div class="item">${modelMark(m.id, m.capabilities)}<span>${esc(m.id)}<small>${esc(list(m.capabilities).join(' · ') || tr('能力未声明'))}</small></span></div>
      <div class="act">${local ? status(local.preload) : ''}${!s.local ? tag(s.failures.local ? tr('未能读取模型清单。') : tr('同步中')) : local && available(local) ? b('detail', tr('本地详情'), 'Box', 'btn', local.model) : local?.preload === 'preloading' || activeDownload(s, m.id) ? nav(4, tr('查看任务')) : b('prepare', tr('下载'), 'Download', 'btn', m.id)}</div></div>`
      })
      .join('') +
    `<div class="between panel"><small>${tr('共')} ${all.length} ${tr('个 · 第')} ${s.page} / ${pages} ${tr('页')}</small><div class="act">${b('page', tr('上一页'), '', 'btn', -1, s.page === 1)}${b('page', tr('下一页'), '', 'btn', 1, s.page === pages)}</div></div>`
  )
}
function options(rows, current) {
  return rows
    .map(
      ([id, name]) => `<option value="${esc(id)}" ${current === id ? 'selected' : ''}>${esc(name)}</option>`,
    )
    .join('')
}
function prepare(id) {
  popup(
    tr('下载到设备'),
    `<label>${tr('模型 ID')}<input id="preloadID" placeholder="namespace/model:version" value="${esc(id)}" ${id ? 'readonly' : ''}></label>
    <p>${tr('将准备模型包、权重和运行环境，可能需要联网并占用设备磁盘。服务会先检查可用资源。下载完成后不会立即占用显存。')}</p>`,
    b('close', tr('取消')) + b('confirmDownload', tr('确认下载'), 'Download', 'primary'),
  )
}
function register(s, id, model) {
  if (!validJob(id)) throw Error(tr('服务未返回可追踪的任务 ID'))
  s.jobs.set(id, { id, model, state: 'running', started_at: new Date().toISOString() })
}
async function track() {
  const s = session
  if (!s || s.tracking) return
  s.tracking = true
  let changed = false
  await Promise.all(
    [...s.jobs.values()]
      .filter((j) => j.state === 'running')
      .map(async (j) => {
        try {
          const data = await api(s, '/api/v1/jobs/' + j.id)
          if (s.jobs.get(j.id) !== j) return
          if (!['running', 'done', 'failed', 'canceled'].includes(data.state)) throw Error(tr('任务状态未知'))
          s.jobs.set(j.id, { ...data, id: j.id, model: data.model || j.model })
          changed = true
          if (data.state !== 'running' && s === session) {
            refresh({ changed: true })
          }
        } catch (err) {
          if (s.jobs.get(j.id) === j) {
            j.problem = downloadAdvice(err)
            if (err.status === 404) j.state = 'unknown'
            changed = true
          }
        }
      }),
  )
  s.tracking = false
  if (changed && s === session && view === 4) render()
  if (changed && s === session && view === 3) scopePanel?.sync()
}
async function loadJobs(s, more = false) {
  if (s.listingJobs || session !== s || s.demo) return
  s.listingJobs = true
  const offset = more ? s.jobsOffset : 0
  try {
    const page = await api(s, '/api/v1/jobs?type=preload&limit=50&offset=' + offset)
    if (session !== s) return
    const finished = mergeDownloads(s.jobs, page)
    s.jobsOffset = Math.max(offset + page.jobs.length, more ? 0 : s.jobsOffset || 0)
    s.jobsMore = s.jobsOffset < page.total && page.jobs.length > 0
    s.jobsRetention = page.retention_seconds
    s.jobsWarning = ''
    if (finished) refresh({ changed: true })
  } catch (e) {
    s.jobsWarning = [404, 405, 501].includes(e.status)
      ? tr('当前设备不支持任务列表，仅显示本次连接的任务和本地准备状态。')
      : tr('设备任务列表暂时无法同步，当前记录可能不完整。请刷新重试。')
  } finally {
    s.listingJobs = false
    s.jobsAt = Date.now()
    if (s === session && view === 4) render()
    if (s === session && view === 3) scopePanel?.sync()
  }
}
function activeDownload(s, model) {
  return [...s.jobs.values()].some((j) => j.state === 'running' &&
    (j.model === model || (!model.includes(':') && rootId(j.model) === model)))
}
function downloadRow(j, rows) {
  const ev = list(j.events).at(-1)
  const { percent, total, bytes, speed } = transferProgress(j)
  const phase = j.phase || ev?.phase
  const info = [
    j.source ? `${tr('来源')} ` + deviceLabel(j.source) : '',
    bytes !== null || total ? size(bytes) + ' / ' + (total ? size(total) : tr('大小未知')) : '',
    speed === null ? '' : size(speed) + '/s',
    j.files_total > 0 && Number.isInteger(j.files_done) ? `${tr('文件')} ` + num(j.files_done) + ' / ' + num(j.files_total) : '',
  ].filter(Boolean).join('　')
  const note = j.state === 'canceled' ? tr('下载已取消') : j.problem || (j.state === 'failed'
    ? downloadAdvice({ code: j.error_code, message: j.error || ev?.message })
    : deviceLabel(ev?.message || phase) || (j.state === 'running' ? tr('等待设备上报进度') : ''))
  const time = Number.isFinite(Date.parse(j.started_at)) ? new Date(j.started_at).toLocaleString(locale) : ''
  const retry = j.state === 'failed' && j.retryable !== false &&
    !rows.some((x) => x.model === j.model && x.state === 'running') && !available(matching(j.model) || {})
  return `<div class="download-row">
    <div class="between"><div class="item">${modelMark(j.model)}<span>${esc(j.model)}
      <small>${esc([time, j.id].filter(Boolean).join(' · '))}</small></span></div>
      <div class="act">${status(j.state)}
      ${list(j.events).length ? b('events', tr('阶段详情'), '', 'link', j.id) : ''}
      ${j.state === 'running' ? b('cancelJob', tr('取消任务'), '', 'btn', j.id) : retry ? b('prepare', tr('重试'), '', 'btn', j.model) : ''}</div></div>
    ${percent === null ? '' : `<div class="transfer"><progress aria-label="${tr('下载进度')}" max="100" value="${percent}"></progress><strong>${num(percent)}%</strong></div>`}
    ${info ? `<div class="transfer-info">${esc(info)}</div>` : ''}
    ${note ? `<p>${esc(note)}</p>` : ''}
  </div>`
}
function jobs() {
  const s = session
  const rows = [...s.jobs.values()].reverse().sort((a, b) =>
    Number(b.state === 'running') - Number(a.state === 'running') ||
    (Date.parse(b.started_at) || 0) - (Date.parse(a.started_at) || 0))
  const missing = s.models.filter((m) => m.preload === 'preloading' && !activeDownload(s, m.model))
  const filter = s.jobFilter
  const tabs = [['', tr('全部')], ['running', tr('下载中')], ['done', tr('已完成')], ['failed', tr('失败')], ['canceled', tr('已取消')]]
  const selected = rows.filter((j) => !filter || filter === j.state)
  const pending = !filter || filter === 'running' ? missing : []
  const rejected = !filter ? s.rejected : []
  const retention = s.jobsRetention > 0 ? `${tr('，已结束的任务保留')} ` + num(s.jobsRetention / 3600) + ` ${tr('小时')}` : ''
  const submitting = !filter || filter === 'running' ? [...s.submitting] : []
  const nothing = !selected.length && !pending.length && !rejected.length && !submitting.length
  return `<article class="downloads"><div class="between"><h2>${tr('下载与准备')}</h2>${nav(3, tr('获取模型'))}</div>
  <p>${s.demo ? tr('模拟下载约需 10 秒，不写入磁盘。退出演示后清空任务。') : tr('显示当前主机的模型下载任务') + retention + tr('。断开连接不会取消下载。')}</p>
  <div class="seg" role="group" aria-label="${tr('下载状态')}">${tabs.map(([key, title]) =>
    `<button type="button" data-action="jobFilter" data-id="${key}" class="${filter === key ? 'on' : ''}" aria-pressed="${filter === key}">${title}</button>`).join('')}</div>
  ${s.jobsWarning ? '<p class="hint">' + esc(s.jobsWarning) + '</p>' : ''}
  ${s.cachedDownload ? `<div class="hint cache-note" role="status">${ic('CircleCheck', 16)}<span>${esc(s.cachedDownload)} ${tr('已下载，无需重复下载。未创建新任务。')}</span>${matching(s.cachedDownload) ? b('detail', tr('本地详情'), '', 'link', matching(s.cachedDownload).model) : nav(2, tr('本地模型'))}${b('dismissCached', tr('知道了'), '', 'link')}</div>` : ''}
  ${submitting.map((model) => `<div class="row"><div class="item">${modelMark(model)}<span>${esc(model)}</span></div>${tag(tr('正在提交…'), 'busy')}</div>`).join('')}
  ${rejected.map((j) => `<div class="row"><div class="item">${modelMark(j.model)}<span>${esc(j.model)}<small>${esc(j.time)} · ${esc(j.tip)}</small></span></div>${tag(tr('提交未确认'), 'bad')}${b('prepare', tr('重新核对'), '', 'btn', j.model)}</div>`).join('')}
  ${selected.map((j) => downloadRow(j, rows)).join('')}
  ${pending.map((m) => `<div class="row"><div class="item">${modelMark(m.model, m.capabilities)}<span>${esc(m.model)}<small>${tr('设备正在准备，尚未取得任务 ID')}</small></span></div>${status('preloading')}</div>`).join('')}
  ${nothing && !s.cachedDownload ? (!s.demo && !s.jobsAt ? empty(tr('正在读取设备任务'), tr('请稍候')) :
    s.jobsWarning ? empty(tr('暂无可显示的记录'), tr('请核对设备状态后再提交下载。')) :
    filter ? empty(tr('当前筛选下暂无任务'), tr('可切换至全部任务查看其他状态。')) :
    empty(tr('暂无下载任务'), tr('从模型广场下载新模型后，可以在这里查看进度。'), nav(3, tr('前往模型广场')))) : ''}
  ${s.jobsMore ? b('moreJobs', tr('加载更早的任务'), 'ChevronDown', 'btn more-jobs', '', s.listingJobs) : ''}</article>`
}
async function mutate(action, id, button) {
  const s = session
  button.disabled = true
  const msg = $('#modalerr')
  let submitted
  const original = button.innerHTML
  try {
    if (!s.local) throw Error(tr('请等待模型清单同步完成。'))
    if (s.failures.local) throw Error(tr('暂时无法同步设备状态，请恢复连接后重试。'))
    if (action === 'confirmDownload') {
      const model = id || $('#preloadID').value.trim()
      if (!validId(model))
        throw Error(tr('请使用 namespace/model 或 namespace/model:version 格式的外部模型 ID。'))
      if (s.submitting.has(model)) throw Error(tr('正在提交此模型，请等待设备确认。'))
      const cached = matching(model)
      s.jobFilter = ''
      s.cachedDownload = ''
      if (cached?.preload === 'preloaded') {
        s.rejected = s.rejected.filter((j) => j.model !== model)
        s.cachedDownload = cached.model
        go(4)
        return
      }
      if (cached?.preload === 'preloading' || activeDownload(s, model)) {
        go(4)
        return
      }
      button.textContent = tr('正在提交…')
      s.submitting.add(model)
      submitted = model
      const result = await api(s, '/api/v1/models/preload', { model, force: false, refresh: false })
      if (session !== s) return
      s.submitting.delete(model)
      s.rejected = s.rejected.filter((j) => j.model !== model)
      if (result.job_id) {
        register(s, result.job_id, result.model || model)
        go(4)
      } else if (result.preload === 'preloaded') {
        s.cachedDownload = result.model || model
        go(4)
      } else throw Error(tr('未获取任务状态，请刷新本地清单'))
    } else if (action === 'confirmWarm') {
      const reason = warmReason(s.models.find((m) => m.model === id))
      if (reason || s.warming.has(id)) throw Error(reason || tr('启动中'))
      button.textContent = tr('正在提交…')
      s.warming.set(id, null)
      try {
        const result = await api(s, '/api/v1/models/warm', { model: id })
        if (session !== s) return
        const ready = result.warmed === true && result.resident === 'ready'
        if (result.model !== id || (!ready && !validJob(result.job_id)))
          throw Error(tr('尚未确认模型就绪，请刷新查看状态。'))
        s.released?.delete(id)
        s.warming.set(id, { id: ready ? null : result.job_id, at: Date.now(), errors: 0 })
        if (dialog.open && msg.isConnected) dialog.close()
        tell(ready ? tr('已就绪') : tr('启动请求已提交，可在本地模型查看状态。'))
        if (view === 2 || view === 0) render()
      } catch (error) {
        s.warming.delete(id)
        throw error
      }
    } else if (action === 'confirmStop') {
      const reason = stopReason(s.models.find((m) => m.model === id))
      if (reason) throw Error(reason)
      button.textContent = tr('正在停止…')
      const result = await api(s, '/api/v1/models/release', { model: id })
      if (session !== s) return
      if (result.model !== id || result.resident !== 'stopped' || result.files_retained !== true)
        throw Error(tr('设备未确认停止并保留文件，请刷新核对状态。'))
      dialog.close()
      tell(tr('模型已停止，文件和运行策略已保留。'))
      // Ignore model snapshots that were already in flight when release succeeded.
      s.released ??= new Set()
      s.released.add(id)
      s.models = s.models.map((m) => m.model === id ? stoppedModel(m) : m)
      render()
    } else if (action === 'confirmRemove') {
      if (!validId(id)) throw Error(tr('模型 ID 格式不正确'))
      if (s.warming.has(id) || !s.models.some((m) => m.model === id && removable(m))) throw Error(tr('模型状态已变化，请刷新后再试'))
      const result = await api(s, '/api/v1/models/unload', { model: id, force: false, wait_seconds: 0 })
      if (session !== s) return
      if (result.preload !== 'absent' && !result.removed) throw Error(tr('未确认移除结果，请刷新清单'))
      if (s.cachedDownload === id) s.cachedDownload = ''
      go(2)
      tell(`${tr('文件已移除，释放空间')} ` + size(result.freed_bytes))
    } else {
      const result = await api(s, '/api/v1/jobs/' + id + '/cancel', {})
      if (session !== s) return
      const j = s.jobs.get(id)
      s.jobs.set(id, { ...j, ...result, id, model: j.model, state: result.state || 'running' })
      dialog.close()
      render()
      track()
      tell(result.state === 'canceled' ? tr('任务已取消') : tr('已提交，请核对任务状态'))
    }
    refresh({ changed: true })
  } catch (e) {
    if (s === session) {
      let tip = submitted ? downloadAdvice(e) : issue(e)
      if (action === 'confirmWarm') {
        if (e.status === 409) tip = e.reason === 'resource_exhausted'
          ? tr('当前资源不足，请稍后刷新再试。') : tr('启动失败，请检查设备资源和运行环境。')
        if ([404, 405, 501].includes(e.status)) tip = tr('设备不支持启动接口或该版本已移除。')
        refresh()
      }
      if (action === 'confirmStop') {
        if (e.status === 409) tip = e.code === 'background_busy'
          ? tr('后台任务进行中，未停止模型。请稍后重试。') : tr('模型仍在使用中，未停止。请等待请求结束。')
        if ([404, 405, 501].includes(e.status)) tip = tr('设备不支持停止接口或模型版本已变更，请刷新确认。')
        refresh()
      }
      if (submitted) {
        s.submitting.delete(submitted)
        s.rejected = [
          { model: submitted, time: now(), tip },
          ...s.rejected.filter((j) => j.model !== submitted),
        ].slice(0, 20)
        if (view === 4) render()
      }
      if (msg?.isConnected && dialog.open) msg.textContent = tip
      else tell(tip)
    }
  } finally {
    button.innerHTML = original
    button.disabled = false
  }
}
function modelLabels(s) {
  const capabilities = new Map(s.models.map((m) => [m.model, m.capabilities]))
  return (id) => recordModel(id, capabilities.get(id), esc)
}

// Keep the native controls as the source for available versions, disabled state and change events.
function bindModelPickers(label) {
  for (const select of document.querySelectorAll('#screen select[data-model-picker]')) {
    const id = select.id
    const name = select.getAttribute('aria-label') || select.labels[0].textContent
    const picker = document.createElement('div')
    picker.className = 'model-picker'
    picker.innerHTML = `<button type="button" id="${id}-trigger" role="combobox" aria-label="${esc(name)}"
      aria-controls="${id}-list" aria-expanded="false"></button>
      <div id="${id}-list" role="listbox" aria-label="${esc(name)}" hidden></div>`
    const button = picker.firstElementChild
    const listbox = picker.lastElementChild
    button.disabled = select.disabled
    select.after(picker)
    if (select.labels.length) select.labels[0].htmlFor = button.id
    select.hidden = true
    let active = -1,
      prefix = '',
      typedAt = 0

    function sync() {
      const value = select.value
      button.innerHTML =
        (value ? label(value) : esc(select.selectedOptions[0]?.text || tr('暂无可选模型'))) + ic('ChevronDown', 16)
    }
    function close() {
      listbox.hidden = true
      button.setAttribute('aria-expanded', 'false')
      button.removeAttribute('aria-activedescendant')
      prefix = ''
    }
    function highlight(index) {
      listbox.children[active]?.classList.remove('active')
      active = Math.max(0, Math.min(index, select.length - 1))
      const row = listbox.children[active]
      row.classList.add('active')
      button.setAttribute('aria-activedescendant', row.id)
      row.scrollIntoView({ block: 'nearest' })
    }
    function open() {
      button.focus({ preventScroll: true })
      const { top, bottom } = button.getBoundingClientRect()
      const below = window.innerHeight - bottom
      const above = below < 310 && top > below
      listbox.classList.toggle('above', above)
      listbox.style.maxHeight = Math.max(120, Math.min(310, (above ? top : below) - 14)) + 'px'
      listbox.innerHTML = Array.from(
        select.options,
        (option, i) =>
          `<div role="option" id="${id}-option-${i}" data-index="${i}" aria-selected="${option.selected}">${label(option.value)}${option.selected ? ic('Check', 16) : ''}</div>`,
      ).join('')
      listbox.hidden = false
      button.setAttribute('aria-expanded', 'true')
      highlight(select.selectedIndex)
    }
    function choose(index) {
      close()
      if (index === select.selectedIndex || select.disabled) return
      select.selectedIndex = index
      select.dispatchEvent(new Event('change', { bubbles: true }))
      // The test and guide views re-render on change. Verification updates in place.
      document.getElementById(button.id)?.focus({ preventScroll: true })
    }
    sync()
    select.addEventListener('change', sync)
    button.onclick = () => (listbox.hidden ? open() : close())
    button.onblur = close
    listbox.onmousedown = (event) => event.preventDefault()
    listbox.onclick = (event) => {
      const option = event.target.closest('[role=option]')
      if (option) choose(Number(option.dataset.index))
    }
    button.onkeydown = (event) => {
      const { key } = event
      if (key === 'Tab') return close()
      if (event.metaKey || event.ctrlKey || event.altKey || event.isComposing) return
      if (key === 'Escape') return close()
      if (key === 'Enter' || key === ' ') {
        event.preventDefault()
        return listbox.hidden ? open() : choose(active)
      }
      if (!['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(key) && key.length !== 1) return
      event.preventDefault()
      if (listbox.hidden) open()
      if (key === 'Home') return highlight(0)
      if (key === 'End') return highlight(select.length - 1)
      if (key === 'ArrowDown' || key === 'ArrowUp') return highlight(active + (key === 'ArrowDown' ? 1 : -1))
      prefix = (event.timeStamp - typedAt < 750 ? prefix : '') + key.toLowerCase()
      typedAt = event.timeStamp
      const index = Array.from(select.options).findIndex((o) => o.value.toLowerCase().startsWith(prefix))
      if (index >= 0) highlight(index)
    }
  }
}

function selectTestModel() {
  const s = session
  const rows = s.models.filter((m) => available(m) && methods(m).length)
  const key = 'testID'
  // A refresh must not move the in-flight conversation to a different model.
  if (s.sending && !rows.some((row) => row.model === s.testID))
    rows.push({ model: s.testID, capabilities: [s.kind] })
  const m = rows.find((m) => m.model === s[key]) || rows[0]
  s[key] = m?.model
  return {
    m,
    select: `<div class="model-field"><label for="${key}">${tr('本地模型')}</label><select data-model-picker id="${key}" ${m ? '' : 'disabled'}>${options(
      rows.map((x) => [x.model, x.model]),
      s[key],
    )}</select></div>`,
  }
}
function showLocalApps() {
  const panel = $('#local-apps')
  if (panel) {
    const { installed, scanning, failed } = localApps
    panel.querySelector('summary').textContent = scanning
      ? tr('正在识别本机应用…')
      : failed
        ? tr('本机应用识别失败，可重试')
        : installed
          ? `${tr('本机已识别')} ` + installed.length + ` ${tr('款应用')}`
          : tr('当前环境不支持本机识别')
    panel.querySelector('p').textContent = clients
      .filter((a) => installed?.includes(a.id))
      .map((a) => a.name)
      .join('、')
    panel.querySelector('button').disabled = scanning
  }
  if (session && !session.demo && view === 5) render()
}
async function scanApps() {
  if (device || offline || session?.demo || localApps.scanning) return
  localApps.scanning = true
  localApps.failed = false
  showLocalApps()
  try {
    const detected = await detectApps()
    localApps.installed = detected?.installed ?? null
    localApps.canOpenAingDesk = detected?.canOpenAingDesk ?? false
  } catch {
    localApps.installed = null
    localApps.canOpenAingDesk = false
    localApps.failed = true
  } finally {
    localApps.scanning = false
    showLocalApps()
  }
}
function newThread(s) {
  s.turns = []
  s.result = null
  s.defaultPrompt = false
  s.testText = ''
  s.thread = [s.testID, s.kind].join('|')
  s.deviceTests = null
}
function performancePanel(s) {
  const tests = s.stats.slice(0, 10)
  const recorded = s.deviceTests
  const duration = (v) => (Number.isFinite(v) ? num(v) + ' ms' : '—')
  const table = (
    head,
    rows,
  ) => `<div class="compare-scroll" tabindex="0" role="region" aria-label="${tr('测试记录表')}"><table><thead><tr>${head.map((h) => '<th>' + h + '</th>').join('')}</tr></thead>
    <tbody>${rows.map((fields) => '<tr>' + fields.map((value, i) => `<td data-label="${esc(head[i])}">${esc(value)}</td>`).join('') + '</tr>').join('')}</tbody></table></div>`
  return `<article><div class="between"><h2>${tr('性能对比')}</h2>${b('deviceTests', tr('查看设备记录'), 'History', 'btn', '', s.deviceLoading)}</div>
  <p>${tr('本次连接最近 10 次测试 ·')} ${s.demo ? tr('耗时及用量均为模拟数据') : tr('耗时包含传输和设备处理')}${tr('。发送前的驻留状态来自最近快照，不能据此确定冷启动耗时。')}</p>
  ${
    tests.length
      ? table(
          [tr('时间'), tr('模型版本'), tr('方式'), tr('发送前'), tr('请求耗时'), tr('输入 Token'), tr('输出 Token'), tr('结果')],
          tests.map((r) => [
            r.time,
            r.id,
            tr(r.kind),
            tr(r.before),
            duration(r.elapsed),
            num(r.input),
            num(r.output),
            r.ok ? tr('成功') : tr('未完成'),
          ]),
        )
      : `<small>${tr('发送测试后，可在这里比较不同版本和轮次。')}</small>`
  }
  ${
    recorded
      ? `<h3>${tr('设备记录 ·')} ${esc(s.testID)}</h3><small>${tr('近 10 条来源标记为 FlashCLI Test 的调用，可能包含其他管理端。端到端速度按输出 Token 和设备总耗时计算。')}</small>
    ${
      typeof recorded === 'string'
        ? '<p>' + esc(recorded) + '</p>'
        : recorded.length
          ? table(
              [tr('时间'), tr('记录 ID'), tr('首 Token'), tr('设备耗时'), tr('端到端 Token/s'), tr('状态')],
              recorded.map((r) => [
                new Date(r.time).toLocaleString(locale),
                r.id,
                r.output_tokens > 0 ? duration(r.ttft_ms) : '—',
                duration(r.duration_ms),
                num(endToEndRate(r)),
                outcomeLabel(r),
              ]),
            )
          : `<p>${tr('暂无匹配记录，请稍后重试或前往用量统计核对来源。')}</p>`
    }`
      : ''
  }</article>`
}
function testing() {
  const s = session,
    { m, select } = selectTestModel()
  if (!m)
    return `<article>${empty(tr('暂无可测试的本地模型'), tr('测试台只列出已下载且明确支持文本对话或向量化的模型。'), nav(2, tr('查看本地模型')))}</article>`
  const caps = methods(m)
  if (!caps.includes(s.kind)) s.kind = caps[0]
  const thread = [s.testID, s.kind].join('|')
  if (s.thread && s.thread !== thread) newThread(s)
  s.thread = thread
  const chat = s.kind === 'openai.chat'
  const history = s.turns
    .map(
      (
        turn,
      ) => `<div class="test-turn"><small class="turn-label">${locale === 'en' ? tr('对话轮次') : '第'} ${turn.number} ${tr('轮 · 你')}</small><pre class="turn-input">${esc(turn.input)}</pre>
    <div class="between answer-tools"><small class="turn-label">${s.demo ? tr('演示回复') + ' ·' : tr('模型 ·')} ${num(turn.ms)} ms${turn.concise ? ' · ' + tr('简洁回答') : ''}</small>
      <div class="flex">${b('toggleSource', turn.raw ? tr('查看排版') : tr('查看原文'), '', 'link', turn.number)}${b('copyReply', tr('复制回复'), 'Copy', 'link', turn.number)}</div></div>
    <div class="answer-body">${turn.raw ? '<pre>' + esc(turn.answer) + '</pre>' : (turn.formatted ??= formatAnswer(turn.answer))}</div></div>`,
    )
    .reverse()
    .join('')
  return `<div class="cols test-grid"><article class="stack"><div class="between"><h2>${tr('发起本地测试')}</h2>${chat ? b('newThread', tr('新对话'), 'Plus', 'link', '', s.sending) : ''}</div>${select}
  ${chat ? `<small>${tr('切换模型或方式会清空对话。最多携带最近 6 轮完整问答，共 24,576 字符。性能记录保留至断开。')}</small>` : ''}
  <label>${tr('调用方式')}<select id="kind">${options(
    caps.map((c) => [c, c === 'openai.chat' ? tr('文本对话') : tr('文本向量化')]),
    s.kind,
  )}</select></label>
  ${chat ? `<label class="concise-option"><input type="checkbox" id="concise" ${s.concise ? 'checked' : ''} ${s.sending ? 'disabled' : ''}><span><b>${tr('简洁回答')}</b><small>${tr('优先给结论，简单计算只给结果。')}</small></span></label>` : ''}
  <label>${tr('输入内容')}<textarea id="prompt" rows="6" ${s.sending ? 'disabled' : ''} maxlength="8192">${esc(s.testText)}</textarea></label>
  <p>${s.demo ? tr('离线演示使用预设回复和示例用量，不会发送输入内容。') : `${tr('请求发送到')} ` + esc(s.url) + tr('。首次调用可能触发准备和加载，测试内容与结果仅在当前页面中显示。')}</p>
  ${b('send', s.sending ? tr('正在等待设备响应…') : tr('发送测试'), 'Send', 'primary', '', !!s.sending)}</article>
  <article class="response"><div class="between"><h2>${chat ? tr('连续对话') : tr('最近一次响应')}</h2>${nav(1, tr('测试用量'))}</div>${s.sending ? `<p>${tr('正在等待设备返回结果…')}</p>` : s.result?.() || empty(tr('等待首次测试'), tr('设备返回内容后，在此核对结果与耗时。'))}<div class="test-history">${history}</div></article></div>${performancePanel(s)}`
}
async function send() {
  const s = session,
    id = s.testID,
    kind = s.kind,
    text = s.testText.trim(),
    chat = kind === 'openai.chat'
  if (s.failures.local) return tell(tr('请先恢复设备连接'))
  if (!text) return tell(tr('请输入测试内容'))
  if (s.sending || !id || !endpoint(kind)) return
  if (!validId(id)) return tell(tr('仅支持对外模型 ID'))
  const model = s.models.find((m) => m.model === id)
  if (!model || !available(model) || !methods(model).includes(kind))
    return tell(tr('模型状态已改变，请刷新后再试'))
  const question = chat && !s.demo ? testQuestion(text, s.concise) : text
  if (question.length > 8192) return tell(tr('加入简洁回答提示后超过 8192 字符，请缩短输入或关闭简洁回答。'))
  const messages = chat ? chatContext(s.turns, question) : null
  const task = {
    id,
    before: states[model.resident] || '未知',
    kind: chat ? '对话' : '向量化',
    ok: false,
    time: now(),
  }
  s.sending = true
  render()
  const start = performance.now()
  let simulated
  try {
    const r = await api(
      s,
      '/v1' + endpoint(kind),
      chat ? { model: id, messages, max_tokens: 512, stream: false, ...(s.demo && { concise: s.concise }) } : { model: id, input: text },
    )
    const output = chat ? r.choices?.[0]?.message?.content : r.data?.[0]?.embedding
    if (chat ? typeof output !== 'string' || !output.trim() : !Array.isArray(output) || !output.length)
      throw Error(tr('响应没有可用的内容，请检查该模型的返回格式和输出限制。'))
    if (session !== s) return
    if (s.demo) simulated = r.demo_ms
    task.ok = true
    if (chat) {
      s.turns.push({
        number: (s.turns.at(-1)?.number || 0) + 1,
        input: text,
        concise: s.concise,
        answer: output,
        ms: simulated ?? Math.round(performance.now() - start),
      })
      if (s.turns.length > 30) s.turns.shift()
      s.defaultPrompt = false
      s.testText = ''
    }
    task.input = r.usage?.prompt_tokens
    task.output = chat ? r.usage?.completion_tokens : undefined
    s.result = () => chat
      ? `<small>${tr('本轮携带')} ${(messages.length - 1) / 2} ${tr('轮历史，保留最近 30 轮显示。')}</small>`
      : '<pre>' + esc(output.length + ` ${tr('维向量 · 前 8 项\n')}` + JSON.stringify(output.slice(0, 8))) + '</pre>'
  } catch (e) {
    const error = issue(e)
    const preparing = e.job && validJob(e.job)
    s.result = () => `<div class="error">${esc(error)}</div>` + (preparing ? nav(4, tr('查看准备任务')) : '')
    if (preparing) {
      register(s, e.job, id)
      if (session === s) track()
    }
  } finally {
    task.elapsed = simulated ?? Math.round(performance.now() - start)
    s.overviewAt = 0
    s.deviceTests = null
    s.stats.unshift(task)
    s.sending = false
    const resultBody = s.result
    const tokens = () => task.ok
      ? kv(tr('输入 Token'), num(task.input)) + (chat ? kv(tr('生成 Token'), num(task.output)) : '')
      : ''
    s.result = () => `<div class="test-summary">${kv(tr('模型'), id)}${resultBody()}
      <div class="test-values">${tokens()}${kv(tr('请求耗时'), num(task.elapsed) + ' ms')}</div></div>`
    if (session === s) {
      if (view === 6 || view === 1) render()
      refresh()
    }
  }
}

document.addEventListener('input', ({ target: t }) => {
  if (!session) return
  if (t.id === 'filter') {
    session.filter = t.value
    $('#local').innerHTML = libraryRows()
  }
  if (t.id === 'marketQ') {
    session.marketQ = t.value
    session.page = 1
    $('#catalog').innerHTML = catalogRows()
  }
  if (t.id === 'prompt') {
    session.defaultPrompt = false
    session.testText = t.value
  }
})
document.addEventListener('change', ({ target: t }) => {
  if (t.id === 'language') return switchLanguage(t.value)
  if (!session) return
  if (t.id === 'concise') {
    session.concise = t.checked
    return
  }
  if (['libraryStatus', 'libraryCap', 'librarySort'].includes(t.id)) {
    session[t.id] = t.value
    $('#local').innerHTML = libraryRows()
    return
  }
  if (t.id === 'cap' || t.id === 'scene') {
    session[t.id] = t.value
    session[t.id === 'cap' ? 'scene' : 'cap'] = ''
    session.page = 1
  } else if (['testID', 'kind'].includes(t.id)) session[t.id] = t.value
  else return
  render()
})
document.addEventListener('click', async (event) => {
  const button = event.target.closest('[data-action]')
  if (!button || button.disabled) return
  const { action, id } = button.dataset,
    s = session
  if (action === 'preview' && !s && !device) return startPreview()
  if (action === 'scanApps') return scanApps()
  if (action === 'mode') return setMode(+id)
  if (!s) return
  switch (action) {
    case 'nav':
      go(+id, view === 6 && !!button.closest('#screen'))
      break
    case 'menu':
      document.body.classList.toggle('show')
      break
    case 'disconnect':
      if (s.demo) {
        if (offline) location.reload()
        else {
          history.replaceState(null, '', location.pathname)
          gate()
        }
      } else gate(s.url)
      break
    case 'diagnose': {
      if (s.checking) return
      s.checking = true
      s.diagnostics = []
      render()
      const results = []
      for (let i = 0; i < checks.length && session === s; i += 4) {
        results.push(
          ...(await Promise.all(
            checks.slice(i, i + 4).map(([, path, valid]) => diagnose(path, valid, (p) => api(s, p))),
          )),
        )
      }
      s.checking = false
      s.checkedAt = now()
      s.diagnostics = results
      if (session === s && view === 7) render()
      break
    }
    case 'retryModels': {
      const task = syncResource(s, 'local', '/api/v1/models')
      updateSnapshot(s, 'local')
      await task
      break
    }
    case 'refresh':
      if (view === 0 || view === 2) s.overviewAt = 0
      if (view === 4) loadJobs(s)
      if (view === 5) scanApps()
      if (view === 1 && usagePanel) return usagePanel.refresh()
      if (view === 3) marketLoad()
      if (view === 4) track()
      button.disabled = true
      try {
        await refresh()
      } finally {
        button.disabled = false
      }
      break
    case 'marketSource':
      if (view === 3 && !device && s.scopeOpen !== (id === '1')) {
        s.scopeOpen = id === '1'
        render()
      }
      break
    case 'reload':
      marketLoad()
      break
    case 'page':
      s.page += Number(id)
      render()
      scrollTo(0, 0)
      break
    case 'close':
      dialog.close()
      break
    case 'expand':
      if (s.expanded.has(id)) s.expanded.delete(id)
      else s.expanded.add(id)
      $('#local').innerHTML = libraryRows()
      break
    case 'resetLibrary':
      s.filter = s.libraryStatus = s.libraryCap = s.librarySort = ''
      render()
      break
    case 'detail':
      detail(id)
      break
    case 'newThread':
      if (!s.sending) {
        newThread(s)
        render()
      }
      break
    case 'deviceTests': {
      const model = s.testID
      const thread = s.thread
      s.deviceLoading = true
      button.disabled = true
      try {
        const data = await api(
          s,
          '/api/v1/requests?' + new URLSearchParams({ app: 'FlashCLI Test', model, limit: '10' }),
        )
        if (thread === s.thread)
          s.deviceTests = list(data.requests).filter((r) => r.model === model && r.app === 'FlashCLI Test')
      } catch {
        if (thread === s.thread) s.deviceTests = tr('当前无法读取设备请求记录，请检查权限和版本。')
      } finally {
        s.deviceLoading = false
        if (s === session && view === 6) render()
      }
      break
    }
    case 'test':
      if (s.sending && id !== s.testID) return tell(tr('当前测试尚未完成，请稍后切换模型'))
      s.testID = id
      go(6)
      break
    case 'use':
      s.apps ??= { active: 'cherry', filter: '全部', search: '', custom: '', installed: null }
      s.apps.verifyModel = id
      if (!methods(s.models.find((m) => m.model === id) || {}).includes('openai.chat')) {
        Object.assign(s.apps, { active: 'manual', filter: '全部', search: '', custom: '' })
      }
      if (appModelChoices(s.models, s.apps.active === 'manual').ids.includes(id)) {
        s.apps.selections ??= {}
        s.apps.selections[s.apps.active] = new Set([id])
      }
      go(5)
      break
    case 'toggleSource': {
      const turn = s.turns.find((item) => item.number === +id)
      if (!turn) break
      turn.raw = !turn.raw
      button.textContent = turn.raw ? tr('查看排版') : tr('查看原文')
      button.closest('.test-turn').querySelector('.answer-body').innerHTML =
        turn.raw ? '<pre>' + esc(turn.answer) + '</pre>' : turn.formatted
      break
    }
    case 'copyReply':
    case 'copy': {
      const value = action === 'copy' ? id : s.turns.find((item) => item.number === +id)?.answer
      if (value == null) break
      const label = button.innerHTML
      try {
        await navigator.clipboard.writeText(value)
        button.textContent = tr('已复制')
        setTimeout(() => (button.innerHTML = label), 1600)
      } catch {
        popup(tr('请手动复制'), '<pre>' + esc(value) + '</pre>')
      }
      break
    }
    case 'jobFilter':
      s.jobFilter = id
      render()
      break
    case 'moreJobs':
      button.disabled = true
      await loadJobs(s, true)
      button.disabled = false
      break
    case 'dismissCached':
      s.cachedDownload = ''
      render()
      break
    case 'prepare':
      prepare(id)
      break
    case 'warm': {
      const reason = warmReason(s.models.find((m) => m.model === id))
      if (reason || s.warming.has(id)) return tell(reason || tr('启动中'))
      popup(tr('运行这个模型？'), copyline(id) +
        '<p>' + tr('将该版本加载到设备内存，可能影响其他模型的调度。不会发送推理请求或更改常驻策略。') + '</p>',
        b('close', tr('取消')) + b('confirmWarm', tr('确认运行'), 'Play', 'primary', id))
      break
    }
    case 'stop': {
      const reason = stopReason(s.models.find((m) => m.model === id))
      if (reason) return tell(reason)
      popup(tr('停止运行模型？'), copyline(id) +
        `<p>${tr('停止后将释放运行资源，保留已下载的文件和运行策略。下次调用可能需要重新加载。有活跃请求时不会强制停止。')}</p>`,
        b('close', tr('取消')) + b('confirmStop', tr('确认停止'), 'CircleStop', 'danger', id))
      break
    }
    case 'remove':
      popup(
        tr('确认移除模型文件？'),
        copyline(id) +
          `<p>${tr('将删除设备上这一版本的本地缓存。共享文件由服务端保留。以后使用可能需要重新下载。模型忙时将拒绝移除。')}</p>`,
        b('close', tr('返回')) + b('confirmRemove', tr('确认移除'), 'Trash2', 'danger', id),
      )
      break
    case 'cancelJob':
      popup(
        tr('取消下载任务？'),
        `<p>${tr('该任务可能被多个调用复用，取消会影响等待同一模型的请求。')}</p>`,
        b('close', tr('保留任务')) + b('confirmCancel', tr('确认取消'), '', 'danger', id),
      )
      break
    case 'events':
      popup(
        tr('任务阶段'),
        list(s.jobs.get(id)?.events)
          .slice(-50)
          .map((ev) => kv(esc(deviceLabel(ev.phase)), deviceLabel(ev.message)))
          .join(''),
      )
      break
    case 'confirmDownload':
    case 'confirmCancel':
    case 'confirmStop':
    case 'confirmWarm':
    case 'confirmRemove':
      await mutate(action, id, button)
      break
    case 'send':
      await send()
      break
  }
})
document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape') document.body.classList.remove('show')
})
setInterval(() => {
  if (session && !document.hidden) refresh({ automatic: true })
}, 5000)
setInterval(() => {
  if (session && !document.hidden) {
    track()
    if (view === 4 && !session.demo && Date.now() - session.jobsAt >= 10000) loadJobs(session)
  }
}, 2000)
const offline = document.body.dataset.transport === 'offline'
function startPreview() {
  if (device || session) return
  const demo = previewDevice()
  const conn = { demo, url: 'https://demo.example.invalid', token: '', device: false }
  if (!offline) history.replaceState(null, '', '?demo=1')
  begin(conn, { status: 'ok', version: tr('演示模式') })
}
languageMetadata()
if (offline || (!device && new URLSearchParams(location.search).get('demo') === '1')) startPreview()
else gate()
