import { tr, locale } from './i18n.js'
import { modelMark } from './icons.js'
import { validId, available, list, rootId } from './model.js'
const msTasks = {
  'image-text-to-text': '视觉多模态理解',
  'text-to-image-synthesis': '文本生成图片',
  'text-generation': '文本生成',
  translation: '翻译',
  'sentence-embedding': '文本向量',
  'auto-speech-recognition': '语音识别',
  'text-to-speech': '语音合成',
  'text-to-video-synthesis': '文本生成视频',
  'text-ranking': '语义相关性',
  'audio-classification': '音频分类',
  'vision-efficient-tuning': '基础模型调优',
  'image-to-video': '图片生成视频',
  'image-to-image': '图片生成图片',
}
// Public metadata from 2026-12-24 to 2026-12-25, used only by the offline demo.
const msExamples = [
  {
    id: 'Qwen/Qwen3-14B',
    license: 'apache-2.0',
    downloads: 1307810,
    likes: 153,
    last_modified: '2025-07-26T16:12:49Z',
    tasks: ['text-generation'],
    params: 14768307200,
    file_size: 29552614406,
    gated: false,
  },
  {
    id: 'Qwen/Qwen3-VL-8B-Instruct',
    params: 8767123696,
    likes: 519,
    downloads: 7365442,
    tasks: ['image-text-to-text'],
    license: 'apache-2.0',
    file_size: 17545916886,
    last_modified: '2026-03-02T01:33:38Z',
    gated: false,
  },
  {
    id: 'deepseek-ai/DeepSeek-V4.1-Flash-1214',
    params: 552619644114,
    likes: 718,
    downloads: 39204,
    tasks: ['image-text-to-text'],
    license: 'mit',
    file_size: 510296712944,
    last_modified: '2026-12-14T15:01:45Z',
    gated: false,
  },
  {
    id: 'Qwen/Qwen3-8B',
    params: 8190735360,
    likes: 575,
    downloads: 9356024,
    tasks: ['text-generation'],
    license: 'apache-2.0',
    file_size: 16397461896,
    last_modified: '2025-07-26T16:12:33Z',
    gated: false,
  },
  {
    id: 'ZhipuAI/GLM-5.4',
    params: 753985860610,
    likes: 205,
    downloads: 887,
    tasks: ['text-generation'],
    license: 'other',
    file_size: 780238652828,
    last_modified: '2026-12-23T15:37:56Z',
    gated: false,
  },
  {
    id: 'Qwen/Qwen2.5-7B-Instruct',
    params: 7615616512,
    likes: 666,
    downloads: 7537220,
    tasks: ['text-generation'],
    license: 'apache-2.0',
    file_size: 15242807272,
    last_modified: '2025-03-07T08:19:00Z',
    gated: false,
  },
  {
    id: 'Tongyi-MAI/Z-Image-Turbo',
    params: 10261196515,
    likes: 2818,
    downloads: 990402,
    tasks: ['text-to-image-synthesis'],
    license: 'apache-2.0',
    file_size: 32899668697,
    last_modified: '2026-01-31T01:49:15Z',
    gated: false,
  },
  {
    id: 'Qwen/Qwen3-VL-8B-Instruct-GGUF',
    params: 8190735360,
    likes: 103,
    downloads: 131930,
    tasks: ['image-text-to-text'],
    license: 'apache-2.0',
    file_size: 32036678980,
    last_modified: '2025-11-01T18:11:01Z',
    gated: false,
  },
  {
    id: 'Qwen/Qwen3-VL-8B-Instruct-FP8',
    params: 8767547632,
    likes: 41,
    downloads: 1019787,
    tasks: ['image-text-to-text'],
    license: 'apache-2.0',
    file_size: 10605573370,
    last_modified: '2026-03-02T01:30:12Z',
    gated: false,
  },
  {
    id: 'Qwen/Qwen3-VL-4B-Instruct-FP8',
    params: 4826993728,
    likes: 39,
    downloads: 35733,
    tasks: ['image-text-to-text'],
    license: 'apache-2.0',
    file_size: 6036506387,
    last_modified: '2026-03-02T01:30:55Z',
    gated: false,
  },
  {
    id: 'Qwen/Qwen3-VL-30B-A3B-Instruct-FP8',
    params: 31072578800,
    likes: 27,
    downloads: 288553,
    tasks: ['image-text-to-text'],
    license: 'apache-2.0',
    file_size: 32268920080,
    last_modified: '2025-11-26T17:14:55Z',
    gated: false,
  },
  {
    id: 'deepseek-ai/DeepSeek-V4.1-Flash-1017',
    params: 552619644114,
    likes: 1600,
    downloads: 71092,
    tasks: ['image-text-to-text'],
    license: 'mit',
    file_size: 510311062592,
    last_modified: '2026-11-10T12:07:01Z',
    gated: false,
  },
  {
    id: 'deepseek-ai/DeepSeek-V4.1-Flash',
    params: 552619644114,
    likes: 930,
    downloads: 203621,
    tasks: ['image-text-to-text'],
    license: 'mit',
    file_size: 510313373392,
    last_modified: '2026-10-16T12:07:23Z',
    gated: false,
  },
  {
    id: 'Qwen/Qwen2.5-0.5B-Instruct',
    params: 494032768,
    likes: 327,
    downloads: 18441048,
    tasks: ['text-generation'],
    license: 'apache-2.0',
    file_size: 999604128,
    last_modified: '2025-02-26T18:24:53Z',
    gated: false,
  },
]
export function deviceVersions(id, catalog, local) {
  if (!validId(id) || id.includes(':')) return []
  const ids = list(catalog)
    .map((m) => m.id)
    .filter((v) => validId(v) && rootId(v) === id)
  const found = new Map(ids.map((v) => [v, { id: v, listed: true }]))
  for (const m of list(local)) {
    if (validId(m.model) && rootId(m.model) === id)
      found.set(m.model, { id: m.model, local: m, listed: found.has(m.model) })
  }
  if (found.size > 1) found.delete(id)
  return [...found.values()].sort((a, b) => b.id.localeCompare(a.id, 'en', { numeric: true }))
}
const mib = 1024 ** 2
const positiveBytes = (n) => Number.isFinite(n) && n > 0
const scopeGPUs = (s) => list(s.system?.gpu).filter((g) => positiveBytes(g?.memory_total_bytes))

