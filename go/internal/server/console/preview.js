import { tr } from './i18n.js'
import { isLive, removable, rootId } from './model.js'
// Each preview gets an isolated in-memory device. Unknown operations never fall through to HTTP.
export function previewDevice() {
  const GB = 1024 ** 3
  const catalog = [
    ['Qwen/Qwen3-8B', 5.03, 'ready'],
    ['DeepSeek/DeepSeek-R1-7B', 4.68, 'busy'],
    ['Zhipu/GLM-4-9B', 5.54, 'ready'],
    ['Qwen/Qwen2.5-Coder-7B', 4.68, 'stopped'],
    ['BAAI/BGE-M3', 1.14, 'stopped', 'openai.embeddings'],
    ['Qwen/Qwen3-14B', 9.03],
    ['Qwen/Qwen2.5-VL-3B', 3.31],
    ['DeepSeek/DeepSeek-R1-32B', 23.26],
    ['Qwen/Qwen2.5-Coder-14B', 8.99],
  ].map(([id, gb, state, cap = 'openai.chat']) => ({ id: id + ':1.0.0', gb, state, capabilities: [cap] }))
  catalog.push(
    { ...catalog[0], id: 'Qwen/Qwen3-8B:1.1.0', state: 'stopped', gb: 5.1 },
    ...[
      ['Demo/Image', 'images.generations'],
      ['Demo/Speech', 'audio.speech'],
      ['Demo/Whisper', 'audio.transcriptions'],
      ['Demo/Video', 'videos'],
      ['Demo/Music', 'music'],
      ['Demo/Edit', 'images.edits'],
    ].map(([id, cap]) => ({
      id: id + ':1.0.0',
      gb: 2,
      capabilities: ['openai.' + cap],
    })),
  )
  const history = previewHistory(catalog.map((m) => m.id))
  const cache = new Map(),
    jobs = new Map()
  function install(x) {
    cache.set(x.id, {
      model: x.id,
      serve: true,
      capabilities: x.capabilities,
      last_used:
        x.state && x.state !== 'stopped'
          ? new Date(Date.now() - cache.size * 900000).toISOString()
          : undefined,
      variant: '模拟 GPU 版本',
      runtime_bytes: 256 * 1024 ** 2,
      weights_source: '魔搭社区',
      weights_repo: rootId(x.id),
      weights_revision: 'demo-v1',
      weights_bytes: Math.round(x.gb * GB),
      bundle_bytes: 133169152,
      runtime_cache_bytes: 50331648,
      resident: x.state || 'stopped',
      preload: 'preloaded',
      active_requests: x.state === 'busy' ? 2 : 0,
      vram_bytes: Math.round((x.gb + 1) * GB),
      output_tokens_per_second: x.state === 'busy' ? 24.6 : 18.3,
    })
  }
  catalog.filter((x) => x.state).forEach(install)
  const phase = () => Math.floor(Date.now() / 5000)
  const sample = (t) => ({
    cpu_usage_pct: Math.round(32 + 9 * Math.sin(t * 0.38) + 4 * Math.cos(t)),
    devices: [
      {
        index: 0,
        utilization_gpu_pct: Math.round(52 + 17 * Math.cos(t * 0.31) + 9 * Math.sin(t * 0.54)),
      },
    ],
  })
  return async function request(path, body) {
    const rows = [...cache.values()],
      running = rows.filter(isLive),
      last = sample(phase())
    const disk = rows.reduce((n, m) => n + m.weights_bytes, 0)
    if (path.startsWith('/api/v1/metrics/') || path.startsWith('/api/v1/requests?')) return history.read(path)
    if (path.startsWith('/api/v1/catalog?'))
      return { repos: catalog.map((m) => ({ model_name: rootId(m.id) })) }
    if (path === 'demo:verify') return history.add(body.app, body.model, 22, 16, 'qa')
    if (path === '/health') return { status: 'ok' }
    switch (path) {
      case '/api/v1/models':
        return { models: rows, loaded: [] }
      case '/api/v1/system':
        return {
          hostname: 'Flash Node 01 · 演示设备',
          disk: { total_bytes: 1024 * GB, used_bytes: 360 * GB + disk, free_bytes: 664 * GB - disk },
          version: '本地演示',
          os: 'Linux',
          arch: 'x86_64',
          cpu: {
            model: '16 核处理器',
            usage_pct: last.cpu_usage_pct,
            mem_total_bytes: 64 * GB,
            mem_used_bytes: 17 * GB,
          },
          gpu: [
            {
              name: 'GPU 0',
              utilization_gpu_pct: last.devices[0].utilization_gpu_pct,
              memory_total_bytes: 32 * GB,
              memory_used_bytes: 18.5 * GB,
            },
          ],
        }
      case '/api/v1/system/history?seconds=300':
        return { samples: Array.from({ length: 60 }, (_, i) => sample(phase() - 59 + i)) }
      case '/api/v1/scheduler':
        return {
          vram_headroom_mib: 512,
          requirements: rows.map((m) => ({
            model: m.model,
            gpu_compatible: true,
            gpu_count: 1,
            gpus: ['0'],
            min_vram_mib: Math.round(m.vram_bytes / 1024 ** 2),
            min_ram_mib: 4096,
          })),
          slots: { used: running.length, max: 6 },
          reservations: running.map((m) => ({ ...m, state: m.resident, devices: ['GPU 0'] })),
          queue: [],
          waiters: 0,
        }
      case '/api/v1/storage':
        return {
          areas: [
            { name: 'models', bytes: disk },
            { name: 'bundles', bytes: rows.length * 133169152 },
            { name: 'runtimes', bytes: 2 * GB },
            { name: 'cache', bytes: 0.4 * GB },
          ],
        }
      case '/v1/models':
        return { data: catalog }
      case '/api/v1/models/preload': {
        const id = body.model.includes(':') ? body.model : body.model + ':1.0.0'
        if (cache.has(id)) return { preload: 'preloaded', model: id }
        let x = catalog.find((m) => m.id === id)
        if (!x) {
          x = { id, gb: 3, capabilities: ['openai.chat'] }
          catalog.push(x)
        }
        const current = [...jobs.values()].find((j) => j.model === id && j.state === 'running')
        if (current) return { job_id: current.id, model: id }
        const job = 'demo_' + (jobs.size + 1)
        jobs.set(job, {
          id: job,
          model: id,
          state: 'running',
          start: Date.now(),
          started_at: new Date().toISOString(),
          type: 'preload',
          source: '魔搭社区（模拟）',
          total_bytes: Math.round(x.gb * GB),
          events: [{ phase: '准备', message: '正在准备模拟下载' }],
        })
        return { job_id: job, model: id }
      }
      case '/api/v1/models/warm': {
        const item = cache.get(body.model)
        if (!item || item.resident !== 'stopped') throw Error(tr('模型正在使用或状态已变化'))
        item.resident = 'ready'
        item.vram_bytes = item.weights_bytes + GB
        return { model: item.model, warmed: true, resident: 'ready' }
      }
      case '/api/v1/models/release': {
        const item = cache.get(body.model)
        if (!item || item.resident !== 'ready' || item.active_requests)
          throw Object.assign(Error(tr('模型正在使用或状态已变化')), { status: 409 })
        item.resident = 'stopped'
        item.vram_bytes = 0
        return { model: item.model, released: true, resident: 'stopped', preload: item.preload, files_retained: true }
      }
      case '/api/v1/models/unload': {
        const item = cache.get(body.model)
        if (!item || !removable(item)) throw Error(tr('当前模型无法移除'))
        cache.delete(body.model)
        return { preload: 'absent', removed: true, freed_bytes: item.weights_bytes }
      }
      case '/v1/chat/completions': {
        const input = 12 + 48 * Math.floor(body.messages.length / 2) + (body.concise ? 22 : 0)
        const sum = body.messages.at(-1).content.match(/^(\d{1,12})\s*\+\s*(\d{1,12})\s*[=?？]?$/)
        const output = sum ? (body.concise ? 3 : 16) : (body.concise ? 18 : 64)
        const r = history.add('FlashCLI Test', body.model, input, output, 'qa')
        let content = body.concise
          ? tr('我可以帮助你进行**本地问答**、总结文档和编写代码。')
          : [
              '### ' + tr('本地助手可以做什么？'),
              tr('我可以帮助你进行**本地问答**、总结文档和编写代码。'),
              '- ' + tr('提取文档中的要点') + '\n- ' + tr('解释代码并给出示例'),
              '```python\nprint(1 + 2)  # 3\n```',
              '> ' + tr('本次使用模拟数据，未运行真实模型。'),
            ].join('\n\n')
        if (sum) {
          const result = Number(sum[1]) + Number(sum[2])
          content = body.concise ? String(result) : `${sum[1]} + ${sum[2]} = **${result}**`
        }
        return {
          demo_ms: r.duration_ms,
          choices: [{ message: { content } }],
          usage: { prompt_tokens: input, completion_tokens: output },
        }
      }
      case '/v1/embeddings':
        history.add('FlashCLI Test', body.model, 6, 0, 'embedding')
        return {
          demo_ms: 68,
          data: [
            {
              embedding: Array.from({ length: 1024 }, (_, i) => Number((Math.sin(i + 1) * 0.08).toFixed(4))),
            },
          ],
          usage: { prompt_tokens: 6 },
        }
    }
    if (path.startsWith('/api/v1/jobs/')) {
      const job = jobs.get(path.split('/')[4])
      if (!job) throw Error(tr('未找到演示任务'))
      if (job.state === 'running') {
        const t = (Date.now() - job.start) / 1000
        job.percent = Math.min(100, Math.floor(100 * t / 7))
        job.completed_bytes = Math.floor(job.total_bytes * job.percent / 100)
        job.speed_bps = t < 7 ? Math.round(job.total_bytes / 7) : 0
        if (path.endsWith('/cancel')) {
          job.state = 'canceled'
          job.events.push({ phase: '结束', message: '演示任务已取消' })
        } else if (t >= 10) {
          install(catalog.find((m) => m.id === job.model))
          job.state = 'done'
          job.events.push({ phase: '完成', message: '已加入演示模型清单' })
        } else if (t >= 7 && job.events.length < 3)
          job.events.push({ phase: '校验', message: '正在模拟文件校验' })
        else if (t >= 2 && job.events.length === 1)
          job.events.push({ phase: '下载', message: '正在模拟下载模型权重' })
      }
      return structuredClone(job)
    }
    throw Error(tr('当前演示不支持这个操作'))
  }
}

