import { tr, locale } from './i18n.js'
import { validId, available, methods, rootId } from './model.js'

// Public names double as suggested X-Flashcli-App values for clients with header support.
export const clients = [
  {
    id: 'cherry',
    name: 'Cherry Studio',
    kind: '对话',
    desc: '多模型对话',
    logo: 'app-logos/cherry.svg',
    steps: [
      '首次接入时添加服务商。已有 FlashCLI AIHost 时，直接核对地址，无需重复导入。',
      '点击「同步模型」，搜索完整模型 ID 并添加对应版本。导入服务地址不会自动选择模型。',
      '点击 API 地址旁的齿轮，添加下方请求头并保存。在新对话中选择该模型，发送一条消息。',
    ],
  },
  {
    id: 'chatbox',
    name: 'Chatbox',
    kind: '对话',
    desc: '一次接入多个模型',
    verified: '在 Chatbox 对话中切换模型，无需重复导入',
    observedSource: 'Mozilla',
    logo: 'app-logos/chatbox.png',
    steps: [
      '在「设置 → 模型提供方」中添加自定义服务商，选择 OpenAI API 兼容模式。',
      '将上面的 Base URL 填入「API 主机」，将「API 路径」设为 /chat/completions，按需填写密钥。',
      '在模型列表中添加完整模型 ID，点击「检查」并选择该模型进行测试。',
    ],
  },
  {
    id: 'aingdesk',
    name: 'AingDesk',
    kind: '对话',
    desc: '手动配置地址',
    verified: 'Mac 版 1.2.4 已验证对话接入',
    observedSource: 'OpenAI',
    logo: 'app-logos/aingdesk.png',
    steps: [
      '打开「第三方模型 API」，选择已有的 FlashCLI AIHost，或点击「添加模型服务商」。',
      '供应商名称填 FlashCLI AIHost，接口地址粘贴上面的 Base URL。按上方说明填写密钥并保存。',
      '进入该服务商，等待自动获取模型列表，确认已启用完整模型 ID 对应的版本。',
      '回到对话页，手动选择该版本。若列表未更新，保存当前工作后按 ⌘R 刷新 Mac 客户端。',
    ],
  },
  {
    id: 'opencode',
    name: 'OpenCode',
    kind: '编程',
    desc: '编程助手',
    logo: 'app-logos/opencode.svg',
    steps: [
      '添加 OpenAI 兼容的自定义服务商，将 baseURL 指向上方地址。',
      '在 models 中使用完整模型 ID，按需在 headers 中添加来源标识。请单独验证工具调用能力。',
    ],
  },
  {
    id: 'cursor',
    name: 'Cursor',
    kind: '编程',
    desc: '代码编辑器',
    logo: 'app-logos/cursor.svg',
    steps: [
      '先确认当前版本的请求是否可以直达局域网。若请求经云端转发，私网地址可能不可达，请勿把管理端口暴露到公网。',
      '仅在支持本地直连时，核对 OpenAI Base URL 和模型 ID。变更全局地址前请保留原配置。',
    ],
  },
  {
    id: 'vscode',
    name: 'VS Code',
    kind: '编程',
    desc: '搭配 Continue 扩展',
    logo: 'app-logos/vscode.svg',
    steps: [
      '先确认已安装 Continue 扩展。本机识别只检测 VS Code，不检测扩展。',
      '在 Continue 模型配置中将 provider 设为 openai，apiBase 填入服务地址，model 填入完整模型 ID。',
    ],
  },
  {
    id: 'zed',
    name: 'Zed',
    kind: '编程',
    desc: '代码编辑器',
    logo: 'app-logos/zed.svg',
    steps: [
      '打开 Agent Settings，在 LLM Providers 里添加 OpenAI 兼容服务商。',
      '填入 API URL 和模型 ID。上下文窗口按实际模型设置，工具调用需另外验证。',
    ],
  },
  {
    id: 'anything',
    name: 'AnythingLLM',
    kind: '对话',
    desc: '知识库问答',
    logo: 'app-logos/anything.svg',
    steps: [
      '在语言模型设置中选择 Generic OpenAI，填写服务地址。',
      '填入对话模型 ID。知识库需要的向量模型需单独配置。',
    ],
  },
  {
    id: 'webui',
    name: 'Open WebUI',
    kind: '对话',
    desc: '网页对话',
    logo: 'app-logos/webui.svg',
    steps: [
      '在管理员设置的连接中添加 OpenAI 兼容服务。确认运行 Open WebUI 的主机或容器能访问 AIHost。',
      '填写服务地址，保存后在模型列表选择对应版本。',
    ],
  },
]
const manualClient = {
  id: 'manual',
  name: '其他应用',
  desc: '手动配置',
  icon: 'SlidersHorizontal',
  steps: [
    '选择客户端支持的 OpenAI 兼容接口，确认应用所在电脑可访问 AIHost。',
    '填写服务地址和完整模型 ID，确保请求路径只有一个 /v1。需要身份验证时向管理员索取推理专用凭据。',
  ],
}
const allClients = [...clients, manualClient]

