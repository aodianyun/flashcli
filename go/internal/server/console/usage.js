import { tr, locale } from './i18n.js'
import { appName, sourceMark } from './apps.js'
import { modelMark } from './icons.js'

const periods = [
  ['today', '今日'],
  ['1h', '近 1 小时'],
  ['6h', '近 6 小时'],
  ['24h', '近 24 小时'],
  ['7d', '近 7 天'],
  ['30d', '近 30 天'],
  ['all', '全部历史'],
  ['custom', '自定义时间'],
]
const categoryNames = new Map(
  Object.entries({
    qa: '问答',
    coding: '编程',
    asr: '语音识别',
    tts: '语音合成',
    translation: '翻译',
    embedding: '向量',
    image: '图像',
    video: '视频',
    audio: '音频',
    music: '音乐',
    ocr: '文字识别',
    moderation: '审核',
    realtime: '实时',
    other: '其他',
  }),
)
const categoryName = (x) => tr(categoryNames.get(x)) || x || tr('未分类')
const finite = Number.isFinite
const callUnit = (n) => locale === 'en' && n === 1 ? 'call' : tr('次')
const isCount = (n) => finite(n) && n >= 0
const renderNumber = (n) => (isCount(n) ? n.toLocaleString(locale, { maximumFractionDigits: 2 }) : '—')
const latency = (v) => (!isCount(v) ? '—' : v > 0 && v < 0.01 ? '<0.01 ms' : renderNumber(v) + ' ms')
const dateInput = (date) => new Date(+date - date.getTimezoneOffset() * 60000).toISOString().slice(0, 16)
const localTime = (time) =>
  Number.isFinite(Date.parse(time))
    ? dateInput(new Date(time)).replace('T', ' ') + ':' + String(new Date(time).getSeconds()).padStart(2, '0')
    : '—'

function usageErrorKey(e) {
  if ([404, 405, 501].includes(e.status)) return '当前设备未提供此接口，可查看「本次测试」。'
  if ([401, 403].includes(e.status)) return '无权查看，请核对设备访问权限。'
  if (e.status === 400) return '设备未接受查询条件，请检查筛选项或缩短时间范围。'
  if (e.status === 429) return '查询过于频繁，请稍后重试。'
  if (e.status === 504 || /超时|timed out/i.test(e.message)) return '读取超时，请稍后重试。'
  return '未能读取数据，请检查连接或设备版本后重试。'
}
export function usageError(e) {
  return tr(usageErrorKey(e))
}

const outcomeLabels = new Map([
  ['success', '成功'],
  ['rejected', '提交失败'],
  ['no_response', '未回传'],
  ['failed', '执行失败'],
])
export function outcomeLabel(row) {
  return tr(outcomeLabels.get(row.outcome)) ?? ({ true: tr('成功'), false: tr('失败') }[requestSuccess(row)] || tr('状态未知'))
}
// Older servers only expose a boolean or a status code. Do not infer a failure stage.
export function requestSuccess(row) {
  if (outcomeLabels.has(row.outcome)) return row.outcome === 'success'
  if (typeof row.success === 'boolean') return row.success
  if (Number.isInteger(row.status)) return row.status >= 200 && row.status < 300
  return null
}

// For non-streaming calls TTFT may be the time the complete answer arrived.
// Compare all requests on the same basis, including queueing and model startup.
export function endToEndRate(row) {
  if (requestSuccess(row) !== true || !isCount(row.output_tokens) || !row.output_tokens ||
      !isCount(row.duration_ms) || !row.duration_ms) return null
  return (row.output_tokens * 1000) / row.duration_ms
}

export function outputRates(data) {
  if (!Array.isArray(data?.requests) || !Number.isSafeInteger(data.total) ||
      data.total < data.requests.length) return null
  let tokens = 0, ms = 0, count = 0, latest = null
  for (const row of data.requests) {
    const rate = endToEndRate(row)
    if (rate === null) continue
    latest ??= rate
    tokens += row.output_tokens
    ms += row.duration_ms
    count++
  }
  return { average: ms ? (tokens * 1000) / ms : null, latest, count,
    sampled: data.total > data.requests.length, scanned: data.requests.length }
}

export function outcomeRows(data) {
  const total = data.total_requests
  const rows = new Map()
  if (!Number.isSafeInteger(total) || total < 0 || !Array.isArray(data.outcomes))
    throw Error('Invalid outcome summary')
  let count = 0
  for (const row of data.outcomes) {
    if (!outcomeLabels.has(row.outcome) || rows.has(row.outcome) ||
        !Number.isSafeInteger(row.requests) || row.requests < 0) throw Error('Invalid outcome')
    count += row.requests
    rows.set(row.outcome, row)
  }
  if (total !== count) throw Error('Incomplete outcome summary')
  return Array.from(outcomeLabels, ([key, label]) => {
    const row = rows.get(key)
    const requests = row?.requests ?? 0
    return { key, label, requests, share: total ? 100 * requests / total : null,
      duration: requests ? row.avg_duration_ms : null }
  })
}