// Match the actual device version first. A public repo can contain multiple or unquantized variants.
export function scopeFit(s, repo, version, directory = '') {
  const unknown = { rank: 0, label: tr('适配待确认'), note: tr('没有足够的设备适配信息。') }
  const blocked = { blocked: true, rank: 0, label: tr('不符合要求'), note: tr('当前设备不满足该版本的运行要求。') }
  if (!version) {
    if (directory === 'loading' || s.loading)
      return { ...unknown, label: tr('正在核对设备版本'), note: tr('请稍候。') }
    if (directory === 'failed' || s.catalogError || s.failures?.gateway || s.failures?.local)
      return { ...unknown, label: tr('设备目录暂不可用'), note: tr('无法确认是否适配，请重试。') }
    return { ...unknown, label: tr('未匹配设备版本'), note: tr('当前设备目录中没有同名版本。') }
  }
  const { id, local, listed } = version
  if (s.failures?.local) return unknown
  if (['ready', 'busy'].includes(local?.resident))
    return { rank: 4, label: tr('正在运行'), note: tr('该版本已在当前设备上运行。') }
  if (local?.serve === false) return { ...unknown, note: tr('该本地版本未提供推理服务。') }
  if (s.failures?.scheduler || s.failures?.system || !s.system || !s.scheduler) return unknown
  const req = list(s.scheduler?.requirements).find((r) => r.model === id)
  const ram = s.system?.cpu?.mem_total_bytes
  if (req?.min_ram_mib > 0) {
    if (!positiveBytes(ram)) return unknown
    if (req.min_ram_mib * mib > ram) return blocked
  }
  if (req?.reason === 'no_compatible_runtime') return blocked
  if (req?.cpu_admitted === true && req.cpu_compatible !== false)
    return { rank: 3, label: tr('CPU 适配'), note: tr('调度器允许该版本使用 CPU 运行。') }
  if (req?.gpu_compatible === false) return blocked
  const cards = scopeGPUs(s)
  if (!cards.length) return unknown
  const reserve = Math.max(0, s.scheduler?.vram_headroom_mib || 0) * mib
  if (req) {
    if (req.gpu_compatible !== true || !positiveBytes(req.min_vram_mib)) return unknown
    const count = Math.max(1, req.gpu_count || 1)
    const allowed = list(req.gpus).map(String)
    if (Array.isArray(req.gpus) && !allowed.length && req.reason !== 'resource_exhausted') return unknown
    const need = req.min_vram_mib * mib + reserve
    const fitting = cards.filter(
      (g) =>
        (!allowed.length || allowed.includes(String(g.index ?? s.system.gpu.indexOf(g)))) &&
        g.memory_total_bytes >= need,
    )
    if (fitting.length < count) return blocked
    if (req.reason && req.reason !== 'resource_exhausted') return unknown
    const wait =
      req.reason === 'resource_exhausted' ||
      fitting.filter((g) => {
        const free = g.memory_free_bytes ?? g.memory_total_bytes - g.memory_used_bytes
        return !Number.isFinite(free) || free >= need
      }).length < count
    const minimum =
      (count > 1 ? count + ` ${tr('张卡，每张')} ` : '') + Number((req.min_vram_mib / 1024).toFixed(2)) + ' GiB'
    return {
      rank: wait ? 2 : 3,
      label: wait ? tr('需释放资源') : tr('硬件匹配'),
      note:
        `${tr('设备版本最低要求')} ` +
        minimum +
        (wait ? tr('。当前资源紧张，可能需要切换模型。') : tr('。实际启动由设备调度。')),
    }
  }
  // The gateway includes local caches. For new models require a matching catalog
  // GPU target, never a size heuristic on the entire public repository.
  if (!listed || local || s.loading || s.catalogError || s.failures?.gateway) return unknown
  const targets = s.scopePacks?.get(repo.id)
  const matches =
    s.demo ||
    (!id.includes(':') &&
      targets?.some((target) =>
        cards.some((card) => {
          const accel = String(card.accel || s.system.accel || '').toLowerCase()
          if (!accel) return false
          const key = /^\d+$/.test(accel) ? 'sm' + accel : accel
          return target.split('-')[0].toLowerCase() === key
        }),
      ))
  return matches
    ? {
        rank: 1,
        label: tr('有适配包'),
        note: tr('设备目录有对应显卡的适配包。下载前还需由设备检查显存、内存和显卡数量。'),
      }
    : unknown
}