export function findClients({ installed, filter, search }) {
  const normalize = (value) => value.toLowerCase().replace(/\s+/g, '')
  const term = normalize(search)
  const has = (a) => installed?.includes(a.id)
  return clients
    .filter(
      (a) =>
        (filter === '已安装' ? has(a) : filter === '全部' || a.kind === filter) &&
        [a.name, a.desc, a.kind, tr(a.desc), tr(a.kind)].some((part) => normalize(part).includes(term)),
    )
    .sort((a, b) => Number(!!has(b)) - Number(!!has(a)))
}

function importBase({ url, token, demo, system }) {
  if (demo || token || system?.auth !== false) return null
  let base
  try {
    base = new URL(url)
  } catch {
    return null
  }
  if (!['https:', 'http:'].includes(base.protocol) || base.origin !== url) return null
  return url + '/v1'
}

// Provider identity must stay stable across model changes, but not across hosts.
function appProvider(url) {
  const origin = new URL(url)
  const key = origin.host.replace(/[^a-z0-9]/g, c => '-' + c.charCodeAt(0).toString(16))
  return { id: 'flashcli-' + origin.protocol.slice(0, -1) + '-' + key, name: 'FlashCLI AIHost - ' + origin.host }
}

export function cherryImport(session) {
  const baseUrl = importBase(session)
  if (!baseUrl) return null
  // The client accepts provider metadata, not models or extra request headers.
  const payload = {
    ...appProvider(session.url),
    type: 'openai',
    baseUrl,
    apiKey: 'local-no-auth',
  }
  return 'cherrystudio://providers/api-keys?v=1&data=' + encodeURIComponent(btoa(JSON.stringify(payload)))
}

// Only offer exact versions that can be used without starting a download.
function appRestriction(m, custom) {
  if (!validId(m?.model) || !m.model.includes(':')) return '需要明确版本'
  if (m.access?.scope === 'vendor_only') return '仅厂商可用'
  if (m.serve === false || m.availability?.reason === 'not_servable') return '该本地版本未提供推理服务。'
  if (m.availability?.state === 'incompatible') return '当前设备不满足该版本的运行要求。'
  if (!methods(m).includes('openai.chat') && !(custom && methods(m).includes('openai.embeddings')))
    return custom ? '未声明对话或向量能力' : '未声明对话能力'
  return ''
}
const isChatVersion = (m) => !appRestriction(m, false)
export function appModelChoices(rows, custom = false) {
  const ids = [], excluded = []
  const versions = new Map(rows.filter((m) => m?.model).map((m) => [m.model, m]))
  for (const [id, row] of versions) {
    const reason = appRestriction(row, custom) || (!available(row) && '尚未下载完成或加载')
    if (reason) excluded.push([id, reason])
    else ids.push(id)
  }
  return { ids, excluded, models: new Set([...versions.keys()].map(rootId)).size, total: versions.size }
}
export function chatboxModels(rows) {
  return appModelChoices(rows).ids
}
export function chatboxImport(session, model) {
  const apiHost = importBase(session)
  const records = Array.isArray(model) ? model : [model]
  if (!apiHost || !records.length || !records.every(isChatVersion)) return null
  const ids = [...new Set(records.map((m) => m.model))]
  // Chatbox imports one provider at a time and ignores custom request headers.
  const payload = {
    ...appProvider(session.url),
    isCustom: true,
    type: 'openai',
    settings: {
      apiHost,
      apiPath: '/chat/completions',
      apiKey: 'local-no-auth',
      models: ids.map((modelId) => ({ modelId, type: 'chat' })),
    },
  }
  return 'chatbox://provider/import?config=' + encodeURIComponent(btoa(JSON.stringify(payload)))
}

