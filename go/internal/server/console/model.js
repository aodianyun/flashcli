import { tr } from './i18n.js'
import { passwordDigest } from './vendor/md5.js'

export const validId = (model) =>
  !(
    typeof model !== 'string' ||
    model.length > 400 ||
    !/^([a-zA-Z0-9_][a-zA-Z0-9_.-]*\/)[a-zA-Z0-9_][a-zA-Z0-9_.-]*(:[a-zA-Z0-9_][a-zA-Z0-9_.+-]*)?$/.test(
      model,
    ) ||
    /^flashcli-bundle\//i.test(model) ||
    /:latest$/i.test(model)
  )
export const states = {
  absent: '未下载',
  preloading: '准备中',
  preloaded: '已下载',
  unloading: '移除中',
  stopped: '未运行',
  starting: '启动中',
  ready: '就绪',
  busy: '推理中',
  draining: '等待释放',
  stopping: '停止中',
  running: '进行中',
  done: '已完成',
  failed: '失败',
  canceled: '已取消',
}
export function address(raw) {
  let u
  try {
    u = new URL(raw.trim())
  } catch {
    throw Error(tr('请填写包含 http:// 或 https:// 的服务地址'))
  }
  if (
    u.username ||
    u.password ||
    u.search ||
    u.hash ||
    !/^\/(v1\/?|api\/v1\/?)?$/.test(u.pathname) ||
    !['https:', 'http:'].includes(u.protocol)
  )
    throw Error(tr('地址仅包含主机、端口和可选的 /v1'))
  return u.origin
}
export const list = (a) => (Array.isArray(a) ? a : [])
export const short = (id) => (id || '').split('/').at(-1)
export const rootId = (id) => id.split(':')[0]
export const available = (m) => m.preload === 'preloaded' || isLive(m)
export const isLive = (m) => ['ready', 'busy', 'starting', 'draining', 'stopping'].includes(m.resident)
export function warmReason(m) {
  if (!m || !validId(m.model) || !m.model.includes(':')) return tr('请先核对模型版本。')
  if (m.preload !== 'preloaded') return tr('请先下载该版本。')
  if (m.resident !== 'stopped' || m.active_requests > 0) return tr('模型状态已变化，请刷新后再试')
  if (m.serve === false || m.availability?.reason === 'not_servable') return tr('该本地版本未提供推理服务。')
  if (m.serve !== true) return tr('设备未确认该版本支持启动。')
  if (m.availability?.state === 'incompatible') return tr('当前设备不满足该版本的运行要求。')
  if (m.availability?.state === 'resource_unavailable') return tr('当前资源不足，请稍后刷新再试。')
  return ''
}
export function stopReason(m) {
  if (!m || !validId(m.model) || !m.model.includes(':')) return tr('请先核对模型版本。')
  if (m.active_requests > 0 || m.resident === 'busy' || m.stop_blocked_reason === 'active_requests')
    return tr('模型有活跃请求，请等待请求结束。')
  if (m.stop_blocked_reason === 'background_busy') return tr('后台任务尚未结束，请稍后再试。')
  if (m.resident !== 'ready' || m.can_stop === false || m.stop_blocked_reason) return tr('当前运行状态不允许停止。')
  if (m.active_requests !== 0 && m.can_stop !== true) return tr('尚未确认活跃请求数，请刷新后再试。')
  return ''
}
export const methods = (m) =>
  list(m.capabilities).filter((x) => ['openai.chat', 'openai.embeddings'].includes(x))
export const removable = (m) =>
  m.model.includes(':') &&
  m.resident === 'stopped' &&
  m.preload === 'preloaded' &&
  !(m.active_requests > 0)
export function mergeModels(local, sch) {
  const records = new Map(
    list(local?.models)
      .filter((x) => x?.model)
      .map((x) => [x.model, { ...x }]),
  )
  for (const row of [...list(local?.loaded), ...list(sch?.resident), ...list(sch?.reservations)]) {
    if (!row?.model) continue
    const m = records.get(row.model) || { model: row.model }
    records.set(row.model, {
      ...m,
      resident: row.state ?? m.resident,
      capabilities: row.capabilities ?? m.capabilities,
      devices: row.devices ?? m.devices,
      last_used: row.last_used ?? m.last_used,
      active_requests: row.active_requests ?? m.active_requests,
      can_stop: row.can_stop ?? m.can_stop,
      stop_blocked_reason: row.stop_blocked_reason ?? m.stop_blocked_reason,
      vram_bytes: row.vram_bytes > 0 ? row.vram_bytes : m.vram_bytes,
      output_tokens_per_second: row.output_tokens_per_second ?? m.output_tokens_per_second,
    })
  }
  return [...records.values()]
}
export function usageStats(records) {
  const valid = records.filter((r) => r.ok)
  function sum(field) {
    const a = valid.filter((r) => Number.isFinite(r[field]))
    return a.length ? a.reduce((n, r) => n + r[field], 0) : null
  }
  return { count: records.length, ok: valid.length, input: sum('input'), output: sum('output') }
}
export function storageBytes(areas) {
  const rows = list(areas).filter((a) => !a.rollup && !['stale_models', 'runtime_cache'].includes(a.name))
  return rows.length && rows.every((a) => Number.isFinite(a.bytes))
    ? rows.reduce((n, a) => n + a.bytes, 0)
    : null
}
export const endpoint = (cap) =>
  cap === 'openai.chat' ? '/chat/completions' : cap === 'openai.embeddings' ? '/embeddings' : null