export function scopeChoices(s, repo) {
  const catalog = s.gateway?.data ?? s.catalog
  return deviceVersions(repo.id, catalog, s.models)
    .map((v) => ({ ...v, fit: scopeFit(s, repo, v) }))
    .sort(
      (a, b) =>
        b.fit.rank - a.fit.rank || Number(available(b.local || {})) - Number(available(a.local || {})),
    )
}

export function mountScope(
  el,
  s,
  { esc, ic, b, options, nav, size, num, status, download, downloading, readPacks, reloadGateway },
) {
  const state = (s.scope ??= {
    q: '',
    task: '',
    order: '',
    page: 1,
    matched: true,
    selected: '',
    version: '',
  })
  const $ = (q) => el.querySelector(q)
  const compact = (n) =>
    Number.isFinite(n) ? n.toLocaleString(locale, { notation: 'compact', maximumFractionDigits: 1 }) : '—'
  const modified = (m) => (typeof m.last_modified === 'string' ? m.last_modified.slice(0, 10) : '—')
  const tasks = (m) =>
    list(m.tasks)
      .map((k) => tr(msTasks[k]) || k)
      .join(' · ') || tr('未分类')
  const mark = (m) => modelMark(m.id, m.tasks)
  let timer,
    request,
    rows = [],
    disposed = false
  const packsAbort = new AbortController()
  let checking = !s.demo,
    packsFailed = false
  async function checkPacks() {
    checking = true
    packsFailed = false
    const packs = new Map()
    try {
      for (let page = 1; page <= 30; page++) {
        const data = await readPacks(page, packsAbort.signal)
        if (disposed) return
        if (!Array.isArray(data.repos)) throw Error(tr('设备适配目录不可用'))
        for (const r of data.repos) {
          if (!validId(r.model_name)) continue
          const targets = list(r.gpu_models)
            .map((g) => g.name)
            .filter((name) => typeof name === 'string')
          packs.set(r.model_name, [...(packs.get(r.model_name) || []), ...targets])
        }
        if (page * 100 >= data.total || (data.total == null && data.repos.length < 100)) break
        if (page === 30 || !data.repos.length) {
          packsFailed = true
          break
        }
      }
    } catch {
      packsFailed = true
    }
    if (disposed) return
    checking = false
    s.scopePacks = packs
    draw()
  }
  const pending = () => s.loading || s.catalogError || s.failures.local || s.failures.gateway
  const directory = () => (checking || s.loading ? 'loading' : packsFailed || pending() ? 'failed' : '')
  const presets = [
    ['', tr('全部场景')],
    ['text-generation', tr('聊天与写作')],
    ['image-text-to-text', tr('图片理解')],
    ['sentence-embedding', tr('知识库向量检索')],
    ['text-ranking', tr('知识库排序')],
    ['auto-speech-recognition', tr('会议转写')],
    ['text-to-speech', tr('文字配音')],
    ['text-to-image-synthesis', tr('图片生成')],
    ['image-to-image', tr('图片编辑')],
    ['text-to-video-synthesis', tr('视频生成')],
    ['image-to-video', tr('图片转视频')],
    ['translation', tr('翻译')],
  ]
  el.innerHTML = `<div class="ms-search flex">${ic('Search', 19)}<input type="search" maxlength="128" aria-label="${tr('搜索魔搭模型')}" placeholder="${tr('搜索魔搭模型、发布方或仓库 ID')}" value="${esc(state.q)}"><select id="ms-scene" aria-label="${tr('魔搭使用场景')}">${options(presets, state.task)}</select><button class="link" data-clear>${tr('清除筛选')}</button></div>
 <div class="ms-grid"><article>
 <div class="between"><h2>${s.demo ? tr('魔搭快照') : tr('魔搭模型')}</h2>
 <div class="act"><select aria-label="${tr('模型类别')}" id="ms-task">${options([['', tr('所有类别')], ...Object.entries(msTasks).map(([k, v]) => [k, tr(v)])], state.task)}</select>
 <select aria-label="${tr('排序方式')}" id="ms-sort">${options(
   [
     ['', state.matched ? tr('适配优先') : tr('默认排序')],
     ['downloads', tr('下载量')],
     ['likes', tr('点赞数')],
     ['last_modified', tr('上次修改')],
   ],
   state.order,
 )}</select></div></div>
 <div class="ms-fit"><label class="ms-check"><input type="checkbox" ${state.matched ? 'checked' : ''}>${tr('仅显示当前设备预计可运行的模型')}</label>
 <div class="ms-machine">${ic('Cpu', 15)}<span id="ms-hardware"></span></div>
 <small id="ms-fit-hint"></small><button class="link" data-packs-retry hidden>${tr('重试适配目录')}</button></div>
 <p id="ms-summary" role="status"></p><div id="ms-rows"></div><div id="ms-pages" class="between"></div>
 </article><article id="ms-info"></article></div>`
  const choicesFor = (m) => scopeChoices(s, m).filter((v) => !state.matched || v.fit.rank)
  function showHardware() {
    const cards = scopeGPUs(s)
    const gpu = cards.reduce(
      (best, g) => (!best || best.memory_total_bytes < g.memory_total_bytes ? g : best),
      null,
    )
    const cpu = s.system?.cpu
    const device = gpu
      ? [
          gpu.name || 'GPU',
          (gpu.unified_memory ? `${tr('统一内存')} ` : `${tr('显存')} `) + size(gpu.memory_total_bytes),
          cards.length > 1 ? `${tr('共')} ` + cards.length + ` ${tr('张卡，显示最大单卡')}` : '',
        ]
          .filter(Boolean)
          .join(' · ')
      : cpu?.model
        ? cpu.model + ` ${tr('· 内存')} ` + size(cpu.mem_total_bytes)
        : tr('设备信息暂不可用')
    $('#ms-hardware').textContent = (s.demo ? `${tr('模拟设备 ·')} ` : '') + device
    $('[data-packs-retry]').hidden =
      checking || s.loading || !(packsFailed || s.catalogError || s.failures.gateway)
    $('#ms-fit-hint').textContent =
      directory() === 'loading'
        ? tr('正在核对设备适配包…')
        : directory() === 'failed'
          ? tr('设备目录暂不可用，部分模型的兼容性待确认。')
          : !state.matched
            ? tr('浏览全部仓库，下载仍需匹配设备版本。')
            : s.failures.system || s.failures.scheduler || !s.system
              ? tr('硬件或调度信息不完整，仅显示可核实的结果。')
              : tr('根据已运行的版本、调度要求和显卡适配包筛选。')
  }
  const deviceKey = () =>
    JSON.stringify([
      directory(),
      [...s.jobs.values()].filter((j) => j.state === 'running').map((j) => j.model),
      !!s.failures.local,
      !!s.failures.scheduler,
      s.system?.cpu?.model,
      s.system?.cpu?.mem_total_bytes,
      scopeGPUs(s).map((g) => [g.index, g.name, g.accel, g.unified_memory, g.memory_total_bytes]),
      s.scheduler?.requirements,
      s.scheduler?.vram_headroom_mib,
      list(s.gateway?.data ?? s.catalog).map((m) => m.id),
      s.models.map((m) => [m.model, m.preload, m.resident, m.serve, m.weights_source]),
      list(s.scheduler?.requirements).map((r) => scopeFit(s, {}, { id: r.model }).rank),
    ])
  let lastKey = deviceKey()
  showHardware()
  const search = $('.ms-search input')
  function details(m) {
    const info = $('#ms-info')
    if (!m) {
      info.innerHTML = `<p class="ms-empty">${tr('选择模型查看仓库信息和设备版本')}</p>`
      return
    }
    const choices = choicesFor(m)
    const chosen = choices.find((v) => v.id === state.version) || choices[0]
    const fit = chosen?.fit || scopeFit(s, m, undefined, directory())
    const local = chosen?.local,
      id = chosen?.id
    state.version = id || ''
    const stats = [
      [tr('下载量'), num(m.downloads)],
      [tr('点赞数'), num(m.likes)],
      [tr('上次修改'), modified(m)],
      [tr('参数量'), m.params ? (m.params / 1e9).toFixed(2) + ' B' : '—'],
      [tr('仓库大小'), m.file_size ? size(m.file_size) : '—'],
      [tr('许可证'), m.license],
    ]
    const ready = local && available(local)
    let action = ''
    if (ready) action = b('detail', tr('本地详情'), 'Box', 'btn', id)
    else if (local?.preload === 'preloading' || (id && downloading(id))) action = nav(4, tr('查看下载任务'))
    else if (chosen?.listed && !pending() && !fit.blocked)
      action = `<button class="primary" data-start>${ic('Download', 16)}${s.demo ? tr('模拟下载') : tr('下载到 AIHost')}</button>`
    let note = tr('下载到当前连接的 AIHost，权重来源由设备解析。')
    if (ready && !s.failures.local) note = `${tr('权重来源')} ${esc((s.demo ? tr(local.weights_source) : local.weights_source) || tr('未声明'))}`
    else if (s.failures.local) note = tr('本地清单暂不可用，请刷新页面。')
    else if (fit.blocked) note = tr('此版本不满足硬件要求，无法提交下载。')
    else if (pending() || !chosen?.listed) {
      note = directory() ? tr('等待设备版本确认后再下载。') : tr('暂无可下载的设备版本。')
    }
    info.innerHTML = `<div class="flex ms-hero">${mark(m)}<div><h2>${esc(m.id.split('/').at(-1))}</h2><p>${esc(m.id)}</p></div></div>
  <div class="ms-tags"><span>${esc(tasks(m))}</span><span>${m.gated ? tr('访问受限') : tr('魔搭社区')}</span></div>
  <div class="ms-verdict" data-rank="${fit.rank}"><b>${esc(fit.label)}</b> ${esc(fit.note)}</div>
  <div class="ms-stats">${stats.map(([k, v]) => `<div><small>${k}</small><b>${esc(v)}</b></div>`).join('')}</div>
  <div class="ms-device"><div class="between"><h3>${tr('设备版本')}</h3>${local?.preload ? status(local.preload) : ''}</div>
  ${
    chosen
      ? `<label><select id="ms-version" aria-label="${tr('设备版本')}">${options(
          choices.map((v) => [v.id, v.id.includes(':') ? v.id : tr('由设备解析版本')]),
          id,
        )}</select></label>`
      : ''
  }
  <p>${note}</p><div id="ms-action">${action}</div></div>
  <div class="between"><small>${tr('仓库大小与实际下载量可能不同')}</small>${s.demo ? '' : `<a target="_blank" rel="noopener noreferrer" href="https://modelscope.cn/models/${esc(m.id.split('/').map(encodeURIComponent).join('/'))}">${tr('查看魔搭主页 ↗')}</a>`}</div>`
    const select = $('#ms-version')
    if (select)
      select.onchange = () => {
        state.version = select.value
        details(m)
      }
    const start = $('[data-start]')
    if (start)
      start.onclick = () => {
        $('#ms-action').innerHTML =
          `<p>${tr('确认将')} ${esc(id)} ${tr('下载到设备？')}${s.demo ? tr('仅模拟任务。') : tr('模型包、权重和运行环境将保存到 AIHost 磁盘。权重来源由设备决定，下载后不会自动启动。')}</p><div class="act"><button class="btn" data-back>${tr('取消')}</button><button class="primary" data-confirm>${tr('确认下载')}</button></div>`
        $('[data-back]').onclick = () => details(m)
        $('[data-confirm]').onclick = async (e) => {
          const target = choicesFor(m).find((v) => v.id === id)
          if (
            pending() ||
            !target?.listed ||
            target.fit.blocked ||
            (target.local && (available(target.local) || target.local.preload === 'preloading'))
          )
            return details(m)
          select.disabled = true
          try {
            await download(id, e.currentTarget)
          } finally {
            select.disabled = false
          }
        }
      }
  }
  const perPage = 10
  let total = 0,
    scanned = 0,
    loading = false,
    retry = null
  const more = () => scanned < Math.min(total, 3000)
  function candidates() {
    if (!state.matched) return rows
    const ids = new Set(
      [...list(s.gateway?.data ?? s.catalog).map((v) => v.id), ...s.models.map((v) => v.model)]
        .filter(validId)
        .map(rootId),
    )
    const ranked = rows
      .filter((m) => ids.has(m.id))
      .map((m) => ({ m, rank: choicesFor(m)[0]?.fit.rank }))
      .filter((entry) => entry.rank)
    if (!state.order) ranked.sort((a, b) => b.rank - a.rank)
    return ranked.map(({ m }) => m)
  }
  function draw() {
    showHardware()
    $('#ms-sort').options[0].textContent = state.matched ? tr('适配优先') : tr('默认排序')
    lastKey = deviceKey()
    const pool = candidates()
    if (!loading && state.matched)
      state.page = Math.min(state.page, Math.max(1, Math.ceil(pool.length / perPage)))
    const page = state.page
    const visible = state.matched ? pool.slice((page - 1) * perPage, page * perPage) : pool
    const pages = Math.ceil(Math.min(total, 3000) / perPage)
    const progress = state.matched
      ? `${tr('已检查')} ` +
        num(scanned) +
        ` ${tr('个仓库，')}` +
        (directory() ? `${tr('已确认')} ` : `${tr('匹配')} `) +
        num(pool.length) +
        ` ${tr('项')}`
      : `${tr('共')} ` + num(total) + ` ${tr('项')}` + (total > 3000 ? tr('，可浏览前 3,000 项') : '')
    $('#ms-summary').textContent =
      (s.demo ? tr('演示快照') : tr('魔搭在线')) +
      ' · ' +
      progress +
      (loading || (state.matched && directory() === 'loading') ? ` ${tr('· 正在查找…')}` : '')
    const next = state.matched ? pool.length > page * perPage : page < pages
    const scan = state.matched && !next && more()
    $('#ms-pages').innerHTML =
      `<button class="btn" data-prev ${page <= 1 || loading ? 'disabled' : ''}>${tr('上一页')}</button>
      <small>${tr('第')} ${pool.length ? page : 0}${state.matched && more() ? '' : ' / ' + (state.matched ? Math.ceil(pool.length / perPage) : pages)} ${tr('页')}</small>
      <button class="btn" data-next ${loading || (!next && !scan) ? 'disabled' : ''}>${scan ? tr('继续查找') : tr('下一页')}</button>`
    $('[data-prev]').onclick = () => query(page - 1, { reuse: true })
    $('[data-next]').onclick = () => query(scan ? page : page + 1, { reuse: true, extend: scan })
    if (retry) {
      $('#ms-summary').textContent = retry.message
      $('#ms-pages').innerHTML = `<button class="link" data-retry>${tr('重新查询')}</button>`
      $('[data-retry]').onclick = retry.run
    }
    const active = visible.find((m) => m.id === state.selected) || visible[0]
    if (!loading && !checking) state.selected = active?.id || ''
    $('#ms-rows').innerHTML =
      visible
        .map((m, i) => {
          const fit = choicesFor(m)[0]?.fit
          const metric =
            state.order === 'last_modified'
              ? esc(modified(m))
              : state.order === 'likes'
                ? '♡ ' + compact(m.likes)
                : ic('Download', 14) + ' ' + compact(m.downloads)
          return `<button class="ms-item" data-index="${i}" aria-pressed="${m === active}">${mark(m)}<span><b>${esc(m.id.split('/').at(-1))}</b><small>${fit ? `<em data-rank="${fit.rank}">${esc(fit.label)}</em> · ` : ''}${esc(m.id.split('/')[0])} · ${esc(tasks(m))}</small></span><small>${metric}</small>${ic('ChevronRight', 15)}</button>`
        })
        .join('') ||
      `<p class="ms-empty">${
        loading || (state.matched && directory() === 'loading')
          ? tr('正在读取模型列表…')
          : retry
            ? tr('请重新查询魔搭社区。')
            : state.matched && total && directory() === 'failed'
              ? tr('设备目录暂不可用。可重试适配目录，或取消设备筛选查看全部仓库。')
              : state.matched && total
                ? more()
                  ? tr('已检查的仓库中暂无匹配，可继续查找或取消设备筛选。')
                  : tr('暂无适配结果，取消设备筛选可查看全部仓库。')
                : tr('没有匹配的仓库，请更换关键词或类别。')
      }</p>`
    $('#ms-rows').onclick = (e) => {
      const btn = e.target.closest('[data-index]')
      if (!btn) return
      const m = visible[Number(btn.dataset.index)]
      state.selected = m.id
      for (const row of $('#ms-rows').children) row.setAttribute('aria-pressed', String(btn === row))
      details(m)
      if (matchMedia('(max-width: 940px)').matches) $('#ms-info').scrollIntoView({ block: 'start' })
    }
    details(active)
  }
  async function readBatch(number, count, controller) {
    if (s.demo) {
      const pool = msExamples.filter(
        (m) =>
          (!state.task || m.tasks.includes(state.task)) &&
          m.id.toLowerCase().includes(state.q.trim().toLowerCase()),
      )
      if (state.order)
        pool.sort((a, b) =>
          state.order === 'last_modified'
            ? modified(b).localeCompare(modified(a))
            : b[state.order] - a[state.order],
        )
      return { total_count: pool.length, models: pool.slice((number - 1) * count, number * count) }
    }
    const params = new URLSearchParams({
      search: state.q.trim(),
      'filter.task': state.task,
      sort: state.order,
      page_number: number,
      page_size: count,
    })
    const res = await fetch('/local/modelscope/models?' + params, {
      headers: { 'X-Flash-Console': '1' },
      credentials: 'omit',
      redirect: 'error',
      cache: 'no-store',
      signal: AbortSignal.any([controller.signal, s.abort.signal, AbortSignal.timeout(15000)]),
    })
    if (!res.ok) throw Error(String(res.status))
    return res.json()
  }
  async function query(page = 1, { reuse = false, extend = false } = {}) {
    clearTimeout(timer)
    request?.abort()
    const controller = (request = new AbortController())
    const fresh = !state.matched || !reuse
    if (fresh) {
      rows = []
      scanned = total = 0
    }
    const previous = state.page
    state.page = page
    retry = null
    loading = true
    $('#ms-rows').scrollTop = 0
    draw()
    try {
      // Keep the device inventory local. Scan at most 90 public records per interaction.
      const count = state.matched ? 30 : perPage
      for (let i = 0; i < 3; i++) {
        if (state.matched && scanned && (!more() || (!extend && candidates().length >= page * perPage))) break
        const number = state.matched ? scanned / count + 1 : page
        const data = await readBatch(number, count, controller)
        if (disposed || controller.signal.aborted) return
        total = data.total_count
        const seen = new Set(rows.map((m) => m.id))
        for (const m of data.models) {
          if (!seen.has(m.id)) rows.push(m)
          seen.add(m.id)
        }
        scanned = Math.min(total, number * count)
        if (!state.matched || !data.models.length || !more() || candidates().length >= page * perPage) break
        draw()
      }
      loading = false
      draw()
    } catch (e) {
      if (disposed || controller.signal.aborted) return
      loading = false
      state.page = rows.length && !fresh ? previous : page
      retry = {
        message: e.message === '429' ? tr('魔搭查询频繁，请稍后重试。') : tr('魔搭目录暂时无法访问。'),
        run: () => query(page, { reuse, extend }),
      }
      draw()
    }
  }
  search.oninput = (e) => {
    state.q = search.value
    clearTimeout(timer)
    request?.abort()
    if (!e.isComposing) timer = setTimeout(() => query(), 380)
  }
  search.onkeydown = (e) => {
    if (e.key === 'Enter' && !e.isComposing) query()
  }
  $('#ms-scene').onchange = (e) => {
    state.task = $('#ms-task').value = e.target.value
    query()
  }
  $('#ms-task').onchange = (e) => {
    $('#ms-scene').value = presets.some(([v]) => v === e.target.value) ? e.target.value : ''
    state.task = e.target.value
    query()
  }
  $('#ms-sort').onchange = (e) => {
    state.order = e.target.value
    query()
  }
  $('.ms-check input').onchange = (e) => {
    state.matched = e.target.checked
    query()
  }
  $('[data-clear]').onclick = () => {
    state.q =
      state.task =
      state.order =
      $('#ms-scene').value =
      search.value =
      $('#ms-sort').value =
      $('#ms-task').value =
        ''
    state.matched = $('.ms-check input').checked = true
    query()
  }
  if (!s.demo) {
    s.scopePacks = null
    $('[data-packs-retry]').onclick = () => {
      // A gateway may have returned cached IDs only during a catalog outage.
      reloadGateway()
      if (packsFailed) checkPacks()
      draw()
    }
    checkPacks()
  }
  query(state.matched ? 1 : state.page)
  return {
    dispose() {
      disposed = true
      packsAbort.abort()
      clearTimeout(timer)
      request?.abort()
    },
    sync() {
      if (lastKey !== deviceKey()) draw()
    },
    update() {
      draw()
    },
  }
}
