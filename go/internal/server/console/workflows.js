import { tr } from './i18n.js'
import { list, rootId, isLive, methods, validId, available } from './model.js'

// Use only declared protocol capabilities. A chat route alone cannot prove vision or tool support.
export const scenes = [
  ['', '全部场景', ''],
  ['chat', '聊天与写作', 'openai.chat'],
  ['code', '编程辅助', 'openai.chat'],
  ['image', '图片生成', 'openai.images.generations'],
  ['edit', '图片编辑', 'openai.images.edits'],
  ['video', '视频生成', 'openai.videos'],
  ['asr', '会议转写', 'openai.audio.transcriptions'],
  ['tts', '文字配音', 'openai.audio.speech'],
  ['music', '音乐创作', 'openai.music'],
  ['embed', '知识库向量检索', 'openai.embeddings'],
]
export function sceneMatch(m, scene) {
  if (!scene) return true
  const cap = scenes.find(([key]) => key === scene)?.[2]
  return (
    !!cap &&
    list(m.capabilities).includes(cap) &&
    (scene !== 'code' || /coder|codellama|codegen|starcode|devstral|[-_/]code\b/i.test(m.id))
  )
}

export function groupModels(models, { filter = '', libraryStatus, libraryCap, librarySort }) {
  const groups = new Map()
  for (const m of models) {
    if (!m.model.toLowerCase().includes(filter.trim().toLowerCase())) continue
    if (libraryStatus === 'live' && !isLive(m)) continue
    if (libraryStatus === 'idle' && m.resident !== 'stopped') continue
    if (libraryStatus === 'ready' && m.preload !== 'preloaded') continue
    if (libraryStatus === 'pending' && m.preload !== 'preloading') continue
    if (libraryCap === 'other' ? methods(m).length : libraryCap && !methods(m).includes(libraryCap)) continue
    const key = rootId(m.model)
    if (!groups.has(key)) groups.set(key, [])
    groups.get(key).push(m)
  }
  const score = (m) => {
    if (librarySort === 'name') return 0
    if (librarySort === 'recent') return Date.parse(m.last_used) || -1
    if (librarySort === 'size') return m.weights_bytes ?? -1
    return Number(isLive(m))
  }
  for (const rows of groups.values())
    rows.sort((a, b) => score(b) - score(a) || b.model.localeCompare(a.model, 'en', { numeric: true }))
  return [...groups].sort(
    ([a, first], [b, second]) =>
      score(second[0]) - score(first[0]) || a.localeCompare(b, 'en', { numeric: true }),
  )
}

export function todayMetrics(raw) {
  if (!raw) return {}
  const prefix = Number.isSafeInteger(raw.today_requests) ? 'today_' : ''
  const get = (k) => {
    const v = raw[prefix + k]
    return Number.isFinite(v) && v >= 0 ? v : null
  }
  const count = get('requests'),
    ok = get('success_requests')
  if (count == null) return {}
  return {
    count,
    tokens: get('total_tokens'),
    first: count ? get('avg_ttft_ms') : null,
    rate: count && ok != null && ok <= count ? (100 * ok) / count : null,
  }
}

export function recentApps(data) {
  if (!Array.isArray(data?.requests)) return []
  const seen = new Set()
  return data.requests
    .filter((r) => {
      if (!r || typeof r.app !== 'string' || seen.has(r.app)) return false
      seen.add(r.app)
      return true
    })
    .slice(0, 4)
    .map(({ app, model, time, status, outcome, success }) => ({ app, model, time, status, outcome, success }))
}

// Keep full pairs and cap the wire payload. Never silently cut a user or assistant message.
export function chatContext(turns, text) {
  const messages = [{ role: 'user', content: text }]
  let length = text.length
  for (const turn of turns.slice(-6).reverse()) {
    length += turn.input.length + turn.answer.length
    if (length > 24576 || turn.answer.length > 8192) break
    messages.unshift({ role: 'user', content: turn.input }, { role: 'assistant', content: turn.answer })
  }
  return messages
}
export function downloadAdvice(err) {
  const value = [err?.code, err?.message, err?.status, typeof err === 'string' ? err : ''].join(' ')
  if (/catalog_unavailable|目录.*(失败|不可用)/i.test(value))
    return tr('设备未能取得适配目录。请检查主机到 FlashHub 的连接，更新目录后重试。')
  if (/ENOSPC|no space|disk.full|insufficient.disk|空间不足|磁盘已满/i.test(value))
    return tr('存储空间不足。请在系统管理检查模型所在磁盘，清理后再下载。')
  if (/no_compatible_runtime|incompatible|不兼容|无适配/i.test(value))
    return tr('缺少适配的运行环境。请在模型广场选择与当前设备匹配的版本。')
  if (/checksum|digest|hash mismatch|校验/i.test(value))
    return tr('文件校验未通过。请核对来源和版本，重新下载后再使用。')
  if (/401|403|unauthorized|forbidden|权限/i.test(value)) return tr('访问被拒绝。请核对设备权限和模型仓库授权。')
  if (/404|not.found|不存在/i.test(value))
    return tr('找不到指定资源。请刷新本地模型和任务，核对完整版本后再决定是否重新提交。')
  if (/429|409|busy|resource_exhausted|资源繁忙/i.test(value))
    return tr('设备或仓库繁忙。请检查调度队列和已有任务，稍后再试。')
  if (/timeout|timed out|network|超时|网络|502|503|504|连接/i.test(value))
    return tr('连接异常或上游服务不可用。先核实设备任务和网络，避免重复提交。')
  return tr('请核对设备状态、模型版本和任务阶段。确认没有进行中的任务后再重试。')
}