export const loginPath = '/api/v1/auth/login'

export function loginPayload(username, password) {
  const account = username.trim()
  if (!account || account.length > 128 || /[\x00-\x1f\x7f]/.test(account)) throw Error(tr('请填写有效的登录账号。'))
  if (!password) throw Error(tr('请输入登录密码。'))
  return { username: account, password: passwordDigest(password) }
}

export function loginToken(response) {
  const data = response?.data ?? response
  const token = data?.token ?? data?.access_token
  if (response?.success === false || response?.error || data?.success === false) return ''
  return typeof token === 'string' && /^[!-~]{1,8192}$/.test(token) ? token : ''
}

export function validateInventory(data) {
  if (!Array.isArray(data?.models) && !Array.isArray(data?.loaded))
    throw Error(tr('返回的模型清单格式不兼容。'))
  return data
}

// /health is public. Verify access with a lightweight management request and
// reuse the response on the overview. Older devices may only have /models.
export async function verifyAccess(conn, get = call) {
  try {
    const system = await get(conn, '/api/v1/system')
    if (system?.hostname || system?.cpu || system?.os || Array.isArray(system?.gpu))
      return { system }
  } catch (err) {
    if (![404, 405, 501].includes(err.status)) throw err
  }
  return { local: validateInventory(await get(conn, '/api/v1/models')) }
}

export async function call(conn, path, body, signal) {
  if (conn.device && conn.url !== location.origin) throw Error(tr('设备模式只允许连接当前主机'))
  const login = path === loginPath
  const headers = conn.device ? {} : { 'X-Flash-Console': '1', 'X-Flash-Server': conn.url }
  if (conn.token && !login && path !== '/health') headers.Authorization = 'Bearer ' + conn.token
  if (conn.device && ['/v1/chat/completions','/v1/embeddings'].includes(path)) headers['X-Flashcli-App'] = 'FlashCLI Test'
  if (body) headers['Content-Type'] = 'application/json'
  const timeout = AbortSignal.timeout(path === '/api/v1/models' ? 33000 : body && !login ? 185000 : 15000)
  let res, data
  try {
    res = await fetch((conn.device ? '' : '/bridge') + path, {
      headers,
      method: body ? 'POST' : 'GET',
      body: body ? JSON.stringify(body) : undefined,
      signal: signal ? AbortSignal.any([signal, timeout]) : timeout,
      cache: 'no-store',
      redirect: 'error',
      credentials: 'omit',
    })
    data = await res.json().catch(() => null)
  } catch (err) {
    if (timeout.aborted) throw Error(tr('等待响应超时，请核实设备状态再重试。'))
    throw err
  }
  if (login) {
    const token = loginToken(data)
    if (res.ok && token) return { token }
    const message = {
      400: tr('登录参数无效，请检查账号和设备接口版本。'),
      401: tr('账号或密码错误，请重新输入。'),
      403: tr('登录被拒绝，请确认账号权限。'),
      404: tr('设备未提供登录接口，请确认服务版本或选择其他连接方式。'),
      429: tr('登录请求过于频繁，请稍后重试。'),
    }[res.status]
    throw Object.assign(Error(message || (res.ok ? tr('登录未返回有效令牌，请检查账号和服务版本。') : tr('登录失败，请检查设备服务。'))), { status: res.status })
  }
  const authDenied = res.status === 403 && ['invalid_token', 'auth_required'].includes(data?.code || data?.error?.code)
  if ((res.status === 401 || authDenied) && path !== '/health') {
    conn.onUnauthorized?.()
    throw Object.assign(Error(conn.authMode === 'none' ? tr('设备要求鉴权，请使用账号或令牌连接。') :
      tr('登录已失效或令牌无效，请重新连接。')), { status: res.status })
  }
  if (conn.token && data && JSON.stringify(data).includes(conn.token) && conn.token.length >= 8) {
    throw Error(tr('响应中包含访问凭据，已阻止显示。'))
  }
  if (!res.ok) {
    const err = data?.error,
      job = res.headers.get('X-Flashcli-Preload-Job'),
      retry = res.headers.get('Retry-After')
    const hints = {
      401: tr('需要有效的访问令牌，请重新连接。'),
      403: tr('当前凭据无权执行此操作。'),
      404: tr('接口或资源不存在，请检查设备版本。'),
      409: tr('资源繁忙或不满足运行条件。'),
      429: tr('请求过于频繁。'),
    }
    const message = err?.message || data?.message || (typeof err === 'string' ? err : '')
    // Only translate messages generated by our own bridge. Keep upstream errors verbatim.
    const localError = !conn.device && res.headers.get('X-Flash-Console-Error') === '1'
    const reason = job ? tr('模型正在准备，完成后请重新发送。')
      : [hints[res.status], localError ? tr(message) : message].filter(Boolean).join(' ')
    throw Object.assign(
      Error(
        [res.status, reason || tr('请求失败'), retry ? `${tr('建议')} ` + retry + ` ${tr('秒后重试')}` : ''].join(' ').trim(),
      ),
      { status: res.status, job, code: err?.code || data?.code, reason: data?.reason },
    )
  }
  if (!data || typeof data !== 'object') throw Error(tr('响应格式不正确，请核对 FlashServer 地址'))
  return data
}