export function appMarker(value) {
  const name = value.trim()
  return /^[\x20-\x7e]{1,80}$/.test(name) ? name : ''
}

export async function detectApps(session = {}) {
  if (session.demo || session.device) return null
  const response = await fetch('/local/apps', {
    headers: { 'X-Flash-Console': '1' },
    signal: AbortSignal.timeout(4000),
    credentials: 'omit',
    cache: 'no-store',
    redirect: 'error',
  })
  if (!response.ok) throw Error(tr('无法读取本机应用'))
  const { installed, canOpenAingDesk } = await response.json()
  if (installed === null) return null
  if (!Array.isArray(installed)) throw Error(tr('应用清单格式错误'))
  return {
    installed: clients.filter((a) => installed.includes(a.id)).map((a) => a.id),
    canOpenAingDesk: canOpenAingDesk === true && installed.includes('aingdesk'),
  }
}

export function sourcePath(name, model) {
  if (!appMarker(name) || !model) throw Error(tr('请选择应用和模型'))
  return '/api/v1/requests?' + new URLSearchParams({ app: appMarker(name), model, limit: '1', offset: '0' })
}

export function latestSource(data, name, model) {
  if (!Array.isArray(data?.requests) || !Number.isSafeInteger(data.total) || data.total < 0)
    throw Error(tr('请求记录格式不兼容'))
  if (!data.total && !data.requests.length) return null
  const row = data.requests[0]
  if (!data.total || row?.app !== name || row.model !== model) throw Error(tr('设备返回的应用或模型不匹配'))
  return row
}

const clientMark = (ic) => (a) =>
  `<span class="ap-mark" aria-hidden="true">${a.logo ? `<img src="${a.logo}" alt="">` : ic(a.icon, 22)}</span>`

// Only match an explicitly reported application. observedSource values can be shared by many clients.
export const appName = (x) => (x === 'unknown' || !x ? tr('未识别来源') : x)
const sourceKey = (name) => String(name ?? '').trim().toLowerCase().replace(/[ _-]+/g, '')
const sourceClients = new Map(clients.map((client) => [sourceKey(client.name), client]))
sourceClients.set('visualstudiocode', sourceClients.get('vscode'))
export function sourceMark(ic, name) {
  const key = sourceKey(name)
  const client = sourceClients.get(key)
  if (client) return clientMark(ic)(client)
  if (key === 'flashclitest')
    return '<span class="ap-mark" aria-hidden="true"><img class="ap-flash-symbol" src="./FlashCLI.svg" alt=""></span>'
  const mark = clientMark(ic)
  if (!key || key === 'unknown') return mark({ icon: 'CircleHelp' })
  if (key === 'mozilla') return mark({ icon: 'Monitor' })
  if (key === 'openai' || key === 'aisdk') return mark({ icon: 'CodeXml' })
  return mark({ icon: 'LayoutGrid' })
}

function clientItem(state, ic) {
  const flag = (a) => (state.installed?.includes(a.id) ? `<span class="ap-installed">${tr('已安装')}</span>` : '')
  const mark = clientMark(ic)
  return (a) =>
    `<button type="button" data-client="${a.id}" aria-pressed="${a.id === state.active}">${mark(a)}<span class="ap-name"><b>${tr(a.name)}</b><small>${tr(a.desc)}</small></span>${flag(a)}${ic('ChevronRight', 15)}</button>`
}
function clientList(state, ic, b) {
  const item = clientItem(state, ic)
  const rows = findClients(state)
  return (
    rows.map(item).join('') ||
    `<div class="ap-none"><p>${state.search ? tr('没有匹配的应用') : tr('未在常用位置找到应用')}</p>${b('resetApps', tr('查看全部应用'), '', 'link')}</div>`
  )
}