export const checks = [
  ['服务健康', '/health', (d) => d.status === 'ok'],
  ['模型清单', '/api/v1/models', (d) => Array.isArray(d.models) || Array.isArray(d.loaded)],
  ['系统信息', '/api/v1/system', (d) => !!(d.cpu || d.hostname || d.os)],
  ['负载历史', '/api/v1/system/history?seconds=300', (d) => Array.isArray(d.samples)],
  ['调度器', '/api/v1/scheduler', (d) => !!(d.slots || d.resident || d.queue)],
  ['存储', '/api/v1/storage', (d) => Array.isArray(d.areas)],
  ['推理网关清单', '/v1/models', (d) => Array.isArray(d.data)],
  ['适配目录', '/api/v1/catalog?page=1&page_size=100', (d) => Array.isArray(d.repos)],
  ['今日用量', '/api/v1/metrics/summary?range=today', (d) => todayMetrics(d).count != null],
  ['请求记录', '/api/v1/requests?limit=1', (d) => Array.isArray(d.requests)],
]
export async function diagnose(path, valid, get) {
  const begin = performance.now()
  let reason,
    prefix = '',
    ok = false
  try {
    ok = !!valid(await get(path))
    reason = ok ? '可用' : '响应格式不兼容'
  } catch (e) {
    reason = [401, 403].includes(e.status)
      ? '请核对访问权限'
      : [404, 405, 501].includes(e.status)
        ? '接口未提供或版本不兼容'
        : e.status === 429
          ? '请求频繁，稍后重试'
          : /超时|timeout/i.test(e.message) || e.status === 504
            ? '响应超时，请检查负载和网络'
            : path.includes('/catalog')
              ? '请检查主机到模型目录的连接'
              : '请检查网络和服务状态'
    prefix = Number.isInteger(e.status) ? 'HTTP ' + e.status + ' · ' : ''
  }
  return { ok, get state() { return prefix + tr(reason) }, ms: Math.round(performance.now() - begin) }
}

// Only versionless requests may resolve to a cached version. Never match a different explicit version.
export function localVersion(models, id) {
  const exact = models.find((m) => m.model === id)
  if (id.includes(':')) return exact
  const candidates = models.filter((m) => rootId(m.model) === id)
  const ready = candidates.filter(available)
  if (ready.length) return ready.sort((a, b) => b.model.localeCompare(a.model, 'en', { numeric: true }))[0]
  return candidates.find((m) => m.preload === 'preloading') || exact || (candidates.length === 1 ? candidates[0] : undefined)
}

export const validJob = (id) => typeof id === 'string' && /^[a-zA-Z0-9_-]{1,160}$/.test(id)
export function mergeDownloads(jobs, page) {
  if (!Array.isArray(page?.jobs) || !Number.isSafeInteger(page.total) || page.total < 0)
    throw Error(tr('设备任务列表格式不兼容'))
  let finished = false
  for (const j of page.jobs) {
    if (j?.type !== 'preload' || !validJob(j.id) || !validId(j.model) ||
      !['running', 'done', 'failed', 'canceled'].includes(j.state)) continue
    const old = jobs.get(j.id)
    // An earlier list response can arrive after a cancel or a completed detail query.
    if (old && ['done', 'failed', 'canceled'].includes(old.state) && j.state !== old.state) continue
    if (Date.parse(old?.updated_at) > Date.parse(j.updated_at)) continue
    if (old?.state === 'running' && j.state !== 'running') finished = true
    jobs.set(j.id, { ...j, events: j.events ?? old?.events })
  }
  return finished
}

export function transferProgress(j) {
  const known = (n) => Number.isFinite(n) && n >= 0
  const total = known(j.total_bytes) && j.total_bytes > 0 ? j.total_bytes : null
  const bytes = known(j.completed_bytes) ? j.completed_bytes : null
  const percent = !total ? null : known(j.percent) && j.percent <= 100 ? j.percent
    : bytes !== null && bytes <= total ? (bytes / total) * 100 : null
  return { total, bytes, percent, speed: j.state === 'running' && known(j.speed_bps) ? j.speed_bps : null }
}