// Daily-only servers report lifetime total_tokens even for a range query.
// Keep interval totals tied to the actual buckets, never a page of records.
export function windowTotals(raw, range, series) {
  const result = { from: series.from, to: series.to, totalsOnly: true }
  for (const field of ['requests', 'input_tokens', 'output_tokens', 'total_tokens']) {
    if (series.points.every((p) => isCount(p[field])))
      result[field] = series.points.reduce((n, p) => n + p[field], 0)
  }
  if (
    range === 'today' &&
    raw.today_requests === result.requests &&
    raw.today_total_tokens === result.total_tokens
  ) {
    for (const [key, value] of Object.entries(raw)) {
      if (key.startsWith('today_') && isCount(value)) result[key.slice(6)] = value
    }
    result.daily = true
    result.totalsOnly = false
  }
  return result
}

// Never expose upstream free-form errors, which can contain text or credentials.
export function requestReason(row) {
  if (row.outcome === 'rejected') return tr('请求提交失败，尚未送达模型')
  if (row.outcome === 'no_response') return tr('请求已提交，但没有收到模型服务的响应')
  if (!row.error && requestSuccess(row) !== false) return ''
  return (
    {
      400: tr('请求参数或格式不符合要求'),
      401: tr('身份验证失败'),
      403: tr('访问被拒绝'),
      404: tr('请求的资源不存在'),
      409: tr('请求与设备当前状态冲突'),
      429: tr('请求过于频繁'),
      500: tr('设备内部错误'),
      502: tr('上游服务异常'),
      503: tr('服务暂不可用'),
      504: tr('上游服务响应超时'),
    }[Number(row.status)] || tr('请求未完成，请在设备端核查')
  )
}
export function usagePath(kind, window, extra = {}) {
  const query = new URLSearchParams(window)
  for (const [key, value] of Object.entries(extra)) if (value !== '' && value != null) query.set(key, value)
  return '/api/v1/' + (kind === 'requests' ? kind : 'metrics/' + kind) + '?' + query
}

export function usageWindow(summary) {
  if (
    ![summary.from, summary.to].every((t) => typeof t === 'string' && finite(Date.parse(t))) ||
    Date.parse(summary.from) > Date.parse(summary.to) ||
    !isCount(summary.requests)
  )
    throw Error('Invalid usage window')
  return { from: summary.from, to: summary.to }
}

export function recordModel(id, capabilities, esc) {
  if (!id) return '—'
  return `<span class="u-model">${modelMark(id, capabilities)}<span>${esc(id)}</span></span>`
}