export function appGuide(s, { modelLabel, esc, ic, b, copyline, empty, nav, tag, endpoint }) {
  const state = s.apps
  state.auth = s.system?.auth
  const app = allClients.find((a) => a.id === state.active) || manualClient
  const isCherry = app.id === 'cherry'
  const isChatbox = app.id === 'chatbox'
  const isAingDesk = app.id === 'aingdesk'
  const custom = app === manualClient
  const name = custom ? appMarker(state.custom) : app.name
  const canDetect = !s.device && !s.demo
  const hasImport = isCherry || isChatbox
  const choices = appModelChoices(s.models, custom)
  const { ids, excluded } = choices
  state.modelKey = JSON.stringify(choices)
  const saved = state.selections?.[app.id]
  const selected = new Set(ids.filter((id) => !saved || saved.has(id)))
  const importing = isCherry
    ? cherryImport(s)
    : isChatbox
      ? chatboxImport(
          s,
          s.models.filter((row) => selected.has(row.model) && isChatVersion(row) && available(row)),
        )
      : null
  const mark = clientMark(ic)
  const filters = ['全部', ...(Array.isArray(state.installed) ? ['已安装'] : []), '对话', '编程']
  const labels = filters
    .map(
      (v) =>
        `<button type="button" data-kind="${v}" class="${state.filter === v ? 'on' : ''}" aria-pressed="${state.filter === v}">${tr(v)}${v === '已安装' ? ' ' + state.installed.length : v === '全部' ? ' ' + clients.length : ''}</button>`,
    )
    .join('')
  const item = clientItem(state, ic)
  const sourceInfo = state.scanning
    ? tr('正在识别本机应用…')
    : state.failed
      ? tr('识别失败，可重试或从列表选择。')
      : Array.isArray(state.installed)
        ? tr('仅检查本机常用安装位置，可能有遗漏。')
        : s.demo
          ? tr('演示模式不读取本机应用。')
          : tr('当前环境不支持本机识别，请手动选择。')
  const selectApps = `<article class="ap-choose">
 <div class="between"><h2>${tr('第三方应用')}</h2>${canDetect ? b('scanApps', state.scanning ? tr('识别中') : tr('重新识别'), 'RefreshCw', 'link', '', state.scanning) : ''}</div>
 <div class="ap-search">${ic('Search', 16)}<input id="app-search" type="search" aria-label="${tr('搜索第三方应用')}" placeholder="${tr('搜索应用名称或用途')}" value="${esc(state.search)}"></div>
 <div class="seg">${labels}</div>
 <div class="ap-items">${clientList(state, ic, b)}</div>
 <div class="ap-manual">${item(manualClient)}</div>
 <small>${sourceInfo}</small></article>`
  const copy = (v) => b('copy', tr('复制'), 'Copy', 'link', v)
  const address = s.url + '/v1'
  const picker = () =>
    ids.length
      ? `<div class="ap-field">
    <div class="between"><b>${custom ? tr('模型版本') : tr('对话模型')} <small aria-live="polite">${tr('已选')} ${selected.size} / ${ids.length}</small></b>
    <div class="flex"><button type="button" class="link" data-pick="all">${tr('全选')}</button><button type="button" class="link" data-pick="none">${tr('清空')}</button></div></div>
    <div class="cb-models" role="group" aria-label="${tr('选择要接入的模型版本')}">${ids.map((id) => `<div><label><input type="checkbox" data-model-id="${esc(id)}" ${selected.has(id) ? 'checked' : ''}>${modelLabel(id)}</label>${copy(id)}</div>`).join('')}</div>
    <div class="between ap-copy-list"><small>${hasImport ? tr('仅列出已下载或已加载、支持对话且有明确版本的模型。') : tr('勾选用于复制和验证，请在应用中手动添加模型。')}</small>
    ${b('copy', tr('复制所选模型 ID'), 'Copy', 'link', [...selected].join('\n'), !selected.size)}</div></div>`
      : empty(tr('暂无可选模型'), tr('请先下载适合该应用的模型。'), nav(3, tr('获取模型')))
  const fields = `<div class="ap-field"><label>${tr('OpenAI 兼容 Base URL')}</label>${copyline(address)}</div>
 <small>${tr('本地模型')} ${choices.models} · ${tr('全部版本')} ${choices.total} · ${tr('可选版本')} ${ids.length}</small>
 ${picker()}
 ${excluded.length ? `<details class="ap-excluded"><summary>${tr('查看不可选原因')} (${excluded.length})</summary>
 ${excluded.map(([id, reason]) => `<div>${modelLabel(id)}<small>${tr(reason)}</small></div>`).join('')}
 ${nav(2, tr('查看本地模型'))}</details>` : ''}`
  const auth = s.demo
    ? tr('演示配置，不会打开外部应用或请求真实设备。')
    : s.system?.auth === false && !s.token
      ? tr('设备未启用鉴权。若客户端要求填写密钥，可使用占位值 local-no-auth。')
      : tr('请在可信客户端中手动填写推理专用密钥。控制台不会复制或导出连接令牌。')
  const loopback = /^https?:\/\/(127\.0\.0\.1|localhost|\[::1\])(:|$)/.test(s.url)
  const subtitle =
    tr(app.verified) ||
    (isCherry ? tr('Mac 版 2.2.8 已验证对话接入') : custom ? tr('OpenAI 兼容服务') : tr('手动配置 · 兼容性待验证'))
  let action = ''
  let note = ''
  if (isCherry) {
    if (!s.demo) action = `<a class="btn" href="cherrystudio://navigate/settings/provider">${tr('打开 Cherry Studio')} ${ic('ChevronRight', 15)}</a>${importing ? `<a class="primary" href="${esc(importing)}">${tr('导入服务地址')}</a>` : ''}`
    note = importing
      ? tr('导入只添加服务商。请在 Cherry Studio 同步模型，再按所选 ID 添加版本。')
      : tr('在 Cherry Studio 配置服务商并同步模型。勾选用于复制 ID 和验证，不会改写客户端。')
  } else if (isChatbox) {
    if (importBase(s)) {
      const title = tr('导入地址和所选模型')
      action = importing
        ? `<a class="primary" href="${esc(importing)}">${title}</a>`
        : `<button class="primary" disabled>${title}</button>`
      note = selected.size
        ? tr('首次接入时导入一次即可。若提示提供方 ID 已存在，保存会覆盖原配置和模型列表。只需切换模型时请取消。')
        : tr('请至少选择一个对话模型。')
    } else note = tr('在 Chatbox 的同一提供方下添加所选模型。以后在对话中切换，无需重新导入。')
  } else if (isAingDesk) {
    const enabled = canDetect && state.canOpenAingDesk && !state.scanning
    action = b('openAingDesk', tr('打开 AingDesk'), '', 'primary', '', !enabled)
    if (!enabled && !s.demo)
      note = state.scanning
        ? tr('正在识别本机应用…')
        : tr('仅在 Mac 联调版识别到 AingDesk 后可直接打开，其他环境请手动启动。')
  }
  const intro = `<div class="ap-top"><div class="flex">${mark(app)}<div><h2>${tr(app.name)}</h2><small>${subtitle}</small></div></div>
 ${hasImport ? tag(importing || (isChatbox && importBase(s)) ? (isCherry ? tr('可导入地址') : tr('可批量导入')) : tr('手动配置')) : action ? `<div class="act">${action}</div>` : ''}</div>
 ${isAingDesk ? `<p class="ap-tip" id="ap-action-note" role="status">${note}</p>` : ''}`
  const connection = hasImport
    ? `<div class="ap-connect"><p>${note}</p>${action ? `<div class="act">${action}</div>` : ''}</div>`
    : ''
  const steps = app.steps.map(tr)
  if (isCherry && !importing && !s.demo)
    steps[0] =
      tr('打开模型服务，添加 OpenAI 兼容服务商或选择已有的 FlashCLI AIHost，填写服务地址及推理专用密钥。')
  const manualSteps = `<ol>${steps.map((text) => `<li>${text}</li>`).join('')}${isCherry || app.observedSource ? '' : `<li>${tr('若应用支持自定义请求头，请配置下方标识后再发起对话。')}</li>`}</ol>`
  const instructions =
    isChatbox && importBase(s)
      ? `<div class="ap-steps"><h3>${tr('接入和切换模型')}</h3><ol>
       <li>${tr('勾选常用模型，点击「导入地址和所选模型」，在 Chatbox 核对后保存。')}</li>
       <li>${tr('在同一对话的模型菜单中选择 FlashCLI AIHost 下的其他模型。切换时无需再次导入。')}</li>
       <li>${tr('如需保留已有配置，请在 Chatbox 的「模型提供方」中手动补充缺少的模型 ID。')}</li>
       </ol><details><summary>${tr('未能唤起 Chatbox？查看手动配置')}</summary>${manualSteps}</details></div>`
      : `<div class="ap-steps"><h3>${app.observedSource ? tr('手动配置') : tr('接入步骤')}</h3>${manualSteps}</div>`
  const versions = [...selected]
  const verify = `<article class="ap-source verify"><div class="between"><h2>${tr('验证首次调用')}</h2>${nav(1, tr('查看用量统计'))}</div>
    <p>${tr('选好应用和模型，完成上方配置后，点击「开始验证」。在应用里发送一条消息，收到回复后核对新增记录。')}</p>
    <div class="tools"><select data-model-picker aria-label="${tr('验证模型')}" id="verify-model" ${versions.length ? '' : 'disabled'}>
      ${versions.length ? versions.map((id) => `<option value="${esc(id)}" ${state.verifyModel === id ? 'selected' : ''}>${esc(id)}</option>`).join('') : `<option value="">${tr('请先选择可用模型')}</option>`}
    </select>${b('beginVerify', tr('开始验证'), 'Play', 'btn', '', !versions.length || !name)}
    ${!hasImport && versions.length ? b('test', tr('验证一次调用'), 'Play', 'link', versions.includes(state.verifyModel) ? state.verifyModel : versions[0]) : ''}
    ${s.demo ? b('sampleVerify', tr('模拟应用调用'), '', 'btn', '', true) : ''}
    ${b('verifyNew', tr('核对新增记录'), 'History', 'btn', '', true)}</div>
    <small>${s.demo ? tr('演示模式只生成模拟记录，不会打开应用。') : ''}${tr('验证只读取记录，来源由客户端自报，无需发送密钥或对话内容。')}</small>
    <div id="verify-result" role="status"></div></article>`
  const header = app.observedSource
    ? `<article class="ap-source"><div class="between"><h2>${tr('应用来源')}</h2></div>
       <p class="ap-tip">${tr('Mac 版实测来源为')} ${tag(app.observedSource)}${tr('。此版本未发现自定义请求头入口。多个应用可能共用该名称，请结合模型和时间核对。')}</p></article>`
    : `<article class="ap-source"><div class="between"><h2>${tr('应用来源标识')}</h2>${b('checkSource', tr('核对请求记录'), 'History', 'btn', '', !name || !selected.size)}</div>
 <small>${tr('核对请求记录时使用下方选定的验证模型。')}</small>
 <div class="ap-pair"><div><label>${tr('请求头名称')}</label>${copyline('X-Flashcli-App')}</div>
 <div>${custom ? `<label for="app-label">${tr('请求头取值')}</label>` : `<label>${tr('请求头取值')}</label>`}${custom ? `<div class="copyline"><input id="app-label" placeholder="${tr('英文应用名，如 My App')}" maxlength="80" value="${esc(state.custom)}">${b('copy', tr('复制'), 'Copy', 'link', name, !name)}</div>` : copyline(name)}</div></div>
 <p class="ap-tip">${custom ? tr('请输入 1–80 个可打印 ASCII 字符。') : ''}${tr('未设置时，设备可能记录为 ai-sdk 或 unknown。核对只查询所选应用和模型的最近一条记录，不发送推理请求。')}</p>
 <div id="app-result" role="status"></div></article>`
  return `<section id="connect-apps">${selectApps}<div class="ap-content"><article class="ap-config">${intro}${fields}${connection}
 <p class="ap-auth">${ic('Info', 15)}<span>${auth}${loopback ? ` ${tr('回环地址仅限同一台电脑使用。')}` : ''}</span></p>
 ${
   custom
     ? [...new Set(s.models.filter(m => selected.has(m.model)).flatMap(methods))]
         .map((c) => copyline('/v1' + endpoint(c)))
         .join('')
     : ''
 }
 ${instructions}</article>${header}${verify}</div></section>`
}

