/* FlashServer local console — vanilla JS, no build step. */
(() => {
  const STATIC_TOKEN = window.FLASHSERVER_TOKEN && window.FLASHSERVER_TOKEN !== "__FLASHCLI_TOKEN__" ? window.FLASHSERVER_TOKEN : "";
  const SESSION_KEY = "flashserver.session";

  // Minimal MD5 (RFC 1321) for the login API, which takes md5(password).
  function md5(str) {
    const bytes = new TextEncoder().encode(str);
    const n = ((bytes.length + 8) >>> 6) + 1;
    const words = new Uint32Array(n * 16);
    for (let i = 0; i < bytes.length; i++) words[i >> 2] |= bytes[i] << ((i % 4) * 8);
    words[bytes.length >> 2] |= 0x80 << ((bytes.length % 4) * 8);
    words[n * 16 - 2] = bytes.length * 8;
    const K = [], S = [7, 12, 17, 22, 5, 9, 14, 20, 4, 11, 16, 23, 6, 10, 15, 21];
    for (let i = 0; i < 64; i++) K[i] = Math.floor(Math.abs(Math.sin(i + 1)) * 4294967296) >>> 0;
    let a0 = 0x67452301, b0 = 0xefcdab89, c0 = 0x98badcfe, d0 = 0x10325476;
    for (let blk = 0; blk < words.length; blk += 16) {
      let a = a0, b = b0, c = c0, d = d0;
      for (let i = 0; i < 64; i++) {
        let f, g;
        if (i < 16) { f = (b & c) | (~b & d); g = i; }
        else if (i < 32) { f = (d & b) | (~d & c); g = (5 * i + 1) % 16; }
        else if (i < 48) { f = b ^ c ^ d; g = (3 * i + 5) % 16; }
        else { f = c ^ (b | ~d); g = (7 * i) % 16; }
        const tmp = d; d = c; c = b;
        const x = (a + f + K[i] + words[blk + g]) >>> 0;
        const sh = S[(i >> 4) * 4 + (i % 4)];
        b = (b + ((x << sh) | (x >>> (32 - sh)))) >>> 0;
        a = tmp;
      }
      a0 = (a0 + a) >>> 0; b0 = (b0 + b) >>> 0; c0 = (c0 + c) >>> 0; d0 = (d0 + d) >>> 0;
    }
    return [a0, b0, c0, d0].map((v) => [0, 8, 16, 24].map((s) => ((v >>> s) & 0xff).toString(16).padStart(2, "0")).join("")).join("");
  }

  function sessionToken() {
    return STATIC_TOKEN || sessionStorage.getItem(SESSION_KEY) || "";
  }

  let loginPromise = null;
  // login prompts for the built-in account and stores the 24-hour session.
  function login() {
    if (loginPromise) return loginPromise;
    loginPromise = (async () => {
      for (;;) {
        const username = window.prompt("FlashServer username", "admin");
        if (username === null) throw new Error("login canceled");
        const password = window.prompt("FlashServer password");
        if (password === null) throw new Error("login canceled");
        const res = await fetch("/api/v1/auth/login", {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify({ username, password: md5(password) }),
        });
        if (res.ok) {
          const body = await res.json();
          sessionStorage.setItem(SESSION_KEY, body.token);
          return body.token;
        }
        window.alert("Login failed");
      }
    })().finally(() => { loginPromise = null; });
    return loginPromise;
  }
  const $ = (sel) => document.querySelector(sel);
  const state = {
    sys: null,
    models: [],
    scheduler: null,
    settings: null,
    storage: [],
    gpuProcs: [],
    history: [],
    tab: "overview",
    lang: localStorage.getItem("fs.lang") || "zh",
    online: null,
  };
  const canChat = (m) => m.capabilities == null || m.capabilities.includes("openai.chat");
  const capabilityText = (m) => (m.capabilities || []).join(", ");
  const modelName = (m) => m.model || m.weights_repo || m.model_name;
  const bundleRef = (m) => m.bundle_ref || "";

  const I18N = {
    zh: {
      "status.checking": "检查中", "status.ok": "运行中", "status.bad": "离线",
      "nav.docs": "API 文档",
      "tab.overview": "概览", "tab.models": "模型", "tab.scheduler": "调度",
      "tab.chat": "对话测试", "tab.logs": "日志", "tab.about": "关于",
      "ov.gpu": "算力资源", "ov.service": "服务状态", "ov.storage": "磁盘占用", "ov.sched": "调度状态",
      "md.cached": "本地模型", "md.load": "预加载", "md.model": "模型", "md.status": "状态",
      "md.bundle": "Bundle", "md.weights": "权重", "md.runtimeCache": "运行时缓存", "md.size": "大小", "md.caps": "能力",
      "md.overCapacity": "超出声明容量",
      "md.note": "预加载只准备磁盘资产（Bundle/运行时/权重），不会启动模型；推理请求进入网关后由调度器启动。",
      "md.preloading": "准备中", "md.unloading": "卸载中", "md.missingWeights": "缺权重", "md.missingBundle": "缺 Bundle",
      "md.resident": "已启动",
      "rs.starting": "启动中", "rs.ready": "已启动", "rs.busy": "推理中", "rs.stopping": "停止中",
      "sc.title": "调度器", "sc.queue": "队列与预留", "sc.reqs": "资源需求",
      "sc.gpuCount": "GPU 数", "sc.minVram": "最低显存", "sc.placement": "放置",
      "sc.slots": "槽位", "sc.resident": "resident", "sc.leases": "活动租约",
      "sc.waiters": "等待者", "sc.headroom": "显存余量", "sc.empty": "当前没有 resident 模型。推理请求会按需启动。",
      "sc.cpu": "CPU", "sc.gpu": "GPU", "sc.none": "不可用",
      "sc.settings": "调度设置", "sc.idle": "空闲停止（秒）", "sc.save": "保存",
      "sc.idleHint": "0 = 不自动停止；默认 600 秒。", "sc.idleSaved": "调度设置已保存",
      "chat.title": "对话测试", "chat.send": "发送", "chat.maxTokens": "最大 tokens", "chat.temp": "温度",
      "chat.placeholder": "输入消息，Enter 发送，Shift+Enter 换行",
      "chat.none": "没有可对话的 serve 模型",
      "chat.note": "测试用途：请求使用模型 ID（namespace/model）；Bundle ref 仅在模型列表中用于展示。",
      "log.title": "日志", "log.server": "服务", "log.model": "模型", "log.auto": "自动刷新",
      "ab.title": "系统信息", "ab.links": "接口入口",
      "ab.api": "/v1/* 是 OpenAI 兼容推理网关；/api/v1/* 是管理 API。模型预加载/卸载是磁盘操作，resident 启停由调度器负责。",
      "ab.notes": "说明",
      "ab.device": "device_id 仅用于 FlashHub 出站请求，不会出现在推理请求中；只有仅 loopback 可访问的 /api/v1/device-info 会为桌面设备信息弹窗返回。设备身份变化会使模型别名缓存失效。",
      "ab.alias": "namespace/model 会解析到已缓存的模型版本；只有「重新同步」勾选从 FlashHub 重新解析才会更新。",
      "ab.authNote": "默认关闭鉴权；配置 token 后，除 /health、/、/docs、/ui/*、/openapi.yaml 外都需要 X-Flashcli-Token 或 Bearer。",
      "ab.auth": "API 鉴权", "ab.authOff": "关闭（本地使用）", "ab.authOn": "开启", "ab.autostart": "开机启动",
      "common.loading": "预加载中", "common.ready": "就绪", "common.missing": "缺失",
      "common.refresh": "刷新", "common.yes": "是", "common.no": "否",
      "toast.loading": "正在预加载", "toast.loaded": "预加载完成", "toast.unloaded": "已卸载", "toast.canceled": "已取消",
      "toast.failed": "操作失败", "toast.copied": "已复制到剪贴板",
      "ov.uptime": "运行时长", "ov.version": "版本", "ov.host": "主机", "ov.kernel": "内核",
      "ov.driver": "驱动", "ov.os": "系统", "ov.auth": "鉴权", "ov.loadedCount": "resident",
      "ov.vram": "显存", "ov.none": "无", "ov.api": "网关",
      "ov.util": "利用率", "ov.temp": "温度", "ov.power": "功耗", "ov.fan": "风扇",
      "ov.clock": "频率", "ov.memFull": "全卡显存", "ov.detail": "详情",
      "ov.procs": "进程占用", "ov.cuda": "CUDA", "ov.history": "近 5 分钟",
      "ov.procsNA": "WSL 下 nvidia-smi 不提供进程级显存",
      "ov.cpu": "处理器", "cpu.usage": "利用率", "cpu.load": "负载 1/5/15", "cpu.cores": "核心 / 线程",
      "cpu.mem": "内存", "cpu.swap": "Swap", "cpu.chart": "CPU 近 5 分钟",
      "job.events": "进度",
    },
    en: {
      "status.checking": "Checking", "status.ok": "Running", "status.bad": "Offline",
      "nav.docs": "API docs",
      "tab.overview": "Overview", "tab.models": "Models", "tab.scheduler": "Scheduler",
      "tab.chat": "Chat", "tab.logs": "Logs", "tab.about": "About",
      "ov.gpu": "Compute", "ov.service": "Service", "ov.storage": "Disk usage", "ov.sched": "Scheduler",
      "md.cached": "Local models", "md.load": "Preload", "md.model": "Model", "md.status": "Status",
      "md.bundle": "Bundle", "md.weights": "Weights", "md.runtimeCache": "Runtime cache", "md.size": "Size", "md.caps": "Capabilities",
      "md.overCapacity": "over declared capacity",
      "md.note": "Preload prepares disk assets (bundle/runtime/weights) only; it never starts a model. The scheduler starts residents on inference requests.",
      "md.preloading": "preparing", "md.unloading": "unloading", "md.missingWeights": "missing weights", "md.missingBundle": "missing bundle",
      "md.resident": "started",
      "rs.starting": "starting", "rs.ready": "ready", "rs.busy": "busy", "rs.stopping": "stopping",
      "sc.title": "Scheduler", "sc.queue": "Queue and reservations", "sc.reqs": "Resource requirements",
      "sc.gpuCount": "GPUs", "sc.minVram": "Min VRAM", "sc.placement": "Placement",
      "sc.slots": "Slots", "sc.resident": "resident", "sc.leases": "Active leases",
      "sc.waiters": "Waiters", "sc.headroom": "VRAM headroom", "sc.empty": "No resident model. Inference requests start one on demand.",
      "sc.cpu": "CPU", "sc.gpu": "GPU", "sc.none": "unavailable",
      "sc.settings": "Scheduler settings", "sc.idle": "Idle stop (seconds)", "sc.save": "Save",
      "sc.idleHint": "0 disables idle stop; default 600 s.", "sc.idleSaved": "Scheduler settings saved",
      "chat.title": "Chat test", "chat.send": "Send", "chat.maxTokens": "Max tokens", "chat.temp": "Temperature",
      "chat.placeholder": "Type a message. Enter to send, Shift+Enter for newline.",
      "chat.none": "No serve-capable chat model",
      "chat.note": "Test only: requests use the model id (namespace/model). The bundle ref is display-only in the model list.",
      "log.title": "Logs", "log.server": "Server", "log.model": "Model", "log.auto": "Auto refresh",
      "ab.title": "System", "ab.links": "Endpoints",
      "ab.api": "/v1/* is the OpenAI-compatible gateway; /api/v1/* is the management API. Preload/unload are disk operations; resident start/stop is scheduler-owned.",
      "ab.notes": "Notes",
      "ab.device": "device_id is only used for FlashHub outbound calls and is never sent in inference requests; only the loopback-only /api/v1/device-info returns it for the desktop diagnostics dialog. A device identity change invalidates the model alias cache.",
      "ab.alias": "namespace/model resolves to the cached model version; only a resync with the FlashHub option re-resolves it.",
      "ab.authNote": "Auth is off by default. With a token, every path except /health, /, /docs, /ui/*, and /openapi.yaml needs X-Flashcli-Token or Bearer.",
      "ab.auth": "API auth", "ab.authOff": "off (local)", "ab.authOn": "on", "ab.autostart": "Auto-start",
      "common.loading": "preloading", "common.ready": "ready", "common.missing": "missing",
      "common.refresh": "Refresh", "common.yes": "yes", "common.no": "no",
      "toast.loading": "Preloading", "toast.loaded": "Preload finished", "toast.unloaded": "Unloaded", "toast.canceled": "Canceled",
      "toast.failed": "Failed", "toast.copied": "Copied to clipboard",
      "ov.uptime": "Uptime", "ov.version": "Version", "ov.host": "Host", "ov.kernel": "Kernel",
      "ov.driver": "Driver", "ov.os": "OS", "ov.auth": "Auth", "ov.loadedCount": "resident",
      "ov.vram": "VRAM", "ov.none": "none", "ov.api": "Gateway",
      "ov.util": "Util", "ov.temp": "Temp", "ov.power": "Power", "ov.fan": "Fan",
      "ov.clock": "Clock", "ov.memFull": "GPU memory", "ov.detail": "Details",
      "ov.procs": "CUDA processes", "ov.cuda": "CUDA", "ov.history": "Last 5 min",
      "ov.procsNA": "WSL does not expose per-process GPU memory",
      "ov.cpu": "CPU", "cpu.usage": "Usage", "cpu.load": "Load 1/5/15", "cpu.cores": "Cores / threads",
      "cpu.mem": "Memory", "cpu.swap": "Swap", "cpu.chart": "CPU, last 5 min",
      "job.events": "Progress",
    },
  };
  const t = (k) => (I18N[state.lang] && I18N[state.lang][k]) || k;

  function applyLang() {
    document.documentElement.lang = state.lang === "zh" ? "zh-CN" : "en";
    $("#btn-lang").textContent = state.lang === "zh" ? "EN" : "中文";
    document.querySelectorAll("[data-i18n]").forEach((el) => { el.textContent = t(el.dataset.i18n); });
    $("#chat-text").placeholder = t("chat.placeholder");
    if (state.online === true) setStatus("ok");
    if (state.online === false) setStatus("bad");
    renderAll();
  }

  function setStatus(kind) {
    const pill = $("#status-pill");
    pill.classList.remove("ok", "bad");
    pill.classList.add(kind);
    pill.lastElementChild.textContent = kind === "ok" ? t("status.ok") : t("status.bad");
  }

  async function api(path, opts = {}) {
    const send = (token) => {
      const headers = Object.assign({}, opts.headers || {});
      if (token) headers["X-Flashcli-Token"] = token;
      if (opts.body && !headers["Content-Type"]) headers["Content-Type"] = "application/json";
      return fetch(path, Object.assign({}, opts, { headers }));
    };
    const res = await send(sessionToken());
    if (res.status !== 403 || !path.startsWith("/api/v1/") || STATIC_TOKEN) return res;
    sessionStorage.removeItem(SESSION_KEY);
    return send(await login());
  }

  function fmtBytes(n) {
    if (!n && n !== 0) return "—";
    const u = ["B", "KiB", "MiB", "GiB", "TiB"];
    let i = 0, v = n;
    while (v >= 1024 && i < u.length - 1) { v /= 1024; i++; }
    return `${v.toFixed(v >= 100 || i === 0 ? 0 : 1)} ${u[i]}`;
  }
  function fmtUptime(sec) {
    sec = Math.max(0, Math.floor(sec || 0));
    const d = Math.floor(sec / 86400), h = Math.floor((sec % 86400) / 3600), m = Math.floor((sec % 3600) / 60);
    if (d) return `${d}d ${h}h`;
    if (h) return `${h}h ${m}m`;
    return `${m}m ${sec % 60}s`;
  }
  const esc = (s) => String(s == null ? "" : s).replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));

  function toast(msg, kind = "") {
    const el = document.createElement("div");
    el.className = "toast " + kind;
    el.textContent = msg;
    $("#toasts").appendChild(el);
    setTimeout(() => el.remove(), 6000);
  }

  async function refresh() {
    try {
      const [sys, models, scheduler, settings, storage, gpu, hist] = await Promise.all([
        api("/api/v1/system").then((r) => r.json()),
        api("/api/v1/models").then((r) => r.json()),
        api("/api/v1/scheduler").then((r) => r.json()).catch(() => null),
        api("/api/v1/settings").then((r) => r.json()).catch(() => null),
        api("/api/v1/storage").then((r) => r.json()),
        api("/api/v1/gpu").then((r) => r.json()).catch(() => ({ devices: [], processes: [] })),
        api("/api/v1/system/history?seconds=300").then((r) => r.json()).catch(() => ({ samples: [] })),
      ]);
      state.sys = sys;
      state.models = models.models || [];
      state.scheduler = scheduler;
      state.settings = settings;
      state.storage = storage.areas || [];
      state.gpuProcs = gpu.processes || [];
      state.history = hist.samples || [];
      state.online = true;
      setStatus("ok");
      $("#version").textContent = "v" + (sys.version || "—");
      renderAll();
    } catch (err) {
      state.online = false;
      setStatus("bad");
      console.warn("refresh failed", err);
    }
  }

  function renderAll() {
    renderOverview();
    renderModels();
    renderScheduler();
    renderChatModels();
    renderLogRefs();
    renderAbout();
  }

  function renderOverview() {
    if (!state.sys) return;
    const gpus = state.sys.gpu || [];
    $("#gpu-list").innerHTML = gpus.length
      ? gpus.map((g) => {
          const total = g.memory_total_bytes || 1;
          const used = g.memory_used_bytes || 0;
          const pct = Math.min(100, (used / total) * 100);
          const util = g.utilization_gpu_pct;
          const bits = [];
          if (g.temperature_c != null) bits.push(`${t("ov.temp")} ${g.temperature_c}°C`);
          if (g.power_draw_w != null) bits.push(`${t("ov.power")} ${g.power_draw_w.toFixed(0)}${g.power_limit_w != null ? "/" + g.power_limit_w.toFixed(0) : ""} W`);
          if (g.clock_graphics_mhz != null) bits.push(`${t("ov.clock")} ${g.clock_graphics_mhz}${g.clock_memory_mhz != null ? "/" + g.clock_memory_mhz : ""} MHz`);
          if (g.fan_speed_pct != null) bits.push(`${t("ov.fan")} ${g.fan_speed_pct}%`);
          if (state.sys.cuda_version) bits.push(`CUDA ${state.sys.cuda_version}`);
          if (state.sys.sm) bits.push(`SM ${state.sys.sm}${g.compute_cap ? " (" + g.compute_cap + ")" : ""}`);
          if (state.sys.torch_index) bits.push(`torch ${state.sys.torch_index}`);
          return `<div>
            <div class="gpu-name">${esc(g.name)}${g.driver_version ? `<span class="muted" style="font-weight:400;margin-left:8px">driver ${esc(g.driver_version)}</span>` : ""}</div>
            <div class="gpu-meta" style="margin:0 0 6px"><span>${t("ov.util")}</span><span>${util != null ? util + "%" : "—"}</span></div>
            <div class="bar"><span style="width:${util != null ? Math.min(100, util) : 0}%"></span></div>
            <div class="gpu-meta" style="margin:8px 0 6px"><span>${t("ov.memFull")}</span><span>${fmtBytes(used)} / ${fmtBytes(total)}</span></div>
            <div class="bar"><span style="width:${pct.toFixed(1)}%"></span></div>
            <div class="gpu-meta" style="margin-top:10px;flex-wrap:wrap;gap:6px 14px">${bits.map((b) => `<span>${esc(b)}</span>`).join("")}</div>
          </div>`;
        }).join("")
      : `<div class="muted">${esc(state.sys.gpu_error || t("ov.none"))}</div>`;

    const procs = state.gpuProcs || [];
    $("#gpu-procs").innerHTML = procs.length
      ? procs.map((p) => `<div class="proc"><span class="name">${esc(p.name)} <span class="muted">PID ${p.pid}</span></span><span>${fmtBytes(p.memory_bytes)}</span></div>`).join("")
      : `<div class="muted">${state.sys.wsl ? t("ov.procsNA") : "—"}</div>`;
    drawGpuChart();
    renderCPU();

    const s = state.sys;
    const sc = state.scheduler || {};
    $("#service-info").innerHTML = [
      [t("ov.uptime"), fmtUptime(s.uptime_seconds)],
      [t("ov.version"), esc(s.version)],
      [t("ov.api"), `${location.origin}/v1`],
      [t("ov.auth"), s.auth ? t("ab.authOn") : t("ab.authOff")],
      [t("ov.os"), `${esc(s.os)}/${esc(s.arch)}${s.wsl ? " · WSL" : ""}`],
    ].map(([k, v]) => `<dt>${k}</dt><dd>${v}</dd>`).join("");

    const slots = sc.slots || {};
    const resident = sc.resident || [];
    $("#sched-summary").innerHTML = [
      [t("sc.slots"), slots.max ? `${slots.used || 0} / ${slots.max}` : `${slots.used || 0} (∞)`],
      [t("sc.resident"), `${resident.length}`],
      [t("sc.leases"), `${sc.active_leases || 0}`],
      [t("sc.waiters"), `${sc.waiters || 0}`],
      [t("sc.headroom"), `${sc.vram_headroom_mib || 0} MiB`],
    ].map(([k, v]) => `<dt>${k}</dt><dd>${v}</dd>`).join("");

    $("#storage-list").innerHTML = state.storage.length
      ? state.storage.map((a) => `<div class="row" style="justify-content:space-between;padding:5px 0">
          <span>${esc(a.name)}</span><span class="muted">${fmtBytes(a.bytes)}</span></div>`).join("")
      : `<div class="muted">—</div>`;
  }

  function drawGpuChart() {
    const canvas = $("#gpu-chart");
    if (!canvas) return;
    const samples = state.history || [];
    const dpr = window.devicePixelRatio || 1;
    const w = canvas.clientWidth || 400;
    const h = 64;
    canvas.width = Math.max(1, Math.round(w * dpr));
    canvas.height = Math.round(h * dpr);
    const ctx = canvas.getContext("2d");
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.clearRect(0, 0, w, h);
    if (samples.length < 2) {
      ctx.fillStyle = "#8b93a3";
      ctx.font = "11px sans-serif";
      ctx.fillText(t("ov.history"), 8, h / 2);
      return;
    }
    const total = (state.sys && state.sys.gpu && state.sys.gpu[0] && state.sys.gpu[0].memory_total_bytes) || 1;
    const util = samples.map((s) => {
      const d = s.devices && s.devices[0];
      return d && d.utilization_gpu_pct != null ? d.utilization_gpu_pct : 0;
    });
    const mem = samples.map((s) => {
      const d = s.devices && s.devices[0];
      return ((d && d.memory_used_bytes) || 0) / total * 100;
    });
    const plot = (series, color) => {
      ctx.beginPath();
      series.forEach((v, i) => {
        const x = 8 + ((w - 16) * i) / (series.length - 1);
        const y = h - 6 - ((h - 12) * Math.min(100, Math.max(0, v))) / 100;
        if (i === 0) ctx.moveTo(x, y); else ctx.lineTo(x, y);
      });
      ctx.strokeStyle = color;
      ctx.lineWidth = 1.6;
      ctx.stroke();
    };
    plot(util, "#4f8cff");
    plot(mem, "#2bd4a7");
  }

  function renderCPU() {
    const c = state.sys && state.sys.cpu;
    if (!c) return;
    $("#cpu-model").textContent = c.model || "";
    const usage = c.usage_pct || 0;
    $("#cpu-usage").textContent = usage.toFixed(1) + "%";
    $("#cpu-load").textContent = [c.load1, c.load5, c.load15].filter((v) => v != null).map((v) => v.toFixed(2)).join(" / ");
    $("#cpu-cores").textContent = `${c.cores || "?"} / ${c.threads || "?"}` + (c.mhz ? ` · ${Math.round(c.mhz)} MHz` : "");
    $("#cpu-bar").style.width = Math.min(100, usage) + "%";
    const cores = c.per_core_pct || [];
    $("#cpu-cores-list").innerHTML = cores.slice(0, 32).map((v, i) =>
      `<div class="core"><span>C${i}</span><div class="bar"><span style="width:${Math.min(100, v).toFixed(1)}%"></span></div><span>${v.toFixed(0)}%</span></div>`
    ).join("");

    const memTotal = c.mem_total_bytes || 1;
    const memUsed = c.mem_used_bytes || 0;
    $("#mem-text").textContent = `${fmtBytes(memUsed)} / ${fmtBytes(memTotal)}`;
    $("#mem-bar").style.width = Math.min(100, (memUsed / memTotal) * 100).toFixed(1) + "%";
    const swapTotal = c.swap_total_bytes || 0;
    const swapUsed = c.swap_used_bytes || 0;
    $("#swap-text").textContent = swapTotal ? `${fmtBytes(swapUsed)} / ${fmtBytes(swapTotal)}` : "—";
    $("#swap-bar").style.width = swapTotal ? Math.min(100, (swapUsed / swapTotal) * 100).toFixed(1) + "%" : "0%";
    drawCpuChart();
  }

  function drawCpuChart() {
    const canvas = $("#cpu-chart");
    if (!canvas) return;
    const samples = state.history || [];
    const dpr = window.devicePixelRatio || 1;
    const w = canvas.clientWidth || 400;
    const h = 48;
    canvas.width = Math.max(1, Math.round(w * dpr));
    canvas.height = Math.round(h * dpr);
    const ctx = canvas.getContext("2d");
    ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
    ctx.clearRect(0, 0, w, h);
    if (samples.length < 2) {
      ctx.fillStyle = "#8b93a3";
      ctx.font = "11px sans-serif";
      ctx.fillText(t("cpu.chart"), 8, h / 2);
      return;
    }
    const series = samples.map((s) => (s.cpu_usage_pct != null ? s.cpu_usage_pct : 0));
    ctx.beginPath();
    series.forEach((v, i) => {
      const x = 8 + ((w - 16) * i) / (series.length - 1);
      const y = h - 5 - ((h - 10) * Math.min(100, Math.max(0, v))) / 100;
      if (i === 0) ctx.moveTo(x, y); else ctx.lineTo(x, y);
    });
    ctx.strokeStyle = "#ffb020";
    ctx.lineWidth = 1.6;
    ctx.stroke();
  }

  function residentLabel(stateName) {
    return t("rs." + stateName) === "rs." + stateName ? stateName : t("rs." + stateName);
  }

  function modelStatus(m) {
    if (m.resident && m.resident !== "stopped") {
      if (m.resident === "busy") return [residentLabel("busy"), "warn"];
      return [residentLabel(m.resident), "ok"];
    }
    if (m.preload === "preloading") return [t("md.preloading"), "warn"];
    if (m.preload === "unloading") return [t("md.unloading"), "warn"];
    if (m.bundle_cached && m.weights_cached) return [t("common.ready"), "ok"];
    return [m.bundle_cached ? t("md.missingWeights") : t("md.missingBundle"), "bad"];
  }

  function renderModels() {
    const body = $("#models-body");
    $("#models-hint").textContent = `${state.models.length}`;
    if (!state.models.length) {
      body.innerHTML = `<tr><td colspan="8" class="muted">—</td></tr>`;
      return;
    }
    body.innerHTML = state.models.map((m) => {
      const [status, kind] = modelStatus(m);
      const busy = m.preload === "preloading" || m.preload === "unloading";
      let actions = "";
      if (busy) {
        actions = `<span class="muted">…</span>`;
      } else {
        const ready = m.bundle_cached && m.weights_cached;
        if (!ready || !m.resident || m.resident === "stopped") {
          actions += `<button class="mini" data-preload="${esc(m.model)}">${t("md.load")}</button>`;
        }
        if (m.resident && m.resident !== "stopped") {
          actions += `<button class="danger" data-unload="${esc(m.model)}">停止并卸载</button>`;
        } else if (m.bundle_cached || m.weights_cached) {
          actions += `<button class="mini" data-unload="${esc(m.model)}">卸载</button>`;
        }
        if (m.serve && canChat(m)) {
          actions += `<button class="mini" data-chat="${esc(m.model)}">对话</button>`;
        }
      }
      const ref = bundleRef(m);
      const meta = [ref, m.owned_by].filter(Boolean).map(esc).join(" · ");
      const rcBytes = m.runtime_cache_bytes || 0;
      const rcCap = m.runtime_cache_capacity_bytes || 0;
      let runtimeCache = "—";
      if (rcBytes || rcCap) {
        runtimeCache = fmtBytes(rcBytes);
        if (rcCap) runtimeCache += ` / ${fmtBytes(rcCap)}`;
        if (m.runtime_cache_over_capacity) {
          runtimeCache += ` <span class="badge warn">${esc(t("md.overCapacity"))}</span>`;
        }
      }
      return `<tr>
        <td class="ref">${esc(modelName(m))}${meta ? `<div class="muted mono small">${meta}</div>` : ""}</td>
        <td><span class="badge ${kind}">${esc(status)}</span>${m.active_requests ? ` <span class="muted">${m.active_requests}</span>` : ""}</td>
        <td>${m.bundle_cached ? `<span class="badge ok">${t("common.ready")}</span>` : `<span class="badge bad">${t("common.missing")}</span>`}</td>
        <td>${m.weights_cached ? `<span class="badge ok">${t("common.ready")}</span>` : `<span class="badge bad">${t("common.missing")}</span>`}</td>
        <td>${runtimeCache}</td>
        <td>${fmtBytes((m.bundle_bytes || 0) + (m.weights_bytes || 0) + rcBytes)}</td>
        <td class="muted small">${esc(capabilityText(m) || "—")}</td>
        <td style="text-align:right;white-space:nowrap">${actions}</td>
      </tr>`;
    }).join("");
    body.querySelectorAll("[data-preload]").forEach((b) => b.addEventListener("click", () => loadModel(b.dataset.preload)));
    body.querySelectorAll("[data-unload]").forEach((b) => b.addEventListener("click", () => unloadModel(b.dataset.unload)));
    body.querySelectorAll("[data-chat]").forEach((b) => b.addEventListener("click", () => { switchTab("chat"); $("#chat-model").value = b.dataset.chat; }));
  }

  function renderScheduler() {
    const sc = state.scheduler || {};
    const resident = sc.resident || [];
    $("#sched-hint").textContent = `${resident.length} ${t("sc.resident")}`;
    const box = $("#sched-resident");
    if (!resident.length) {
      box.innerHTML = `<div class="muted">${t("sc.empty")}</div>`;
    } else {
      box.innerHTML = resident.map((m) => `<div class="loaded-item">
        <div class="head">
          <div class="ref">${esc(m.model)}</div>
          <div class="actions">
            <span class="badge ${m.state === "busy" ? "warn" : "ok"}">${esc(residentLabel(m.state))}</span>
            ${m.active_requests ? `<span class="muted">${m.active_requests}</span>` : ""}
          </div>
        </div>
        <div class="meta">
          ${m.loaded_at ? `<span>${esc(new Date(m.loaded_at).toLocaleString())}</span>` : ""}
          ${m.endpoint ? `<span>${esc(m.endpoint)}</span>` : ""}
          ${m.pid ? `<span>PID ${m.pid}</span>` : ""}
          ${m.capabilities && m.capabilities.length ? `<span>${esc(m.capabilities.join(", "))}</span>` : ""}
        </div>
      </div>`).join("");
    }
    const queue = sc.queue || [];
    const reservations = sc.reservations || [];
    $("#sched-queue").innerHTML = [
      [t("sc.slots"), sc.slots && sc.slots.max ? `${sc.slots.used || 0} / ${sc.slots.max}` : `${(sc.slots && sc.slots.used) || 0} (∞)`],
      [t("sc.leases"), `${sc.active_leases || 0}`],
      [t("sc.waiters"), `${sc.waiters || 0}`],
      ["queue", `${queue.length}`],
      ["reservations", `${reservations.length}`],
      [t("sc.headroom"), `${sc.vram_headroom_mib || 0} MiB`],
    ].map(([k, v]) => `<dt>${k}</dt><dd>${v}</dd>`).join("");

    const idle = state.settings && state.settings.scheduler
      ? state.settings.scheduler.idle_stop_seconds
      : 600;
    const input = $("#idle-stop");
    if (input && document.activeElement !== input) input.value = idle;

    const reqs = sc.requirements || [];
    const body = $("#sched-body");
    body.innerHTML = reqs.length
      ? reqs.map((r) => {
          let place = t("sc.none");
          if (r.gpu_compatible) place = `${t("sc.gpu")}${r.gpus && r.gpus.length ? " " + r.gpus.join(",") : ""}`;
          else if (r.cpu_compatible) place = t("sc.cpu");
          return `<tr>
            <td class="ref">${esc(r.model)}</td>
            <td>${r.gpu_count || 1}</td>
            <td>${r.min_vram_mib ? r.min_vram_mib + " MiB" : "—"}</td>
            <td>${esc(place)}${r.cpu_admitted ? ` · ${t("sc.cpu")}` : ""}</td>
          </tr>`;
        }).join("")
      : `<tr><td colspan="4" class="muted">—</td></tr>`;
  }

  function renderChatModels() {
    const sel = $("#chat-model");
    const prev = sel.value;
    const chatModels = state.models.filter((m) => m.serve && canChat(m));
    sel.innerHTML = chatModels.length
      ? chatModels.map((m) => `<option value="${esc(m.model)}">${esc(modelName(m))}</option>`).join("")
      : `<option value="">${t("chat.none")}</option>`;
    if (prev && chatModels.some((m) => m.model === prev)) sel.value = prev;
  }

  function renderLogRefs() {
    const sel = $("#log-ref");
    const prev = sel.value;
    const models = state.models.map((m) => m.model);
    sel.innerHTML = models.map((r) => `<option value="${esc(r)}">${esc(r)}</option>`).join("");
    if (prev && models.includes(prev)) sel.value = prev;
  }

  function renderAbout() {
    if (!state.sys) return;
    const s = state.sys;
    $("#about-info").innerHTML = [
      ["FlashServer", esc(s.version)],
      [t("ov.os"), `${esc(s.os)}/${esc(s.arch)}`],
      ["CPU", esc(s.cpu && s.cpu.model ? s.cpu.model : "—") + (s.cpu ? ` · ${s.cpu.cores || "?"}/${s.cpu.threads || "?"}` : "")],
      [t("cpu.mem"), s.cpu ? `${fmtBytes(s.cpu.mem_used_bytes || 0)} / ${fmtBytes(s.cpu.mem_total_bytes || 0)}` : "—"],
      [t("ov.host"), esc(s.hostname || "—")],
      [t("ov.kernel"), esc(s.kernel || "—")],
      [t("ov.driver"), esc(s.driver_version || "—")],
      ["CUDA", esc(s.cuda_version || "—") + (s.cuda_tag ? " / " + esc(s.cuda_tag) : "")],
      ["SM / torch", (s.sm ? "sm" + esc(s.sm) : "—") + (s.torch_index ? " / " + esc(s.torch_index) : "")],
      [t("ov.uptime"), fmtUptime(s.uptime_seconds)],
      [t("ab.auth"), s.auth ? t("ab.authOn") : t("ab.authOff")],
      [t("ab.autostart"), esc(s.autostart || "unknown")],
    ].map(([k, v]) => `<dt>${k}</dt><dd>${v}</dd>`).join("");
  }

  function switchTab(name) {
    state.tab = name;
    document.querySelectorAll(".tab").forEach((b) => b.classList.toggle("active", b.dataset.tab === name));
    document.querySelectorAll(".panel").forEach((p) => p.classList.toggle("active", p.id === "panel-" + name));
    if (name === "logs") refreshLogs();
  }

  async function loadModel(refStr) {
    if (!refStr) refStr = $("#load-ref").value.trim();
    if (!refStr) return;
    const jobBox = $("#load-job");
    jobBox.classList.remove("hidden");
    jobBox.innerHTML = `<span class="spinner"></span>${t("toast.loading")} <span class="ref">${esc(refStr)}</span>`;
    $("#btn-load").disabled = true;
    try {
      const res = await api("/api/v1/models/preload", { method: "POST", body: JSON.stringify({ model: refStr }) });
      if (!res.ok) throw new Error(await readError(res));
      const job = await res.json();
      if (job.job_id) {
        await pollJob(job.job_id, job.model || refStr);
      } else {
        jobBox.innerHTML = `<span style="color:var(--accent-2)">✓</span> ${t("toast.loaded")} <span class="ref">${esc(job.model || refStr)}</span>`;
        toast(t("toast.loaded") + ": " + (job.model || refStr), "ok");
        setTimeout(() => jobBox.classList.add("hidden"), 4000);
      }
      await refresh();
    } catch (err) {
      jobBox.innerHTML = `<span style="color:var(--danger)">${esc(err.message)}</span>`;
      toast(t("toast.failed") + ": " + err.message, "err");
    } finally {
      $("#btn-load").disabled = false;
    }
  }

  async function pollJob(id, refStr) {
    const jobBox = $("#load-job");
    for (let i = 0; i < 3600; i++) {
      const res = await api("/api/v1/jobs/" + encodeURIComponent(id));
      if (!res.ok) throw new Error(await readError(res));
      const job = await res.json();
      const last = (job.events || []).slice(-1)[0];
      if (job.state === "done") {
        jobBox.innerHTML = `<span style="color:var(--accent-2)">✓</span> ${t("toast.loaded")} <span class="ref">${esc(refStr)}</span>`;
        toast(t("toast.loaded") + ": " + refStr, "ok");
        setTimeout(() => jobBox.classList.add("hidden"), 4000);
        return;
      }
      if (job.state === "canceled") {
        jobBox.innerHTML = `<span style="color:var(--accent-2)">✓</span> ${t("toast.canceled")} <span class="ref">${esc(refStr)}</span>`;
        toast(t("toast.canceled") + ": " + refStr, "ok");
        setTimeout(() => jobBox.classList.add("hidden"), 4000);
        return;
      }
      if (job.state === "failed") throw new Error(job.error || "load failed");
      jobBox.innerHTML = `<span class="spinner"></span>${t("toast.loading")} <span class="ref">${esc(refStr)}</span>` +
        (last ? `<div class="muted" style="margin-top:6px">${esc(last.phase)} ${esc(last.message || "")}</div>` : "");
      await new Promise((r) => setTimeout(r, 800));
    }
    throw new Error("load timed out");
  }

  async function unloadModel(refStr) {
    const ok = confirm(
      state.lang === "zh"
        ? `停止（如已启动）并删除 ${refStr} 的 Bundle、权重、运行时和缓存记录？`
        : `Stop (if resident) and delete ${refStr}'s bundle, weights, runtime, and cache records?`
    );
    if (!ok) return;
    try {
      const res = await api("/api/v1/models/unload", {
        method: "POST",
        body: JSON.stringify({ model: refStr, force: true }),
      });
      if (!res.ok) throw new Error(await readError(res));
      toast(t("toast.unloaded") + ": " + refStr, "ok");
      await refresh();
    } catch (err) {
      toast(t("toast.failed") + ": " + err.message, "err");
    }
  }

  async function readError(res) {
    try {
      const j = await res.json();
      return j.error || j.detail || JSON.stringify(j);
    } catch {
      return (await res.text()) || `HTTP ${res.status}`;
    }
  }

  async function sendChat() {
    const refStr = $("#chat-model").value;
    const text = $("#chat-text").value.trim();
    if (!text) return;
    if (!refStr) { toast(t("chat.none"), "err"); return; }
    const log = $("#chat-log");
    const user = document.createElement("div");
    user.className = "msg user";
    user.textContent = text;
    log.appendChild(user);
    $("#chat-text").value = "";
    const bot = document.createElement("div");
    bot.className = "msg assistant";
    bot.textContent = "";
    log.appendChild(bot);
    log.scrollTop = log.scrollHeight;
    $("#btn-send").disabled = true;
    try {
      const body = {
        model: refStr,
        messages: [{ role: "user", content: text }],
        max_tokens: Number($("#chat-max-tokens").value) || 128,
        temperature: Number($("#chat-temp").value) || 0,
        stream: true,
      };
      const res = await api("/v1/chat/completions", { method: "POST", body: JSON.stringify(body) });
      if (!res.ok) throw new Error(await readError(res));
      const reader = res.body.getReader();
      const dec = new TextDecoder();
      let buf = "";
      while (true) {
        const { value, done } = await reader.read();
        if (done) break;
        buf += dec.decode(value, { stream: true });
        const lines = buf.split("\n");
        buf = lines.pop();
        for (const line of lines) {
          const s = line.trim();
          if (!s.startsWith("data:")) continue;
          const payload = s.slice(5).trim();
          if (payload === "[DONE]") continue;
          try {
            const j = JSON.parse(payload);
            const delta = j.choices && j.choices[0] && (j.choices[0].delta || j.choices[0].message);
            if (delta && delta.content) {
              bot.textContent += delta.content;
              log.scrollTop = log.scrollHeight;
            }
          } catch { /* ignore keep-alives */ }
        }
      }
      if (!bot.textContent) bot.textContent = "(empty response)";
    } catch (err) {
      bot.className = "msg error";
      bot.textContent = err.message;
    } finally {
      $("#btn-send").disabled = false;
    }
  }

  async function saveIdleStop() {
    const value = Number($("#idle-stop").value);
    if (!Number.isInteger(value) || value < 0) {
      toast(t("sc.idleHint"), "err");
      return;
    }
    try {
      const res = await api("/api/v1/settings", {
        method: "PATCH",
        body: JSON.stringify({ scheduler: { idle_stop_seconds: value } }),
      });
      if (!res.ok) throw new Error(await readError(res));
      const settings = await res.json();
      state.settings = settings;
      toast(t("sc.idleSaved"), "ok");
      await refresh();
    } catch (err) {
      toast(t("toast.failed") + ": " + err.message, "err");
    }
  }

  let logTimer = null;
  async function refreshLogs() {
    if (state.tab !== "logs") return;
    const kind = $("#log-kind").value;
    const ref = $("#log-ref").value;
    const q = new URLSearchParams({ kind, lines: "300" });
    if (kind === "model" && ref) q.set("model", ref);
    try {
      const res = await api("/api/v1/logs?" + q.toString());
      if (!res.ok) throw new Error(await readError(res));
      const j = await res.json();
      const view = $("#log-view");
      view.textContent = (j.lines || []).join("\n");
      view.scrollTop = view.scrollHeight;
    } catch (err) {
      $("#log-view").textContent = String(err.message);
    }
  }

  function bind() {
    $("#tabs").addEventListener("click", (e) => {
      const b = e.target.closest(".tab");
      if (b) switchTab(b.dataset.tab);
    });
    $("#btn-refresh").addEventListener("click", refresh);
    $("#btn-lang").addEventListener("click", () => {
      state.lang = state.lang === "zh" ? "en" : "zh";
      localStorage.setItem("fs.lang", state.lang);
      applyLang();
    });
    $("#btn-load").addEventListener("click", () => loadModel());
    $("#load-ref").addEventListener("keydown", (e) => { if (e.key === "Enter") loadModel(); });
    $("#btn-send").addEventListener("click", sendChat);
    $("#chat-text").addEventListener("keydown", (e) => {
      if (e.key === "Enter" && !e.shiftKey) { e.preventDefault(); sendChat(); }
    });
    $("#log-kind").addEventListener("change", () => {
      $("#log-ref").classList.toggle("hidden", $("#log-kind").value !== "model");
      refreshLogs();
    });
    $("#log-ref").addEventListener("change", refreshLogs);
    $("#btn-save-idle").addEventListener("click", saveIdleStop);
    logTimer = setInterval(() => {
      if ($("#log-auto").checked) refreshLogs();
    }, 2000);
  }

  bind();
  applyLang();
  refresh();
  setInterval(() => {
    if (!document.hidden && ["overview", "models", "scheduler", "chat", "about"].includes(state.tab)) refresh();
  }, 3000);
})();