// The demo stores only synthetic request metadata. Charts, application checks,
// pagination and overview read the same rows as the request log.
export function previewHistory(models) {
  const records = []
  let sequence = 0
  function add(app, model, input, output, category, age = 0, outcome = 'success') {
    const ok = outcome === 'success'
    const time = new Date(Date.now() - age).toISOString()
    const ttft = ok && output ? 220 + (sequence % 9) * 67 : 0
    const duration = ok ? ttft + (output ? output * 40 : 68) : 1000
    const row = {
      id: ++sequence,
      request_id: 'demo-' + sequence,
      app,
      model,
      time,
      category,
      endpoint: category === 'embedding' ? '/v1/embeddings' : '/v1/chat/completions',
      method: 'POST',
      stream: false,
      outcome,
      status: ok ? 200 : outcome === 'rejected' ? 429 : 503,
      input_tokens: input,
      output_tokens: output,
      total_tokens: input + output,
      duration_ms: duration,
      ttft_ms: ttft,
      output_tokens_per_second: ok && output ? 25 : 0,
    }
    records.unshift(row)
    return row
  }
  for (let i = 47; i >= 0; i--) {
    const outcome = { 14: 'no_response', 10: 'failed', 6: 'rejected' }[i] || 'success'
    const success = outcome === 'success'
    add(
      ['Cherry Studio', 'Mozilla', 'OpenAI', 'OpenCode'][i % 4],
      models[i % 4],
      success ? 60 + i * 3 : 0,
      success ? 18 + i * 2 : 0,
      i % 4 === 3 ? 'coding' : 'qa',
      i * 900000 + 500,
      outcome,
    )
  }
  function read(path) {
    const { pathname, searchParams: q } = new URL(path, 'https://demo.invalid')
    const key = pathname.split('/').at(-1)
    const now = Date.now()
    const range = q.get('range')
    const start =
      range === 'today'
        ? new Date(now).setHours(0, 0, 0, 0)
        : /^\d+[dh]$/.test(range)
          ? now - parseInt(range, 10) * (range.endsWith('h') ? 3600000 : 86400000)
          : Math.min(now, Date.parse(records.at(-1).time))
    const from = q.get('from') || new Date(start).toISOString(),
      to = q.get('to') || new Date(now).toISOString()
    const a = Date.parse(from),
      z = Date.parse(to)
    const items = records.filter((r) => Date.parse(r.time) >= a && Date.parse(r.time) <= z)
    if (key === 'requests') {
      const status = q.get('status')
      const filtered = items.filter(
        (r) =>
          ['app', 'model', 'category'].every((k) => !q.get(k) || q.get(k) === r[k]) &&
          (!status ||
            status === String(r.status) ||
            status === (r.outcome === 'success' ? 'success' : 'error')),
      )
      const limit = Number(q.get('limit') || 50),
        offset = Number(q.get('offset'))
      return {
        from,
        to,
        total: filtered.length,
        limit,
        offset,
        requests: filtered.slice(offset, offset + limit),
      }
    }
    const sum = (rows, k) => rows.reduce((n, r) => n + r[k], 0)
    const totals = (rows) => ({
      requests: rows.length,
      input_tokens: sum(rows, 'input_tokens'),
      output_tokens: sum(rows, 'output_tokens'),
      total_tokens: sum(rows, 'total_tokens'),
    })
    const all = totals(items)
    if (key === 'summary') {
      const ok = items.filter((r) => r.outcome === 'success')
      const text = ok.filter((r) => r.output_tokens)
      return {
        from,
        to,
        ...all,
        success_requests: ok.length,
        error_requests: items.length - ok.length,
        avg_ttft_ms: text.length ? sum(text, 'ttft_ms') / text.length : null,
        avg_output_tokens_per_second: text.length ? 25 : null,
        latest_ttft_ms: text[0]?.ttft_ms,
        latest_output_tokens_per_second: text[0]?.output_tokens_per_second,
      }
    }
    if (key === 'timeseries') {
      const span = z - a
      const interval = span <= 3600000 ? 'minute' : span <= 172800000 ? 'hour' : 'day'
      const step = Math.max({ minute: 60000, hour: 3600000, day: 86400000 }[interval], Math.ceil(span / 365))
      const points = Array.from({ length: Math.max(1, Math.ceil(span / step)) }, (_, i) => {
        const t = a + i * step
        const local = new Date(t - new Date(t).getTimezoneOffset() * 60000).toISOString().slice(0, 19)
        return {
          time: local,
          ...totals(
            items.filter((r) => Date.parse(r.time) >= t && (Date.parse(r.time) < t + step || t + step >= z)),
          ),
        }
      })
      return { from, to, interval, points }
    }
    const field = { apps: 'app', categories: 'category', outcomes: 'outcome' }[key]
    if (!field) throw Error(tr('没有此演示指标'))
    const groups = [...new Set(items.map((r) => r[field]))].map((v) => {
      const rows = items.filter((r) => r[field] === v)
      const t = totals(rows)
      return {
        [field]: v,
        ...t,
        request_share: rows.length / items.length,
        token_share: all.total_tokens ? t.total_tokens / all.total_tokens : 0,
        avg_duration_ms: sum(rows, 'duration_ms') / rows.length,
      }
    })
    return {
      from,
      to,
      total_requests: items.length,
      total_tokens: all.total_tokens,
      avg_duration_ms: items.length ? sum(items, 'duration_ms') / items.length : null,
      [key]: groups,
    }
  }
  return { add, read }
}