export function bindApps(el, s, props, render, load) {
  const state = s.apps
  const find = (q) => el.querySelector(q)
  const activeName = () =>
    state.active === 'manual' ? appMarker(state.custom) : clients.find((c) => c.id === state.active)?.name
  const actual = clients.find((c) => c.id === state.active)
  const verifyModel = find('#verify-model')
  const begin = find('[data-action=beginVerify]')
  const verifyNew = find('[data-action=verifyNew]')
  const sample = find('[data-action=sampleVerify]')
  const feedback = find('#verify-result')
  let baseline,
    epoch = 0
  function resetCheck() {
    epoch++
    baseline = undefined
    feedback.textContent = ''
    begin.disabled = !verifyModel.value || !activeName()
    verifyNew.disabled = true
    if (sample) sample.disabled = true
  }
  verifyModel.onchange = () => {
    state.verifyModel = verifyModel.value
    const test = find('[data-action=test]')
    if (test) test.dataset.id = verifyModel.value
    if (queryButton) {
      generation++
      result.textContent = ''
      queryButton.disabled = !verifyModel.value || !activeName()
    }
    resetCheck()
  }
  async function check(action) {
    const name = actual?.observedSource || activeName()
    const model = verifyModel.value
    if (!model || !name) return
    if (action === 'beginVerify') baseline = undefined
    const stamp = ++epoch
    begin.disabled = verifyNew.disabled = true
    if (sample) sample.disabled = true
    feedback.textContent = tr('正在核对…')
    try {
      if (action === 'sampleVerify' && s.demo) {
        await load('demo:verify', { app: name, model })
        s.overviewAt = 0
        if (stamp === epoch) feedback.textContent = tr('已生成模拟请求，请核对新增记录。')
        return
      }
      const data = await load(sourcePath(name, model))
      if (stamp !== epoch || !el.isConnected) return
      const row = latestSource(data, name, model)
      if (row && (!Number.isSafeInteger(row.id) || row.id < 0)) throw Error(tr('缺少记录编号'))
      if (action === 'beginVerify') {
        baseline = row?.id ?? null
        feedback.textContent = s.demo
          ? tr('已记录起点。请点击「模拟应用调用」。')
          : tr('已记录起点。请在应用中使用所选模型发起一次调用。')
      } else if (!row || baseline === undefined || (baseline !== null && row.id <= baseline)) {
        feedback.textContent = tr('未发现新增记录。请核对模型版本、应用来源和请求是否完成，稍后重试。')
      } else {
        const ok = props.requestSuccess(row)
        const label = actual?.observedSource ? tr('可能匹配 · 来源名称可被多个应用共用') : tr('检测到匹配的新增记录')
        const value = (n) => (Number.isFinite(n) && n >= 0 ? n : '—')
        feedback.textContent =
          label +
          ' · ' +
          (ok === true ? tr('请求成功') : ok === false ? tr('请求失败') : tr('状态未知')) +
          '\n#' +
          row.id +
          ' · ' +
          row.app +
          ' · ' +
          row.model +
          ' · ' +
          (Number.isFinite(Date.parse(row.time))
            ? new Date(row.time).toLocaleString(locale, { hour12: false })
            : tr('时间未知')) +
          `${tr('\n总计')} ` +
          value(row.total_tokens) +
          ` ${tr('Token · 首 Token')} ` +
          value(row.ttft_ms) +
          ` ${tr('ms · 总耗时')} ` +
          value(row.duration_ms) +
          ' ms'
      }
    } catch (e) {
      if (stamp === epoch)
        feedback.textContent = [401, 403].includes(e.status)
          ? tr('无权查询请求记录。')
          : tr('无法核对记录，请检查接口版本和连接。')
    } finally {
      if (stamp === epoch) {
        begin.disabled = false
        verifyNew.disabled = baseline === undefined
        if (sample) sample.disabled = baseline === undefined
      }
    }
  }
  const result = find('#app-result')
  const queryButton = find('[data-action=checkSource]')
  let generation = 0
  const listArea = find('.ap-items')
  listArea.scrollTop = state.scroll || 0
  listArea.onscroll = () => {
    if (el.isConnected) state.scroll = listArea.scrollTop
  }
  find('#app-search').oninput = (e) => {
    state.search = e.target.value
    state.scroll = listArea.scrollTop = 0
    listArea.innerHTML = clientList(state, props.ic, props.b)
  }
  const custom = find('#app-label')
  if (custom)
    custom.oninput = () => {
      state.custom = custom.value
      const name = activeName()
      const btn = custom.nextElementSibling
      btn.disabled = !name
      btn.dataset.id = name
      queryButton.disabled = !name || !verifyModel.value
      resetCheck()
      generation++
      result.textContent = state.custom && !name ? tr('请使用英文名称，可包含数字和空格。') : ''
    }
  const picker = find('.cb-models')
  if (picker) {
    const update = (selection, selector) => {
      const top = picker.scrollTop
      state.selections ??= {}
      state.selections[state.active] = selection
      render()
      const next = document.querySelector('#connect-apps .cb-models')
      next.scrollTop = top
      document.querySelector('#connect-apps ' + selector)?.focus({ preventScroll: true })
    }
    picker.onchange = (e) => {
      const ids = Array.from(picker.querySelectorAll('input:checked'), (input) => input.dataset.modelId)
      update(new Set(ids), '[data-model-id="' + CSS.escape(e.target.dataset.modelId) + '"]')
    }
    for (const btn of el.querySelectorAll('[data-pick]')) {
      const choice = btn.dataset.pick
      btn.onclick = () => update(choice === 'all' ? null : new Set(), '[data-pick="' + choice + '"]')
    }
  }
  el.onclick = async (event) => {
    const btn = event.target.closest('button')
    if (!btn || btn.disabled) return
    const { action, client, kind } = btn.dataset
    if (client) {
      state.active = client
      render()
      const target = document.querySelector('#connect-apps .ap-content')
      if (matchMedia('(max-width: 780px)').matches) target.scrollIntoView({ block: 'start' })
      else
        document
          .querySelector('#connect-apps [aria-pressed=true][data-client]')
          ?.focus({ preventScroll: true })
      return
    }
    if (kind || action === 'resetApps') {
      state.filter = kind || '全部'
      state.search = ''
      const matches = findClients(state)
      if (matches.length && !matches.some((a) => a.id === state.active)) state.active = matches[0].id
      state.scroll = 0
      render()
      return
    }
    if (
      action === 'openAingDesk' &&
      state.active === 'aingdesk' &&
      state.canOpenAingDesk &&
      !s.demo &&
      !s.device
    ) {
      const note = find('#ap-action-note')
      btn.disabled = true
      note.textContent = tr('正在打开 AingDesk…')
      try {
        const response = await fetch('/local/apps/aingdesk/open', {
          method: 'POST',
          headers: { 'X-Flash-Console': '1' },
          credentials: 'omit',
          redirect: 'error',
          signal: AbortSignal.any([s.abort.signal, AbortSignal.timeout(6500)]),
        })
        if (response.status !== 204) throw Error()
        note.textContent = tr('已请求系统打开 AingDesk，请按下方步骤配置。')
      } catch {
        note.textContent = tr('未能打开 AingDesk，请重新识别或手动启动。')
      } finally {
        btn.disabled = false
      }
      return
    }
    if (['beginVerify', 'verifyNew', 'sampleVerify'].includes(action)) return check(action)
    const sourceModel = verifyModel.value
    if (action !== 'checkSource' || !queryButton || !sourceModel) return
    const name = activeName()
    if (!name) return
    const version = ++generation
    btn.disabled = true
    result.textContent = tr('正在查询设备记录…')
    try {
      const data = await load(sourcePath(name, sourceModel))
      if (!el.isConnected || version !== generation) return
      const row = latestSource(data, name, sourceModel)
      if (!row) {
        result.textContent = tr('尚未找到该应用与模型的匹配记录。请核对请求头和模型版本，完成一次调用后重试。')
        return
      }
      const when = Number.isFinite(Date.parse(row.time))
        ? new Date(row.time).toLocaleString(locale, { hour12: false })
        : tr('时间未知')
      const n = (v) =>
        Number.isFinite(v) && v >= 0 ? v.toLocaleString(locale, { maximumFractionDigits: 2 }) : '—'
      const success = props.requestSuccess(row)
      const status = success === true ? tr('成功') : success === false ? tr('失败') : tr('状态未知')
      result.textContent = `${tr('最近匹配')}${Number.isInteger(row.id) ? ' #' + row.id : ''} · ${row.app}　${when}　${status}（HTTP ${n(row.status)}${tr('）\n输入')} ${n(row.input_tokens)}　${tr('输出')} ${n(row.output_tokens)}　${tr('总计')} ${n(row.total_tokens)} ${tr('Token　首 Token')} ${n(row.ttft_ms)} ${tr('ms　总耗时')} ${n(row.duration_ms)} ms`
    } catch (e) {
      if (!el.isConnected || version !== generation) return
      result.textContent = [404, 405, 501].includes(e.status)
        ? tr('当前设备不支持查询请求记录。')
        : [401, 403].includes(e.status)
          ? tr('没有读取请求记录的权限。')
          : tr('无法核实设备记录，请检查连接或接口版本。')
    } finally {
      if (version === generation) btn.disabled = false
    }
  }
}