export function mountUsage(root, { get, localModels, tests, fromTest, esc, num, ic, kv, popup, dialog }) {
  root.innerHTML = '<section id="usage"></section>'
  const el = root.querySelector('#usage')
  const find = (sel) => el.querySelector(sel)
  const source = (app) =>
    `<span class="u-source">${sourceMark(ic, app)}<span>${esc(appName(app))}</span></span>`
  let tab = fromTest ? 'session' : 'overview',
    range = 'today',
    custom = null,
    editing = false
  let snapshot = null,
    records = null,
    errors = {},
    busy = false,
    listing = false
  let controller,
    listController,
    offset = 0,
    limit = 10,
    filters = {},
    mode = 'requests',
    distribution = 'requests'
  // Keep the full versioned ID for filtering, including models no longer on this device.
  let modelOptions = new Map()
  const modelChoices = () =>
    [...modelOptions.keys()].map((id) => `<option value="${esc(id)}"></option>`).join('')
  const modelLabel = (id) => recordModel(id, modelOptions.get(id), esc)
  const select = (options, value) =>
    options
      .map(([v, n]) => `<option value="${esc(v)}" ${v === value ? 'selected' : ''}>${esc(n)}</option>`)
      .join('')
  const button = (action, label, value = '', cls = 'link', disabled = false) =>
    `<button type="button" class="${cls}" data-use="${action}" data-value="${esc(value)}" ${disabled ? 'disabled' : ''}>${label}</button>`
  const toggle = (action, items, current) =>
    `<div class="seg">${items.map(([v, label]) => `<button type="button" data-use="${action}" data-value="${v}" aria-pressed="${v === current}" class="${v === current ? 'on' : ''}">${label}</button>`).join('')}</div>`
  const notice = (msg, retry = '') =>
    `<div class="hint u-notice" role="status">${ic('Info', 16)}<span>${esc(msg)}</span>${retry ? button(retry, tr('重新加载')) : ''}</div>`
  function timeLabel() {
    const bounds = snapshot?.window || (range === 'custom' ? custom : null)
    if (!bounds) return ''
    const span = range === 'custom' ? localTime(bounds.from).slice(0, 16) + ` ${tr('至')} ` : `${tr('截至')} `
    return (
      `<small class="u-cutoff">${esc(span + localTime(bounds.to))}${tr('（本地）')}</small>` +
      (range === 'custom' && !editing ? button('edit', tr('修改时间')) : '')
    )
  }
  function top() {
    const tabs = toggle(
      'tab',
      [
        ['overview', tr('设备用量')],
        ['records', tr('请求记录')],
        ['session', tr('本次测试')],
      ],
      tab,
    )
    const controls =
      tab === 'session'
        ? ''
        : `<div class="act">${timeLabel()}<div class="u-range-picker"><select aria-label="${tr('统计时间范围')}" id="u-range">${select(periods.map(([k, v]) => [k, tr(v)]), editing ? 'custom' : range)}</select>${ic('ChevronDown', 15)}</div></div>`
    return `<div class="between u-top">${tabs}${controls}</div>${editing && tab !== 'session' ? customForm() : ''}`
  }
  function customForm() {
    const end = new Date()
    return `<form id="u-period" class="act"><label>${tr('开始时间')}<input type="datetime-local" name="start" required value="${dateInput(custom ? new Date(custom.from) : new Date(+end - 86400000))}"></label>
  <label>${tr('结束时间')}<input type="datetime-local" name="end" required value="${dateInput(custom ? new Date(custom.to) : end)}"></label>
  <button class="primary">${tr('应用时间')}</button>${button('cancel', tr('取消'), '', 'btn')}<span class="error" role="alert"></span></form>`
  }
  function card(title, value, unit, sub, icon) {
    return `<article class="metric"><div class="flex">${ic(icon, 18)}${title}</div><div><strong>${value}</strong> ${value === '—' ? '' : unit}</div><small>${sub}</small></article>`
  }
  function metrics(s) {
    const n = s.requests,
      good = s.success_requests,
      bad = s.error_requests
    const speed = (v) => {
      if (!isCount(v)) return '—'
      return v > 0 && v < 1 ? v.toLocaleString(locale, { maximumSignificantDigits: 3 }) : renderNumber(v)
    }
    const latest = s.daily || isCount(s.latest_ttft_ms) || isCount(s.latest_output_tokens_per_second)
    const label = latest ? `${tr('最近一次')}　` : 'P95　'
    const time = latest ? s.latest_ttft_ms : s.p95_ttft_ms
    const rates = snapshot.rates
    const last = speed(rates?.latest)
    const unavailable = tr('设备仅提供今日性能汇总')
    const pct = n && isCount(good) ? num((good / n) * 100) + '%' : '—'
    return `<div class="stats">
   ${card(tr('请求总数'), num(n), callUnit(n), `<span>${tr('成功')} ${num(good)}</span>　<span>${tr('未成功')} ${num(bad)}</span>　<span>${tr('成功率')} ${pct}</span>`, 'Activity')}
   ${card(tr('总 Token'), num(s.total_tokens), '', `<span>${tr('输入')} ${num(s.input_tokens)}</span>　<span>${tr('输出')} ${num(s.output_tokens)}</span>`, 'Layers')}
   ${card(tr('平均首 Token 耗时'), n ? renderNumber(s.avg_ttft_ms) : '—', 'ms', s.totalsOnly ? unavailable : label + (n ? latency(time) : '—'), 'Clock3')}
   ${card(tr('端到端平均输出速度'), speed(rates?.average), 'Token/s',
     rates?.count ? `${tr('最近一次')}　` + last + ' Token/s' : rates ? tr('暂无有效输出样本') : tr('请求明细不可用'), 'Gauge')}
   </div>`
  }
  function outcomes() {
    const data = snapshot.outcomes
    if (!data) return notice(tr('执行结果分布暂不可用。') + tr(errors.outcomes), 'refresh')
    const duration = (ms) => isCount(ms) && ms >= 1000 ? renderNumber(ms / 1000) + ` ${tr('秒')}` : latency(ms)
    const summary = data.total_requests
      ? `${tr('平均耗时')} ` + duration(data.avg_duration_ms)
      : tr('该时段暂无请求')
    return `<article class="u-outcomes">
      <div class="between"><h2>${tr('请求执行结果')}</h2><small>${summary}</small></div>
      <div class="u-outcome-bar" aria-hidden="true">${data.rows.map((r) =>
        `<i data-outcome="${r.key}" style="width:${r.share ?? 0}%"></i>`).join('')}</div>
      <div class="u-outcome-list">${data.rows.map((r) =>
        `<div data-outcome="${r.key}"><span>${tr(r.label)}</span>
        <div><strong>${num(r.requests)}</strong> ${callUnit(r.requests)}　<small>${r.share == null ? '—' : num(r.share) + '%'}</small></div>
        <small>${tr('平均耗时')} ${duration(r.duration)}</small></div>`).join('')}</div>
    </article>`
  }
  function overview() {
    const s = snapshot.summary
    const caution = []
    if (s?.success_requests > 0 && s.total_tokens === 0)
      caution.push(tr('有成功请求，但设备上报的 Token 总量为 0，计量情况待核实。'))
    if (s?.error_requests > 0 && !s.totalsOnly) caution.push(tr('设备延迟统计可能包含失败请求。'))
    const rates = snapshot.rates
    if (rates?.count) {
      const scope = rates.sampled ? `${tr('最近')} ` + rates.scanned + ` ${tr('次成功请求中')}` : tr('所选时段内')
      caution.push(locale === 'en'
        ? `${scope} · ${rates.count} valid calls. Total output tokens divided by total request time, including queueing and loading. Non-streaming first-token latency can approach the full request time.`
        : `${tr('按')}${scope} ${rates.count} ${tr('次有效请求的总输出 Token ÷ 请求耗时之和计算，包含排队与加载。非流式请求的首 Token 耗时可能接近总耗时。')}`)
    }
    if (!s && !snapshot.timeseries && !snapshot.apps && !snapshot.categories && !snapshot.outcomes)
      return notice(tr(errors.summary), 'refresh')
    return `${s ? metrics(s) : notice(tr(errors.summary), 'refresh')}
  ${caution.length ? notice(caution.join(locale === 'en' ? ' ' : '')) : ''}
  ${outcomes()}
  <article class="u-trend"><div class="between"><h2>${tr('使用趋势')} <small>${{ minute: tr('每分钟'), hour: tr('每小时'), day: tr('每天') }[snapshot.timeseries?.interval] || ''}</small></h2>
  ${toggle(
    'mode',
    [
      ['requests', tr('请求次数')],
      ['tokens', 'Token'],
    ],
    mode,
  )}</div>
  ${trendPlot()}</article>
  <div class="between u-head"><h2>${tr('用量分布')}</h2>${toggle(
    'dist',
    [
      ['requests', tr('按请求')],
      ['tokens', tr('按 Token')],
    ],
    distribution,
  )}</div>
  <div class="cols">${group('apps', tr('来源应用'), 'app', appName)}${group('categories', tr('请求类别'), 'category', categoryName)}</div>
  <div class="between u-bottom"><small>${tr('设备统计已完成的推理请求。本次测试可能已计入，无需相加。')}</small>${button('tab', `${tr('查看请求记录')} ` + ic('ChevronRight', 15), 'records')}</div>`
  }
  function group(key, title, field, label) {
    const data = snapshot[key],
      rows = data?.[key]
    const tokens = distribution === 'tokens',
      total = tokens ? data?.total_tokens : data?.total_requests
    let body
    if (errors[key]) body = notice(tr(errors[key]), 'refresh')
    else if (!rows?.length || !total)
      body = notice(tokens && data.total_requests ? tr('暂无可计算占比的 Token。') : tr('该时段暂无分布数据。'))
    else
      body = rows
        .slice()
        .sort((a, b) => (tokens ? b.total_tokens - a.total_tokens : b.requests - a.requests))
        .map((row) => {
          const value = tokens ? row.total_tokens : row.requests
          const share = tokens ? row.token_share : row.request_share
          const width = isCount(share) ? Math.min(100, share * 100) : null
          return `<button type="button" class="u-group" data-use="${field}" data-value="${esc(row[field])}" title="${tr('查看对应的请求记录')}" ${row[field] ? '' : 'disabled'}>
   ${field === 'app' ? sourceMark(ic, row.app) : ''}
   <span class="between"><b>${esc(label(row[field]))}</b><span>${num(value)} ${tokens ? 'Token' : callUnit(value)} <small>${width === null ? '—' : num(width) + '%'}</small>${ic('ChevronRight', 14)}</span></span>
   ${width === null ? '' : `<span class="bar"><i style="width:${width}%"></i></span>`}</button>`
        })
        .join('')
    return `<article><div class="between"><h3>${title}</h3><small>${data ? `${tr('合计')} ` + num(total) + ' ' + (tokens ? 'Token' : callUnit(total)) : ''}</small></div><div class="u-groups">${body}</div></article>`
  }
  function trendPlot() {
    const series = snapshot.timeseries
    if (!series) return notice(tr(errors.timeseries), 'refresh')
    const pts = series.points,
      count = pts.length
    if (!count || !pts.some((p) => p.requests > 0)) return `<div class="empty">${tr('该时段没有请求')}</div>`
    const tokens = mode === 'tokens'
    const keys = tokens ? ['input_tokens', 'output_tokens'] : ['requests']
    const value = (p, k) => (isCount(p[k]) ? p[k] : 0)
    const max = Math.max(...pts.map((p) => keys.reduce((v, k) => v + value(p, k), 0)))
    if (!max) return `<div class="empty">${tr('没有非零的输入或输出 Token 数据')}</div>`
    const ceiling = Math.ceil(max / 3) * 3,
      step = 1000 / count,
      w = Math.min(50, step * 0.62)
    const bars = pts
      .map((p, i) => {
        let y = 144
        return keys
          .map((k, j) => {
            const height = (value(p, k) / ceiling) * 144
            y -= height
            return height
              ? `<rect x="${step * (i + 0.5) - w / 2}" y="${y}" width="${w}" height="${height}" rx="${Math.min(w / 5, height / 4, 4)}" fill="${j ? 'var(--o)' : 'var(--chart-blue)'}"/>`
              : ''
          })
          .join('')
      })
      .join('')
    const labels = Array.from({ length: Math.min(count, 5) }, (_, i) => {
      const index = count === 1 ? 0 : Math.round(((count - 1) * i) / (Math.min(count, 5) - 1))
      const stamp = String(pts[index].time)
      const text = series.interval === 'day' ? stamp.slice(5, 10) : stamp.slice(11, 16)
      return `<span style="left:${((index + 0.5) / count) * 100}%">${esc(text)}</span>`
    }).join('')
    return `<div class="u-plot"><div class="u-axis">${[3, 2, 1, 0].map((i) => `<span>${num((i * ceiling) / 3)}</span>`).join('')}</div>
  <div class="u-bars" tabindex="0" role="slider" aria-label="${tr('时间点，使用左右方向键查看')}" aria-valuemin="0" aria-valuemax="${count - 1}" aria-valuenow="0">
  <svg viewBox="0 0 1000 144" preserveAspectRatio="none" aria-hidden="true">${bars}</svg>
  <div class="u-axis-x">${labels}</div><div class="u-tip" hidden></div></div></div>
  <div class="u-legend"><span>${tokens ? tr('输入 Token') : tr('请求次数')}</span>${tokens ? `<span>${tr('输出 Token')}</span>` : ''}<small>${tr('设备时间')}</small></div>`
  }
  function pointTip(plot, index) {
    const points = snapshot.timeseries.points
    const i = Math.max(0, Math.min(index, points.length - 1)),
      p = points[i]
    const text =
      String(p.time).replace('T', ' ').slice(0, 16) +
      '　' +
      (mode === 'requests'
        ? num(p.requests) + ' ' + callUnit(p.requests)
        : `${tr('输入')} ` + num(p.input_tokens) + ` ${tr('/ 输出')} ` + num(p.output_tokens))
    const tip = plot.querySelector('.u-tip')
    plot.setAttribute('aria-valuenow', i)
    plot.setAttribute('aria-valuetext', text)
    tip.hidden = false
    tip.textContent = text
    tip.style.left =
      Math.max(
        0,
        Math.min(
          plot.clientWidth - tip.offsetWidth,
          (plot.clientWidth * (i + 0.5)) / points.length - tip.offsetWidth / 2,
        ),
      ) + 'px'
  }
  const filterSelect = (key, label, values) =>
    `<select name="${key}" aria-label="${label}">${select([['', label], ...values], filters[key] || '')}</select>`
  function recordView() {
    const choices = (key, field, label) =>
      [...new Set([...(snapshot[key]?.[key] || []).map((row) => row[field]), filters[field]])]
        .filter(Boolean)
        .map((v) => [v, label(v)])
    const status = [
      ['success', tr('成功')],
      ['error', tr('全部未成功')],
      ['200', 'HTTP 200'],
      ['400', 'HTTP 400'],
      ['401', 'HTTP 401'],
      ['403', 'HTTP 403'],
      ['404', 'HTTP 404'],
      ['429', 'HTTP 429'],
      ['500', 'HTTP 500'],
      ['503', 'HTTP 503'],
    ]
    return `<article class="u-records">
   <div class="between"><h2>${tr('请求记录')}</h2><small>${tr('仅筛选下方记录，翻页时截止时间固定')}</small></div>
   <form id="u-filters" class="act">
   <div class="u-app-filter"><span>${filters.app ? sourceMark(ic, filters.app) : ''}</span>${filterSelect('app', tr('全部应用'), choices('apps', 'app', appName))}${ic('ChevronDown', 14)}</div>
   <input type="search" name="model" list="u-models" aria-label="${tr('模型 ID')}" placeholder="${tr('输入或选择完整模型 ID')}" maxlength="400" value="${esc(filters.model || '')}">
   <datalist id="u-models">${modelChoices()}</datalist>
   ${filterSelect('category', tr('全部类别'), choices('categories', 'category', categoryName))}
   ${filterSelect('status', tr('全部状态'), status)}
   <button class="primary">${ic('Search', 15)}${tr('筛选')}</button>${button('reset', tr('重置'))}</form>
   <div id="u-results" aria-live="polite">${results()}</div>
  </article>`
  }
  function results() {
    if (listing) return notice(tr('正在读取请求记录…'))
    if (errors.requests) return notice(tr(errors.requests), 'retry')
    if (!records) return ''
    const rows = records.requests,
      total = records.total
    const table = rows.length
      ? `<div class="u-scroll"><table><thead><tr>
    ${[tr('时间（本地）'), tr('来源应用'), tr('模型'), tr('类别'), tr('状态'), 'Token', tr('耗时'), ''].map((h) => `<th>${h}</th>`).join('')}
  </tr></thead><tbody>${rows
    .map(
      (r, i) => `<tr>
    <td>${esc(localTime(r.time).slice(5))}</td><td>${source(r.app)}</td><td>${modelLabel(r.model)}</td>
    <td>${esc(categoryName(r.category))}</td><td><span data-outcome="${esc(r.outcome)}" class="tag ${r.success == null ? '' : r.success ? 'ok' : 'bad'}">${outcomeLabel(r)} ${esc(r.status ?? '—')}</span></td>
    <td>${num(r.total_tokens)}</td><td><span class="duration-label">${tr('耗时')} </span>${latency(r.duration_ms)}</td><td>${button('detail', tr('详情'), i)}</td></tr>`,
    )
    .join('')}</tbody></table></div>`
      : `<div class="empty">${tr('没有匹配的请求记录')}</div>`
    return (
      table +
      `<div class="between panel"><small>${tr('共')} ${num(total)} ${tr('条')}${total ? `　${tr('第')} ` + (1 + offset / limit) + ' / ' + Math.ceil(total / limit) + ` ${tr('页')}` : ''}</small>
  <div class="act"><select aria-label="${tr('每页条数')}" id="u-limit">${select(
    [5, 10, 20, 50].map((n) => [n, `${tr('每页')} ` + n + ` ${tr('条')}`]),
    limit,
  )}</select>
  ${button('page', tr('上一页'), -1, 'btn', !offset)}${button('page', tr('下一页'), 1, 'btn', offset + limit >= total)}</div></div>`
    )
  }
  function details(r) {
    if (!r) return
    const error = requestReason(r)
    const fields = [
      [tr('类别'), categoryName(r.category)],
      [tr('请求接口'), [r.method, String(r.endpoint || '').split(/[?#]/)[0]].join(' ')],
      [tr('状态'), outcomeLabel(r) + ' · HTTP ' + (r.status ?? '—')],
      [tr('流式请求'), r.stream === true ? tr('是') : r.stream === false ? tr('否') : '—'],
      [tr('总耗时'), latency(r.duration_ms)],
      [tr('首 Token 耗时（设备上报）'), latency(r.ttft_ms)],
      [tr('输入 / 输出 / 总 Token'), [r.input_tokens, r.output_tokens, r.total_tokens].map(num).join(' / ')],
      [
        tr('端到端输出速度'),
        endToEndRate(r) === null ? '—' : renderNumber(endToEndRate(r)) + ' Token/s',
      ],
      [tr('记录 ID'), r.id],
      [tr('请求 ID'), r.request_id || '—'],
    ]
    popup(
      tr('请求详情'),
      `${error ? `<div class="error">${tr('状态说明：')}${esc(error)}${tr('。原始错误已隐藏。')}</div>` : ''}<div class="u-detail">
      ${kv(tr('请求时间'), localTime(r.time))}
      <div class="kv"><span>${tr('来源应用')}</span>${source(r.app)}</div>
      <div class="kv"><span>${tr('模型')}</span>${modelLabel(r.model)}</div>
      ${fields.map(([k, v]) => kv(k, v)).join('')}</div>`,
    )
    dialog.scrollTop = 0
    dialog.addEventListener('close', clearDetails, { once: true })
  }
  function clearDetails() {
    if (dialog.querySelector('.u-detail')) dialog.replaceChildren()
  }
  function draw() {
    const body =
      tab === 'session'
        ? tests()
        : !snapshot
          ? notice(tr('正在读取设备用量…'))
          : tab === 'records'
            ? recordView()
            : overview()
    el.innerHTML =
      top() + (busy && snapshot && tab !== 'session' ? `<small role="status">${tr('正在更新…')}</small>` : '') + body
  }
  async function refresh(auto = false) {
    if (tab === 'session') {
      draw()
      return
    }
    controller?.abort()
    listController?.abort()
    controller = new AbortController()
    const { signal } = controller
    busy = true
    listing = false
    offset = 0
    if (!auto) {
      snapshot = null
      records = null
      draw()
    }
    const base = range === 'custom' ? custom : { range }
    const next = {},
      failed = {}
    try {
      let summary = await get(usagePath('summary', base), signal)
      if (isCount(summary.today_requests) && !isCount(summary.requests)) {
        const series = await get(usagePath('timeseries', base, { interval: 'auto' }), signal)
        summary = windowTotals(summary, range, series)
        next.timeseries = series
      }
      next.window = usageWindow(summary)
      next.summary = summary
    } catch (err) {
      failed.summary = usageErrorKey(err)
    }
    if (signal.aborted) return
    // Freeze the device's time bounds for every chart and all pages.
    const window = next.window || base
    await Promise.all(
      ['timeseries', 'apps', 'categories', 'outcomes', 'rates'].map(async (kind) => {
        if (next[kind]) return
        try {
          if (kind === 'rates') {
            if (!next.summary) return
            const page = next.summary.requests === 0 ? { requests: [], total: 0 }
              : await get(usagePath('requests', window, { status: 'success', limit: 500 }), signal)
            next.rates = outputRates(page)
            return
          }
          const data = await get(
            usagePath(kind, window, kind === 'timeseries' ? { interval: 'auto' } : {}),
            signal,
          )
          const items = data[kind === 'timeseries' ? 'points' : kind]
          if (!Array.isArray(items) || items.some((x) => !x || typeof x !== 'object'))
            throw Error('Invalid rows')
          if (kind === 'outcomes') {
            data.rows = outcomeRows(data)
            if (next.summary && data.total_requests !== next.summary.requests)
              throw Error('Inconsistent request counts')
          }
          next[kind] = data
        } catch (err) {
          failed[kind] = usageErrorKey(err)
        }
      }),
    )
    if (signal.aborted) return
    if (next.summary?.totalsOnly && next.outcomes) {
      const good = next.outcomes.rows.find((r) => r.key === 'success').requests
      next.summary.success_requests = good
      next.summary.error_requests = next.summary.requests - good
    } else if (next.summary?.totalsOnly) {
      const total = next.summary.requests
      try {
        const good =
          total === 0
            ? 0
            : (await get(usagePath('requests', window, { status: 'success', limit: 1 }), signal)).total
        if (Number.isSafeInteger(good) && good >= 0 && good <= total) {
          next.summary.success_requests = good
          next.summary.error_requests = total - good
        }
      } catch {
        // Keep the interval totals if permission to query detailed records is missing.
      }
      if (signal.aborted) return
    }
    // A partial deployment may have the records API without summary.
    next.window ??= ['apps', 'categories', 'outcomes']
      .map((k) => next[k])
      .filter(Boolean)
      .map(({ from, to }) => ({ from, to }))
      .find((w) => finite(Date.parse(w.from)) && finite(Date.parse(w.to)))
    snapshot = next
    errors = failed
    records = null
    modelOptions = new Map(localModels().map((m) => [m.model, m.capabilities]))
    busy = false
    if (tab === 'records') return loadRecords()
    if (tab === 'overview' && !editing) draw()
  }
  async function loadRecords() {
    if (!snapshot || busy) return
    listController?.abort()
    listController = new AbortController()
    const { signal } = listController
    listing = true
    delete errors.requests
    const current = find('#u-results')
    if (current) current.innerHTML = results()
    else draw()
    try {
      const window = snapshot.window || (range === 'custom' ? custom : { range })
      const data = await get(usagePath('requests', window, { ...filters, limit, offset }), signal)
      if (signal.aborted) return
      if (
        !Array.isArray(data.requests) ||
        !Number.isInteger(data.total) ||
        data.total < 0 ||
        data.requests.some((r) => !r || typeof r !== 'object')
      )
        throw Error('Invalid request list')
      records = { ...data, requests: data.requests.map((r) => ({ ...r, success: requestSuccess(r) })) }
      if (!snapshot.window && finite(Date.parse(data.from)) && finite(Date.parse(data.to)))
        snapshot.window = { from: data.from, to: data.to }
      for (const { model } of records.requests) {
        if (model && !modelOptions.has(model)) modelOptions.set(model, undefined)
      }
    } catch (err) {
      if (signal.aborted) return
      errors.requests = usageErrorKey(err)
      records = null
    }
    listing = false
    if (tab === 'records') {
      find('#u-results').innerHTML = results()
      find('#u-models').innerHTML = modelChoices()
    }
  }
  function changeTab(newTab) {
    // Keep the displayed bounds when opening records during a background update.
    if (busy && snapshot) {
      controller.abort()
      busy = false
    }
    tab = newTab
    editing = false
    listController?.abort()
    listing = false
    if (tab !== 'session' && !snapshot && !busy) return refresh()
    if (tab === 'records' && !busy) {
      records = null
      delete errors.requests
      draw()
      return loadRecords()
    }
    draw()
  }
  function setRange(value) {
    range = value
    editing = false
    filters = {}
    refresh()
  }
  function applyFilters() {
    const form = find('#u-filters')
    filters = Object.fromEntries(new FormData(form))
    find('.u-app-filter > span').innerHTML = filters.app ? sourceMark(ic, filters.app) : ''
    filters.model = filters.model.trim()
    offset = 0
    loadRecords()
  }
  el.addEventListener('submit', (e) => {
    e.preventDefault()
    if (e.target.id === 'u-filters') return applyFilters()
    if (e.target.id === 'u-period') {
      const form = new FormData(e.target)
      const from = new Date(form.get('start')),
        to = new Date(form.get('end'))
      if (!(from < to)) {
        find('#u-period .error').textContent = tr('结束时间需晚于开始时间')
        return
      }
      custom = { from: from.toISOString(), to: to.toISOString() }
      setRange('custom')
    }
  })
  el.addEventListener('change', (e) => {
    const t = e.target
    if (t.id === 'u-range') {
      if (t.value === 'custom') {
        editing = true
        draw()
      } else setRange(t.value)
    } else if (t.id === 'u-limit') {
      limit = Number(t.value)
      offset = 0
      loadRecords()
    } else if (t.tagName === 'SELECT' && t.closest('#u-filters')) applyFilters()
  })
  el.addEventListener('click', (e) => {
    const btn = e.target.closest('[data-use]')
    if (!btn || btn.disabled) return
    const { use, value } = btn.dataset
    switch (use) {
      case 'tab':
        return changeTab(value)
      case 'mode':
        mode = value
        break
      case 'dist':
        distribution = value
        break
      case 'edit':
        editing = true
        break
      case 'cancel':
        editing = false
        break
      case 'refresh':
        return refresh()
      case 'retry':
        return loadRecords()
      case 'category':
      case 'app':
        filters = { [use]: value }
        offset = 0
        changeTab('records')
        el.scrollIntoView({ block: 'start' })
        return
      case 'reset':
        filters = {}
        offset = 0
        return changeTab('records')
      case 'page':
        offset += Number(value) * limit
        loadRecords()
        el.scrollIntoView({ block: 'start' })
        return
      case 'detail':
        return details(records?.requests[Number(value)])
    }
    draw()
  })
  el.addEventListener('pointermove', (e) => {
    const plot = e.target.closest('.u-bars')
    if (plot) {
      const box = plot.getBoundingClientRect()
      pointTip(plot, Math.floor(((e.clientX - box.left) * snapshot.timeseries.points.length) / box.width))
    }
  })
  el.addEventListener('pointerout', (e) => {
    const plot = e.target.closest('.u-bars')
    if (plot && !plot.contains(e.relatedTarget)) plot.querySelector('.u-tip').hidden = true
  })
  el.addEventListener('keydown', (e) => {
    if (!e.target.matches('.u-bars') || !['ArrowLeft', 'ArrowRight'].includes(e.key)) return
    e.preventDefault()
    pointTip(e.target, Number(e.target.getAttribute('aria-valuenow')) + (e.key === 'ArrowRight' ? 1 : -1))
  })
  const timer = setInterval(() => {
    if (
      tab === 'overview' &&
      !document.hidden &&
      !busy &&
      !editing &&
      !dialog.open &&
      range !== 'custom' &&
      !el.contains(document.activeElement)
    )
      refresh(true)
  }, 30000)
  refresh()
  return {
    refresh: () => {
      editing = false
      return refresh()
    },
    localize: () => {
      const fields = Array.from(el.querySelectorAll('input')).map((input) => [input.name, input.value])
      draw()
      for (const input of el.querySelectorAll('input')) {
        const old = fields.find(([name]) => input.name && input.name === name)
        if (old) input.value = old[1]
      }
    },
    updateTests: () => {
      if (tab === 'session') draw()
    },
    dispose: () => {
      clearInterval(timer)
      controller?.abort()
      listController?.abort()
      dialog.removeEventListener('close', clearDetails)
      clearDetails()
      el.remove()
    },
  }
}
