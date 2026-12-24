// P1 remote-web-prd §3.6/红线1/红线2/红线4(GWT-R9/R10/R11/R12); 视觉对齐已批 demo。
// 纯静态无依赖; fetch+ReadableStream 读 NDJSON(带 Authorization 头); 读数直取随帧派生值不重算;
// 离线=帧龄>2×interval 置灰显式过期; 粘滞轴按主机/盘/模式隔离, 从已下发序列折叠。
// 结构重建只在 host/tab/选择变化时发生; 每帧只 patch [data-f] 文本 + 重画 canvas(M4)。
'use strict';
const $ = (s) => document.querySelector(s);
const $$ = (s) => Array.from(document.querySelectorAll(s));
const PROTO = 1;
const LS_KEY = 'decktop.hosts';
const KBf = 1024, MBf = KBf * 1024, GBf = MBf * 1024;
const MONO = 'ui-monospace, "JetBrains Mono", "Cascadia Mono", Consolas, monospace';

// ---------- 格式化(– ≠ 0, U4) ----------
function fmtRate(v) {
  if (v == null || isNaN(v)) return '–';
  if (v < KBf) return Math.round(v) + ' B/s';
  if (v < MBf) return (v / KBf).toFixed(1) + ' KB/s';
  if (v < GBf) return (v / MBf).toFixed(1) + ' MB/s';
  return (v / GBf).toFixed(1) + ' GB/s';
}
function rateUnit(top) {
  if (top >= GBf) return { scale: GBf, unit: 'GB/s' };
  if (top >= MBf) return { scale: MBf, unit: 'MB/s' };
  if (top >= KBf) return { scale: KBf, unit: 'KB/s' };
  return { scale: 1, unit: 'B/s' };
}
function fmtShortRate(v) {
  if (v == null || isNaN(v)) return '–';
  if (v >= MBf) return (v / MBf).toFixed(v / MBf >= 10 ? 0 : 1) + 'M';
  if (v >= KBf) return Math.round(v / KBf) + 'K';
  return Math.round(v) + 'B';
}
function axisNum(v) { return v >= 100 ? v.toFixed(0) : v >= 10 ? v.toFixed(1) : v.toFixed(2); }
function fmtDash(v) { return v == null || isNaN(v) ? '–' : fmtRate(v); }
function fmtN(v, unit, d) {
  if (v == null || isNaN(v)) return '–';
  return v.toFixed(d == null ? 1 : d) + (unit || '');
}
function fmtKB(kb) {
  if (kb == null || isNaN(kb)) return '–';
  const gb = kb / 1048576;
  if (gb >= 1) return gb.toFixed(1) + ' GB';
  return (kb / 1024).toFixed(0) + ' MB';
}
function fmtWinShort(sec) { // 角标: "最近2分钟"(C 动态换算)
  if (sec >= 60) return Math.round(sec / 60) + '分钟';
  return Math.round(sec) + '秒';
}
function fmtWinMin(sec) { // 峰标签短格式: "2min峰"/"10min峰"/"5s峰"(M2)
  if (sec >= 60) return Math.round(sec / 60) + 'min';
  return Math.round(sec) + 's';
}
function fmtUp(s) {
  s = Math.floor(s || 0);
  const d = Math.floor(s / 86400), h = Math.floor(s % 86400 / 3600), m = Math.floor(s % 3600 / 60);
  return (d ? d + '天' : '') + h + '小时' + m + '分';
}
function hexA(hex, a) {
  const n = parseInt(hex.slice(1), 16);
  return `rgba(${(n >> 16) & 255},${(n >> 8) & 255},${n & 255},${a})`;
}
function esc(s) { return String(s == null ? '' : s).replace(/[&<>"]/g, (m) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[m])); }

// ---------- 主机客户端 ----------
class Host {
  constructor(cfg, isCur) {
    this.addr = normAddr(cfg.addr);
    this.name = cfg.name || this.addr;
    this.token = cfg.token || '';
    this.isCur = !!isCur;
    this.frame = null;
    this.status = 'connecting';
    this.lastAt = 0; this.offSince = 0;
    this.stop = false; this.running = false;
    this.axes = {}; // 粘滞轴: key=io:盘:模式 等, 按主机独立(红线2)
    this.sel = 0; this.mode = 0; this.tab = 'ov'; this.iface = 0;
    this.subs = [];
  }
  onStart(cb) { this.subs.push(cb); }
  notify() { for (const f of this.subs) f(this); }
  headers() { const h = {}; if (this.token) h['Authorization'] = 'Bearer ' + this.token; return h; }

  async start() { this.stop = false; this.loop(); setInterval(() => this.watchdog(), 250); }
  // auth 失败后循环会退出(不再反复打 401); 补 token 后调用此方法重新拉起。
  restart() { if (!this.running) this.loop(); }
  close() { this.stop = true; }

  async loop() {
    this.running = true;
    let back = 1000;
    try {
      while (!this.stop) {
        try { await this.stream(); back = 1000; }
        catch (e) {
          if (this.stop) return;
          if (e && e.auth) {
            // 鉴权失败: 停自动重试(不刷屏/不刷 401 控制台), 等用户补 token 后 restart。
            this.status = 'auth'; this.offSince = Date.now(); this.notify();
            return;
          }
          if (this.status !== 'auth') {
            this.status = this.frame ? 'offline' : 'connecting';
            if (!this.offSince) this.offSince = Date.now();
          }
        }
        for (let t = 0; t < back && !this.stop; t += 250) await sleep(250);
        back = Math.min(back * 2, 30000);
      }
    } finally { this.running = false; }
  }

  async stream() {
    const r = await fetch(this.addr + '/api/v1/stream', { headers: this.headers() });
    if (r.status === 401 || r.status === 403) { const e = new Error('auth'); e.auth = true; throw e; }
    if (!r.ok) throw new Error('http ' + r.status);
    const rd = r.body.getReader(), dec = new TextDecoder();
    let buf = '';
    for (;;) {
      const { value, done } = await rd.read();
      if (done) break;
      buf += dec.decode(value, { stream: true });
      let i;
      while ((i = buf.indexOf('\n')) >= 0) {
        const line = buf.slice(0, i).trim(); buf = buf.slice(i + 1);
        if (line) this.apply(JSON.parse(line));
      }
    }
    throw new Error('eof');
  }

  watchdog() {
    if (this.stop || !this.frame) return;
    const iv = (this.frame.interval_ms || 1000);
    const age = Date.now() - this.lastAt;
    if (this.status === 'live' && age > 2 * iv) {
      this.status = 'offline'; this.offSince = Date.now(); this.notify();
    } else if (this.status === 'offline') this.notify();
  }

  // apply 合并帧: B2 修正——只有"历史序列"类数组 append; 其余数组(disks/ifaces/states/
  // per/load/procs)整体替换; gpu hist_* 只 push; 磁盘/网卡按名保留各自序列环(上限 history_size)。
  apply(f) {
    if (f.proto !== PROTO) { this.status = 'proto'; this.notify(); return; }
    this.lastAt = Date.now();
    if (this.status !== 'live') {
      this.status = 'live'; this.offSince = 0;
      for (const k of Object.keys(this.axes)) delete this.axes[k]; // 重连=新上下文: 轴清零
    }
    if (f.host && f.host.name) this.name = f.host.name; // M3: 主机名取 agent 上报
    if (!this.frame || f.full) { this.frame = f; this.notify(); return; }
    const cur = this.frame, N = f.history_size || 120;
    const push = (arr, v) => { arr.push(v); while (arr.length > N) arr.shift(); };
    if (cur.host && f.host) Object.assign(cur.host, f.host);
    ['interval_ms', 'window_sec', 'history_size'].forEach((k) => { if (f[k] != null) cur[k] = f[k]; });

    // 标量覆盖(跳过数组与嵌套对象, 它们单独处理)
    const scalars = (dst, src, skip) => {
      if (!dst || !src) return;
      for (const k of Object.keys(src)) {
        if (skip && skip.indexOf(k) >= 0) continue;
        const v = src[k];
        if (v == null || typeof v === 'object') continue;
        dst[k] = v;
      }
    };

    // cpu: 标量覆盖; hist push; per/load/procs 整体替换
    if (f.cpu && cur.cpu) {
      scalars(cur.cpu, f.cpu, ['hist', 'per', 'load', 'procs']);
      if (f.cpu.hist && f.cpu.hist.length) for (const x of f.cpu.hist) push(cur.cpu.hist, x);
      if (f.cpu.per) cur.cpu.per = f.cpu.per;
      if (f.cpu.load) cur.cpu.load = f.cpu.load;
      if (f.cpu.procs) cur.cpu.procs = f.cpu.procs;
    }
    // mem: 标量覆盖; hist push; procs 整体替换
    if (f.mem && cur.mem) {
      scalars(cur.mem, f.mem, ['hist', 'procs']);
      if (f.mem.hist && f.mem.hist.length) for (const x of f.mem.hist) push(cur.mem.hist, x);
      if (f.mem.procs) cur.mem.procs = f.mem.procs;
    }
    // disk: 标量覆盖; disks 按名合并(标量覆盖 + busy_hist push + rate_pts append)
    if (f.disk && cur.disk) {
      scalars(cur.disk, f.disk, ['disks']);
      if (f.disk.disks) {
        cur.disk.disks = cur.disk.disks || [];
        for (const dw of f.disk.disks) {
          let t = cur.disk.disks.find((x) => x.name === dw.name);
          if (!t) { cur.disk.disks.push(dw); continue; }
          scalars(t, dw, ['busy_hist', 'rate_pts']);
          if (dw.deriv) t.deriv = dw.deriv;
          if (dw.busy_hist && dw.busy_hist.length) {
            t.busy_hist = t.busy_hist || [];
            for (const x of dw.busy_hist) push(t.busy_hist, x);
          }
          if (dw.rate_pts && dw.rate_pts.length) {
            t.rate_pts = (t.rate_pts || []).concat(dw.rate_pts);
            while (t.rate_pts.length > N) t.rate_pts.shift();
          }
        }
      }
    }
    // net: 标量覆盖; ifaces 按名合并(rx/tx pts append)
    if (f.net && cur.net) {
      scalars(cur.net, f.net, ['ifaces']);
      if (f.net.ifaces) {
        cur.net.ifaces = cur.net.ifaces || [];
        for (const iw of f.net.ifaces) {
          let t = cur.net.ifaces.find((x) => x.name === iw.name);
          if (!t) { cur.net.ifaces.push(iw); continue; }
          scalars(t, iw, ['rx_pts', 'tx_pts']);
          if (iw.deriv) t.deriv = iw.deriv;
          if (iw.rx_pts && iw.rx_pts.length) {
            t.rx_pts = (t.rx_pts || []).concat(iw.rx_pts);
            while (t.rx_pts.length > N) t.rx_pts.shift();
          }
          if (iw.tx_pts && iw.tx_pts.length) {
            t.tx_pts = (t.tx_pts || []).concat(iw.tx_pts);
            while (t.tx_pts.length > N) t.tx_pts.shift();
          }
        }
      }
    }
    // gpu: 标量覆盖; states/procs 整体替换; hist_u/hist_m/hist_p 按卡 push(只 push, 不再整体替换)
    if (f.gpu && cur.gpu) {
      scalars(cur.gpu, f.gpu, ['states', 'hist_u', 'hist_m', 'hist_p', 'procs']);
      if (f.gpu.states) cur.gpu.states = f.gpu.states;
      if (f.gpu.procs) cur.gpu.procs = f.gpu.procs;
      for (const k of ['hist_u', 'hist_m', 'hist_p']) {
        const src = f.gpu[k];
        if (!src) continue;
        cur.gpu[k] = cur.gpu[k] || {};
        for (const idx of Object.keys(src)) {
          const arr = cur.gpu[k][idx] || (cur.gpu[k][idx] = []);
          for (const x of src[idx]) push(arr, x);
        }
      }
    }
    this.notify();
  }

  offSec() { return this.offSince ? (Date.now() - this.offSince) / 1000 : 0; }
  winSec() { return this.frame ? this.frame.window_sec : 120; }
}
function sleep(ms) { return new Promise((r) => setTimeout(r, ms)); }
function normAddr(a) {
  a = (a || '').trim();
  if (!a) return '';
  let scheme = 'http', rest = a;
  const i = a.indexOf('://');
  if (i >= 0) { scheme = a.slice(0, i); rest = a.slice(i + 3); }
  const j = rest.indexOf('/');
  if (j >= 0) rest = rest.slice(0, j);
  if (!rest.startsWith('[') && rest.indexOf(':') < 0) rest += ':7575';
  return scheme + '://' + rest;
}

// ---------- 全局状态 ----------
const hosts = [];
let detailHost = null;
window.__hosts = hosts; // QA 探针(只读观测)

function loadRemotes() {
  try { return JSON.parse(localStorage.getItem(LS_KEY)) || []; } catch (e) { return []; }
}
function saveRemotes() {
  localStorage.setItem(LS_KEY, JSON.stringify(hosts.filter((h) => !h.isCur)
    .map((h) => ({ addr: h.addr, name: h.name, token: h.token }))));
}

// ---------- 画图(demo 同款: 平滑圆角+渐变填充+端点辉光) ----------
function drawChart(cv, o) {
  if (!cv) return;
  const dpr = Math.min(2, window.devicePixelRatio || 1);
  const rect = cv.getBoundingClientRect();
  const W = Math.max(240, Math.round(rect.width)), H = Math.max(80, Math.round(rect.height));
  cv.width = Math.round(W * dpr); cv.height = Math.round(H * dpr);
  const ctx = cv.getContext('2d');
  ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
  ctx.clearRect(0, 0, W, H);
  const pad = o.pad || { l: 56, r: 16, t: 22, b: 22 };
  const pw = W - pad.l - pad.r, ph = H - pad.t - pad.b;
  const yMax = o.yMax > 0 ? o.yMax : 1;
  const yFmt = o.yFmt || ((v) => String(Math.round(v)));
  const yTicks = o.yTicks || 5;
  ctx.font = '11px ' + MONO; ctx.textBaseline = 'middle';
  for (let i = 0; i <= yTicks; i++) {
    const y = pad.t + ph * (1 - i / yTicks);
    ctx.strokeStyle = i === 0 ? 'rgba(148,163,184,.28)' : 'rgba(148,163,184,.10)';
    ctx.lineWidth = 1;
    ctx.beginPath(); ctx.moveTo(pad.l, y + 0.5); ctx.lineTo(W - pad.r, y + 0.5); ctx.stroke();
    ctx.fillStyle = '#5d6d84'; ctx.textAlign = 'right';
    ctx.fillText(yFmt(yMax * i / yTicks), pad.l - 10, y);
  }
  const wSec = o.winSec || 120;
  ctx.fillStyle = '#5d6d84'; ctx.textAlign = 'center'; ctx.textBaseline = 'top';
  [[0, fmtWinShort(wSec) + '前'], [0.5, fmtWinShort(wSec / 2) + '前'], [1, '现在']].forEach(([p, t]) => {
    const x = pad.l + pw * p;
    ctx.fillText(t, Math.min(Math.max(x, pad.l + 24), W - pad.r - 24), pad.t + ph + 8);
  });
  const series = o.series;
  const n = series[0].values.length;
  if (!n) return;
  const X = (i) => pad.l + (pw * i) / Math.max(1, n - 1);
  const Y = (v) => pad.t + ph * (1 - Math.min(Math.max(v / yMax, 0), 1));
  for (const s of series) {
    const vals = s.values;
    ctx.beginPath();
    ctx.moveTo(X(0), Y(vals[0]));
    for (let i = 1; i < n; i++) {
      const xc = (X(i - 1) + X(i)) / 2, yc = (Y(vals[i - 1]) + Y(vals[i])) / 2;
      ctx.quadraticCurveTo(X(i - 1), Y(vals[i - 1]), xc, yc);
    }
    ctx.lineTo(X(n - 1), Y(vals[n - 1]));
    ctx.lineWidth = s.width || 2; ctx.strokeStyle = s.color;
    ctx.lineJoin = 'round'; ctx.lineCap = 'round'; ctx.stroke();
    if (s.fill) {
      ctx.lineTo(X(n - 1), pad.t + ph); ctx.lineTo(X(0), pad.t + ph); ctx.closePath();
      const g = ctx.createLinearGradient(0, pad.t, 0, pad.t + ph);
      g.addColorStop(0, hexA(s.color, 0.26)); g.addColorStop(1, hexA(s.color, 0));
      ctx.fillStyle = g; ctx.fill();
    }
    const lx = X(n - 1), ly = Y(vals[n - 1]);
    ctx.beginPath(); ctx.arc(lx, ly, 6, 0, Math.PI * 2); ctx.fillStyle = hexA(s.color, 0.18); ctx.fill();
    ctx.beginPath(); ctx.arc(lx, ly, 2.6, 0, Math.PI * 2); ctx.fillStyle = s.color; ctx.fill();
  }
}
function sparkSVG(valsRaw, color) {
  const vals = (valsRaw || []).filter((v) => v != null && !isNaN(v));
  if (!vals.length) return '';
  const w = 300, h = 36;
  const mx = Math.max(...vals, 1e-9), mn = Math.min(...vals, 0);
  const pts = vals.map((v, i) => [(i / ((vals.length - 1) || 1)) * w, h - 3 - ((v - mn) / ((mx - mn) || 1)) * (h - 8)]);
  const d = pts.map((p, i) => (i ? 'L' : 'M') + p[0].toFixed(1) + ' ' + p[1].toFixed(1)).join(' ');
  return `<svg viewBox="0 0 ${w} ${h}" preserveAspectRatio="none"><path d="${d}" fill="none" stroke="${color}" stroke-width="1.6" stroke-linejoin="round" stroke-linecap="round"/></svg>`;
}
// CSP 禁内联 style: data-w(一次性/每帧) 经 CSSOM 设置。
function applyWidths(root) {
  (root || document).querySelectorAll('[data-w]').forEach((el) => {
    const v = el.dataset.w; el.style.width = (v === undefined || v === '' || v === 'null') ? '0%' : (String(v).match(/%$/) ? v : v + '%');
  });
}

// ---------- 卡片墙(demo host-card 版式) ----------
function stCls(h) {
  if (h.status === 'live') return 'live';
  if (h.status === 'offline' || h.status === 'auth' || h.status === 'proto') return 'stale';
  return 'live';
}
function stText(h) {
  switch (h.status) {
    case 'live': return '● 在线';
    case 'offline': {
      if (h.offSec() > h.winSec()) return '◌ 快照已超出窗口';
      const s = h.offSec();
      return '◌ 离线 · 过期 ' + (s < 120 ? Math.floor(s) + ' 秒' : Math.floor(s / 60) + ' 分钟');
    }
    case 'auth': return '⚠ 鉴权失败(点卡补 token)';
    case 'proto': return '⚠ 协议不符';
    default: return '… 连接中';
  }
}
function fleetCardHTML(h) {
  // 红线1: 离线/鉴权失败/协议不符 都保留最后快照但置灰+显式标注, 不当实时。
  const offline = h.status === 'offline' || ((h.status === 'auth' || h.status === 'proto') && !!h.frame);
  const f = h.frame;
  const cpu = f && f.cpu ? Math.round(f.cpu.usage) : null;
  const memPct = f && f.mem ? Math.round(f.mem.used_pct) : null;
  const memTxt = f && f.mem ? fmtKB((f.mem.used_kb > 0 ? f.mem.used_kb : (f.mem.total_kb - f.mem.avail_kb))) + ' / ' + fmtKB(f.mem.total_kb) : '–';
  const disks = f && f.disk && f.disk.disks ? f.disk.disks : [];
  const busyMax = disks.length ? Math.round(Math.max(...disks.map((d) => d.busy_pct || 0))) : null;
  const ups = f && f.net ? f.net.ifaces.filter((i) => !i.down) : [];
  // M1: 无 frame / 无网卡 → –, 不显示 0B(U4)。
  const hasNet = !!(f && f.net && ups.length);
  const nd = hasNet ? ups.reduce((a, i) => a + i.r_bps, 0) : null;
  const nu = hasNet ? ups.reduce((a, i) => a + i.t_bps, 0) : null;
  const g0 = f && f.gpu && f.gpu.states && f.gpu.states.length ? f.gpu.states[0] : null;
  const gpuTxt = g0 ? `GPU ${Math.round(g0.util)}% · ${g0.power != null ? Math.round(g0.power) + 'W' : '–'} · ${esc(g0.name)}` : 'GPU –（无 nvidia-smi）';
  const staleSec = Math.floor(h.offSec());
  return `<article class="host-card ${offline ? 'offline' : ''}" data-addr="${esc(h.addr)}">
    <div class="hc-top">
      <div class="hc-name">
        <i class="dot ${offline ? 'off' : h.status === 'live' ? 'on' : 'off'}"></i>
        <span class="mono">${esc(h.name)}</span>
        ${f ? `<span class="os-tag">${esc(f.host.os)}/${esc(f.host.arch)}</span>` : ''}
        ${h.isCur ? '<span class="local-tag">本机</span>' : ''}
        ${!h.isCur ? '<button class="del-card" data-del="' + esc(h.addr) + '" type="button">移除</button>' : ''}
      </div>
      <span class="status ${stCls(h)}">${stText(h)}</span>
    </div>
    <div class="hc-addr mono">${esc(h.addr)}${offline ? ' · 最后快照' : ' · 只读流'}</div>
    ${offline ? `<div class="hc-stale-note">${h.status === 'offline' ? '已过期' : (h.status === 'auth' ? '鉴权失败' : '协议不符')}${h.offSince ? ' · 最后快照 ' + (staleSec >= 60 ? Math.floor(staleSec / 60) + ' 分钟' : staleSec + ' 秒') + '前' : ''} —— 保留但显式标注，不当作实时数据</div>` : ''}
    <div class="hc-metrics">
      <div class="hm"><div class="hm-l">CPU</div><div class="hm-v">${cpu == null ? '–' : cpu + '%'}</div><div class="bar"><i class="c-cyan" data-w="${cpu == null ? '' : cpu}"></i></div></div>
      <div class="hm"><div class="hm-l">内存</div><div class="hm-v">${memPct == null ? '–' : memPct + '%'}</div><div class="bar"><i class="c-violet" data-w="${memPct == null ? '' : memPct}"></i></div></div>
      <div class="hm"><div class="hm-l">磁盘 · 最热</div><div class="hm-v">${busyMax == null ? '–' : busyMax + '%'}</div><div class="bar"><i class="c-amber" data-w="${busyMax == null ? '' : busyMax}"></i></div></div>
      <div class="hm"><div class="hm-l">网络</div><div class="hm-v fs12">↓${fmtShortRate(nd)} ↑${fmtShortRate(nu)}</div><div class="tiny mono">${memTxt}</div></div>
    </div>
    <div class="hc-spark">${sparkSVG(f && f.cpu ? f.cpu.hist : [], offline ? '#7c8ba1' : '#22d3ee')}</div>
    <div class="hc-foot"><span class="hc-gpu">${gpuTxt}</span><span class="go">进入详情 →</span></div>
  </article>`;
}
function renderWall() {
  $('#wall').innerHTML = hosts.map(fleetCardHTML).join('');
  applyWidths($('#wall'));
  const online = hosts.filter((h) => h.status === 'live').length;
  const off = hosts.filter((h) => h.status === 'offline' || h.status === 'auth' || h.status === 'proto').length;
  $('#fleetMeta').innerHTML =
    `<span class="chip"><i class="dot on"></i>在线 ${online}</span>` +
    (off ? `<span class="chip"><i class="dot off"></i>离线/鉴权 ${off}</span>` : '') +
    `<span class="chip ghost">只读 NDJSON 流</span><span class="chip ghost">首帧全量 + 增量</span>`;
}
// 事件委托挂一次(#wall 每秒重建, 不随重建重绑)。
$('#wall').addEventListener('click', (e) => {
  const del = e.target.closest('[data-del]');
  if (del) {
    const h = hosts.find((x) => x.addr === del.dataset.del);
    if (h) { h.close(); hosts.splice(hosts.indexOf(h), 1); saveRemotes(); renderWall(); }
    return;
  }
  const card = e.target.closest('.host-card');
  if (!card) return;
  const h = hosts.find((x) => x.addr === card.dataset.addr);
  if (!h) return;
  if (h.status === 'auth') { promptToken(h); return; }
  openDetail(h);
});

// ---------- 详情页 ----------
const TABS = [['ov', '概览'], ['cpu', 'CPU'], ['mem', '内存'], ['io', '磁盘 IO'], ['net', '网络'], ['gpu', 'GPU']];
function openDetail(h) {
  detailHost = h;
  $('#wallSec').classList.remove('active');
  $('#wallSec').classList.add('hidden');
  $('#detailSec').classList.remove('hidden');
  $('#detailSec').classList.add('active'); // B1: .sec 须带 .active 才 display:block
  $('#tbTitle').textContent = h.name + ' · 详情';
  renderDetail();
}
function backToWall() {
  detailHost = null;
  $('#detailSec').classList.remove('active');
  $('#detailSec').classList.add('hidden');
  $('#wallSec').classList.remove('hidden');
  $('#wallSec').classList.add('active');
  $('#tbTitle').textContent = '主机总览';
  renderWall();
}
function detailStatHTML(h) {
  const offline = h.status === 'offline' || ((h.status === 'auth' || h.status === 'proto') && !!h.frame);
  if (h.status === 'live') return `<span class="status live"><i class="dot on"></i>在线 · ${h.isCur ? '本地采样' : '远程流 ' + esc(h.addr)}</span>`;
  if (h.status === 'auth') return '<span class="status stale">⚠ 鉴权失败</span>';
  if (h.status === 'proto') return '<span class="status stale">⚠ 协议不符</span>';
  if (h.status === 'offline') return `<span class="status stale">◌ 离线 · 已过期 ${Math.floor(h.offSec())} 秒 · 仅最后快照</span>`;
  return '<span class="status stale">… 连接中</span>';
}
// renderDetail 重建结构(仅 host/tab/选择变化时调用); 每帧走 refreshDetail。
function renderDetail() {
  const h = detailHost;
  if (!h) return;
  $('#detailTop').innerHTML = `
    <div class="detail-top">
      <div class="detail-row">
        <button class="btn" id="backBtn" type="button">← 主机总览</button>
        <span class="mono dtname">${esc(h.name)}</span>
        ${h.frame ? `<span class="os-tag">${esc(h.frame.host.os)}/${esc(h.frame.host.arch)}</span>` : ''}
        ${h.isCur ? '<span class="local-tag">本机</span>' : ''}
        <span id="dstat">${detailStatHTML(h)}</span>
      </div>
      <div class="detail-tabs">
        <div class="seg tabs">${TABS.map(([k, l]) =>
          `<button data-dtab="${k}" class="${h.tab === k ? 'on' : ''}">${l}</button>`).join('')}</div>
        <span class="tiny">Web 只渲染 Go 算好的口径 · 采样 ${h.frame ? h.frame.interval_ms / 1000 : 1}s · 窗口 ${fmtWinShort(h.winSec())}</span>
      </div>
    </div>`;
  $('#backBtn').addEventListener('click', backToWall);
  $$('#detailTop [data-dtab]').forEach((b) => b.addEventListener('click', () => { h.tab = b.dataset.dtab; renderDetail(); }));
  buildBody(h);
  refreshDetail();
}
function buildBody(h) {
  const el = $('#detailBody');
  if (!h.frame) {
    el.innerHTML = `<div class="card"><div class="callout red">${h.status === 'auth' ? '鉴权失败: 返回总览点卡片补 token' : h.status === 'proto' ? '协议不符: 客户端/agent 版本不匹配' : '连接中…'}</div></div>`;
    return;
  }
  if (h.tab === 'ov') el.innerHTML = ovHTML(h);
  else if (h.tab === 'cpu') el.innerHTML = cpuHTML(h);
  else if (h.tab === 'mem') el.innerHTML = memHTML(h);
  else if (h.tab === 'io') el.innerHTML = ioHTML(h);
  else if (h.tab === 'net') el.innerHTML = netHTML(h);
  else if (h.tab === 'gpu') el.innerHTML = gpuHTML(h);
  applyWidths(el);
  bindBodyEvents(h, el);
}
// 每帧刷新: 状态栏 + [data-f] 文本 + data-w 宽度 + canvas(M4: 不重建结构, 不 detach 可点元素)。
function refreshDetail() {
  const h = detailHost;
  if (!h) return;
  const st = $('#dstat');
  if (st) st.innerHTML = detailStatHTML(h);
  const el = $('#detailBody');
  if (!el) return;
  if (!h.frame) { buildBody(h); return; }
  const vals = tabVals(h);
  if (!vals) return;
  el.querySelectorAll('[data-f]').forEach((n) => {
    const k = n.dataset.f;
    if (!(k in vals)) return;
    if (n.tagName === 'TBODY') { if (n.dataset.h !== vals[k]) { n.innerHTML = vals[k]; n.dataset.h = vals[k]; } }
    else if (n.textContent !== vals[k]) n.textContent = vals[k];
  });
  const gb = document.getElementById('gpuProcs');
  if (gb && vals['gpu.procs'] !== undefined && gb.dataset.h !== vals['gpu.procs']) { gb.innerHTML = vals['gpu.procs']; gb.dataset.h = vals['gpu.procs']; }
  el.querySelectorAll('[data-w]').forEach((n) => {
    const k = n.dataset.wk;
    if (k && k in vals) n.style.width = vals[k] + '%';
  });
  // 每核热点着色
  if (h.tab === 'cpu' && h.frame.cpu && h.frame.cpu.per) {
    el.querySelectorAll('[data-core]').forEach((n) => {
      const v = h.frame.cpu.per[+n.dataset.core];
      const cls = v >= 75 ? 'hot' : v >= 25 ? 'warm' : 'cool';
      if (n.className !== 'core ' + cls) n.className = 'core ' + cls;
    });
  }
  paintCharts(h);
}
function offlineCallout(h) {
  const stale = h.status === 'offline' || ((h.status === 'auth' || h.status === 'proto') && !!h.frame);
  if (!stale) return '';
  const why = h.status === 'offline' ? '离线主机' : h.status === 'auth' ? '鉴权失败主机' : '协议不符主机';
  return `<div class="callout">${why}：以下为 ${h.offSince ? Math.floor(h.offSec()) + ' 秒前' : ''}的最后快照 —— 保留但显式标注，不当作实时数据。</div>`;
}

// --- 各页 HTML(data-f 标记动态值, 结构稳定) + tabVals(每帧取值) ---
function ovHTML(h) {
  return offlineCallout(h) + `
  <div class="tiles">
    <div class="tile"><div class="tl">CPU 占用</div><div class="tv" data-f="ov.cpu">–</div><div class="ts" data-f="ov.cpu.ts"></div></div>
    <div class="tile"><div class="tl">内存占用</div><div class="tv" data-f="ov.mem">–</div><div class="ts" data-f="ov.mem.ts"></div></div>
    <div class="tile"><div class="tl">磁盘活动 · 最热盘</div><div class="tv" data-f="ov.disk">–</div><div class="ts" data-f="ov.disk.ts"></div></div>
    <div class="tile"><div class="tl">网络</div><div class="tv" data-f="ov.net.d">–</div><div class="ts" data-f="ov.net.ts"></div></div>
    <div class="tile"><div class="tl">GPU</div><div class="tv" data-f="ov.gpu">–</div><div class="ts" data-f="ov.gpu.ts"></div></div>
    <div class="tile"><div class="tl">运行时间</div><div class="tv fs16" data-f="ov.up">–</div><div class="ts" data-f="ov.host"></div></div>
  </div>
  <div class="grid2">
    <div class="card"><h4>CPU 使用率 · 近 ${fmtWinShort(h.winSec())}</h4><canvas id="ovCpu" class="chart h170"></canvas></div>
    <div class="card"><h4>网络吞吐 · 近 ${fmtWinShort(h.winSec())} · <span data-f="ov.netunit">–</span></h4><canvas id="ovNet" class="chart h170"></canvas></div>
  </div>
  <div class="card note-card mt14">
    <div class="note-line"><b>同一套口径：</b>每个数字与 TUI 共享同一份 Go 计算结果，Web 不重算、不另立口径。</div>
  </div>`;
}
function cpuHTML(h) {
  const f = h.frame.cpu;
  if (!f || !f.ready) return `<div class="card"><div class="callout red">${esc((f && f.err) || '采集中…')}</div></div>`;
  const cores = (f.per || []).map((v, i) =>
    `<div class="core ${v >= 75 ? 'hot' : v >= 25 ? 'warm' : 'cool'}" data-core="${i}"><div class="cn">${i}</div><div class="cv" data-f="core.${i}">${fmtN(v, '%', 0)}</div></div>`).join('');
  return offlineCallout(h) + `
  <div class="card"><h4>CPU 使用率 · 近 ${fmtWinShort(h.winSec())}</h4><canvas id="cpuChart" class="chart h190"></canvas></div>
  ${cores ? `<div class="card mt14"><h4>每核占用 · ${f.n_cpu} 核</h4><div class="cores">${cores}</div></div>` : ''}
  <div class="card mt14"><div class="kv">
    <div class="kvi"><div class="kl">LOAD AVG</div><div class="kv-v" data-f="cpu.load">–</div></div>
    <div class="kvi"><div class="kl">温度</div><div class="kv-v" data-f="cpu.temp">–</div></div>
    <div class="kvi"><div class="kl">上下文切换</div><div class="kv-v" data-f="cpu.ctxt">–</div></div>
    <div class="kvi"><div class="kl">中断</div><div class="kv-v" data-f="cpu.intr">–</div></div>
    <div class="kvi"><div class="kl">SOFTIRQ</div><div class="kv-v" data-f="cpu.sirq">–</div></div>
  </div></div>
  <div class="card table-card"><table class="tbl cpu-tbl">
    <thead><tr><th>进程</th><th class="numr">PID</th><th class="numr">CPU%</th><th class="numr">内存</th></tr></thead>
    <tbody id="procsBody"></tbody>
  </table></div>`;
}
function memHTML(h) {
  const f = h.frame.mem;
  if (!f || !f.ready) return `<div class="card"><div class="callout red">${esc((f && f.err) || '采集中…')}</div></div>`;
  return offlineCallout(h) + `
  <div class="card"><h4>内存占用 · 近 ${fmtWinShort(h.winSec())}</h4><canvas id="memChart" class="chart h190"></canvas>
    <div class="big-bar"><i class="bw-violet" data-w data-wk="mem.pct"></i><i class="bw-rest" data-w data-wk="mem.rest"></i></div>
    <div class="legend">
      <span class="lg"><i class="sw sw-violet"></i>已用 <span data-f="mem.used">–</span></span>
      <span class="lg"><i class="sw sw-rest"></i>可用 <span data-f="mem.avail">–</span></span>
      <span class="lg">Total <span data-f="mem.total">–</span></span>
    </div>
  </div>
  <div class="card mt14"><div class="kv">
    <div class="kvi"><div class="kl">已用 = Total − Available</div><div class="kv-v" data-f="mem.used">–</div></div>
    <div class="kvi"><div class="kl">缓存 · Cached</div><div class="kv-v" data-f="mem.cached">–</div></div>
    <div class="kvi"><div class="kl">COMMITTED</div><div class="kv-v" data-f="mem.committed">–</div></div>
    <div class="kvi"><div class="kl">SWAP</div><div class="kv-v" data-f="mem.swap">–</div></div>
  </div></div>`;
}
function ioHTML(h) {
  const f = h.frame.disk;
  if (!f || !f.ready || !f.disks || !f.disks.length) return `<div class="card"><div class="callout red">${esc((f && f.err) || '未发现物理磁盘')}</div></div>`;
  if (h.sel >= f.disks.length) h.sel = 0;
  const d = f.disks[h.sel];
  const wLab = fmtWinMin(h.winSec()); // M2: 2min峰
  const rows = f.disks.map((dk, i) => `<tr data-disk="${i}" class="${i === h.sel ? 'selected' : ''}">
      <td><span class="mono">${esc(dk.name)}</span>${dk.mount ? ` <span class="dim">· ${esc(dk.mount)}</span>` : ''}</td>
      <td class="dim">${esc(dk.model || '–')}</td>
      <td class="num" data-f="io.t${i}.busy">–</td>
      <td class="num" data-f="io.t${i}.resp">–</td>
      <td class="num" data-f="io.t${i}.r">–</td>
      <td class="num" data-f="io.t${i}.w">–</td>
      <td class="num" data-f="io.t${i}.temp">–</td>
    </tr>`).join('');
  const stickyNote = h.mode === 0
    ? '活动曲线：0–100 固定刻度（不参与粘滞）'
    : `粘滞 Y 轴顶只随新高上抬、永不回落；切曲线 / 切盘 / 重进页清零重算（U8/U10）；全 0/空态兜底占满`;
  return offlineCallout(h) + `
  <div class="card">
    <div class="io-head">
      <div class="io-title">
        <span class="mono strong">${esc(d.name)}</span>${d.mount ? `<span class="dim">· ${esc(d.mount)}</span>` : ''}
        ${d.model ? `<span class="chip">${esc(d.model)}</span>` : ''}
        <span class="chip cyan">活动 <span data-f="io.busy">–</span></span>
        <span class="chip ghost">温度 <span data-f="io.temp">–</span></span>
      </div>
      <div class="row gap10 wrap">
        <div class="seg">${['活动', '读', '写'].map((n, i) =>
          `<button data-mode="${i}" class="${h.mode === i ? 'on' : ''}">${n}</button>`).join('')}</div>
      </div>
    </div>
    <div class="chart-wrap">
      <canvas id="ioChart" class="chart h285"></canvas>
      <div class="corner-badges">
        <div class="cb-mode" id="cbMode"></div>
        <div class="cb-win">窗口: 最近${fmtWinShort(h.winSec())}</div>
      </div>
    </div>
    <div class="band">
      <div class="id-line"><span class="mono">${esc(d.name)}${d.mount ? ' · ' + esc(d.mount) : ''} ${esc(d.model || '')}</span><span class="hint">[v 轮换]</span></div>
      <div class="band-row ${h.mode === 1 ? 'hl' : ''}">
        <span class="bd">读</span><span class="bv" data-f="io.rv">–</span>
        <span class="bl">5s均</span><span class="bv" data-f="io.r5">–</span>
        <span class="bl">${wLab}峰</span><span class="bv" data-f="io.rpk">–</span>
      </div>
      <div class="band-row ${h.mode === 2 ? 'hl' : ''}">
        <span class="bd">写</span><span class="bv" data-f="io.wv">–</span>
        <span class="bl">5s均</span><span class="bv" data-f="io.w5">–</span>
        <span class="bl">${wLab}峰</span><span class="bv" data-f="io.wpk">–</span>
      </div>
    </div>
    <div class="axis-note">${stickyNote}</div>
  </div>
  <div class="card table-card">
    <table class="tbl io-tbl"><thead><tr><th>磁盘</th><th>型号</th><th class="numr">活动</th><th class="numr">响应ms</th><th class="numr">读速</th><th class="numr">写速</th><th class="numr">温度</th></tr></thead>
    <tbody>${rows}</tbody></table>
  </div>
  <div class="axis-note pad4">点表格行切盘（选中盘粘滞轴清零重算）；「活动 | 读 | 写」对应 TUI 的 v 键三态。</div>`;
}
function netHTML(h) {
  const f = h.frame.net;
  if (!f || !f.ready || !f.ifaces || !f.ifaces.length) return `<div class="card"><div class="callout red">${esc((f && f.err) || '无网卡')}</div></div>`;
  const ups = f.ifaces.map((x, i) => ({ x, i })).filter((o) => !o.x.down);
  if (!ups.length) return `<div class="card"><div class="callout red">全部网卡 DOWN</div></div>`;
  if (h.iface >= f.ifaces.length || f.ifaces[h.iface].down) h.iface = ups[0].i;
  const d = f.ifaces[h.iface];
  const rows = f.ifaces.map((x, i) => `<tr data-ni="${i}" class="${i === h.iface ? 'selected' : ''}">
      <td class="mono">${esc(x.name)}</td><td class="mono dim">${esc(x.ip || '–')}</td>
      <td data-f="net.t${i}.st">–</td><td class="num"><span data-f="net.t${i}.r">–</span> / <span data-f="net.t${i}.w">–</span></td></tr>`).join('');
  return offlineCallout(h) + `
  <div class="card">
    <h4>网络吞吐 · ${esc(d.name)} · 近 ${fmtWinShort(h.winSec())}</h4>
    <div class="legend mb6"><span class="lg"><i class="sw sw-emerald"></i>下行 <span data-f="net.d">–</span></span><span class="lg"><i class="sw sw-blue"></i>上行 <span data-f="net.u">–</span></span></div>
    <canvas id="netChart" class="chart h220"></canvas>
  </div>
  <div class="card table-card"><table class="tbl net-tbl">
    <thead><tr><th>网卡</th><th>地址</th><th>状态</th><th class="numr">速率 ↓/↑</th></tr></thead>
    <tbody>${rows}</tbody></table></div>
  <div class="card note-card mt14"><div class="note-line"><b>连接数：</b><span data-f="net.conns">–</span>（全局）。</div></div>`;
}
function gpuHTML(h) {
  const f = h.frame.gpu;
  if (!f || !f.ready || !f.states || !f.states.length) {
    return offlineCallout(h) + `<div class="card">
      <div class="callout red">未找到 nvidia-smi（${esc((f && f.err) || '无 GPU')}）—— gpu 页不隐藏、移到 net 之后，页内显示原因。</div></div>`;
  }
  const wLab = fmtWinMin(h.winSec());
  return offlineCallout(h) + `
  <div class="gpu-tiles">${f.states.map((s) => `
    <div class="card">
      <h4>GPU${s.index} ${esc(s.name)} · ${esc(f.driver || '')}</h4>
      <div class="tiles mt6">
        <div class="tile"><div class="tl">利用率</div><div class="tv" data-f="g${s.index}.util">–</div><div class="ts" data-f="g${s.index}.temp">–</div></div>
        <div class="tile"><div class="tl">显存</div><div class="tv fs15" data-f="g${s.index}.mem">–</div><div class="ts" data-f="g${s.index}.mempct">–</div></div>
        <div class="tile"><div class="tl">功率</div><div class="tv" data-f="g${s.index}.power">–</div><div class="ts" data-f="g${s.index}.plim"></div></div>
      </div>
      <h4 class="mt6">GPU 利用率 · 近 ${wLab}（0–100 固定刻度）</h4>
      <canvas class="chart gpu-u" data-card="${s.index}"></canvas>
    </div>`).join('')}</div>
  <div class="card table-card"><table class="tbl gpu-tbl">
    <thead><tr><th>进程</th><th class="numr">PID</th><th class="numr">显存</th></tr></thead>
    <tbody id="gpuProcs"></tbody>
  </table></div>`;
}
// bindBodyEvents 绑定页内可点元素(仅结构重建时调一次)。
function bindBodyEvents(h, el) {
  el.querySelectorAll('[data-mode]').forEach((b) => b.addEventListener('click', () => {
    h.mode = +b.dataset.mode;
    h.axes['io:' + h.frame.disk.disks[h.sel].name + ':' + h.mode] = { v: 0, set: false }; // 切模式轴清零
    renderDetail();
  }));
  el.querySelectorAll('[data-disk]').forEach((tr) => tr.addEventListener('click', () => {
    h.sel = +tr.dataset.disk;
    h.axes['io:' + h.frame.disk.disks[h.sel].name + ':' + h.mode] = { v: 0, set: false }; // 切盘轴清零
    renderDetail();
  }));
  el.querySelectorAll('[data-ni]').forEach((tr) => tr.addEventListener('click', () => {
    h.iface = +tr.dataset.ni;
    h.axes['net:' + h.frame.net.ifaces[h.iface].name] = { v: 0, set: false };
    renderDetail();
  }));
}

// tabVals 按当前帧算每个 data-f 的显示文本(仅格式化, 不重算口径: 读数取随帧派生值)。
function tabVals(h) {
  const f = h.frame;
  const v = {};
  if (h.tab === 'ov') {
    const disks = f.disk && f.disk.disks ? f.disk.disks : [];
    const busyMax = disks.length ? Math.round(Math.max(...disks.map((d) => d.busy_pct || 0))) : null;
    const ups = f.net ? f.net.ifaces.filter((i) => !i.down) : [];
    const hasNet = !!(f.net && ups.length);
    const nd = hasNet ? ups.reduce((a, i) => a + i.r_bps, 0) : null;
    const nu = hasNet ? ups.reduce((a, i) => a + i.t_bps, 0) : null;
    const g0 = f.gpu && f.gpu.states && f.gpu.states.length ? f.gpu.states[0] : null;
    v['ov.cpu'] = fmtN(f.cpu ? f.cpu.usage : null, '%', 0);
    v['ov.cpu.ts'] = f.cpu ? f.cpu.n_cpu + ' 核 · 单核口径 100%' : '';
    v['ov.mem'] = fmtN(f.mem ? f.mem.used_pct : null, '%', 0);
    v['ov.mem.ts'] = f.mem ? fmtKB((f.mem.used_kb > 0 ? f.mem.used_kb : (f.mem.total_kb - f.mem.avail_kb))) + ' / ' + fmtKB(f.mem.total_kb) : '';
    v['ov.disk'] = busyMax == null ? '–' : busyMax + '%';
    v['ov.disk.ts'] = disks.length ? disks.length + ' 块物理盘' : '';
    v['ov.net.d'] = hasNet ? '↓ ' + fmtShortRate(nd) : '–';
    v['ov.net.ts'] = hasNet ? '↑ ' + fmtShortRate(nu) + (f.net ? ' · TCP ' + f.net.tcp + ' / UDP ' + f.net.udp : '') : '';
    v['ov.netunit'] = hasNet ? rateUnit(Math.max(nd, nu, KBf)).unit : '–';
    v['ov.gpu'] = g0 ? Math.round(g0.util) + '%' : '–';
    v['ov.gpu.ts'] = g0 ? esc(g0.name) + (g0.power != null ? ' · ' + Math.round(g0.power) + 'W' : '') : '无 nvidia-smi';
    v['ov.up'] = fmtUp(f.host.uptime_s);
    v['ov.host'] = esc(f.host.name);
  } else if (h.tab === 'cpu') {
    const c = f.cpu || {};
    v['cpu.load'] = (c.load || []).map((x) => fmtN(x, '', 2)).join(' ') || '–';
    v['cpu.temp'] = fmtN(c.temp, '°C', 1);
    v['cpu.ctxt'] = fmtN(c.ctxt_ps, '/s', 0);
    v['cpu.intr'] = fmtN(c.intr_ps, '/s', 0);
    v['cpu.sirq'] = fmtN(c.sirq_ps, '/s', 0);
    (c.per || []).forEach((x, i) => { v['core.' + i] = fmtN(x, '%', 0); });
  } else if (h.tab === 'mem') {
    const m = f.mem || {};
    v['mem.pct'] = fmtN(m.used_pct, '', 1) === '–' ? 0 : m.used_pct;
    v['mem.rest'] = 100 - (m.used_pct || 0);
    v['mem.used'] = fmtKB(m.used_kb > 0 ? m.used_kb : (m.total_kb - m.avail_kb)); // 终值优先, 旧 agent 回落
    v['mem.avail'] = fmtKB(m.avail_kb);
    v['mem.total'] = fmtKB(m.total_kb);
    v['mem.cached'] = fmtKB(m.cache_sum_kb > 0 ? m.cache_sum_kb : m.cached_kb);
    v['mem.committed'] = m.committed_kb ? fmtKB(m.committed_kb) + (m.commit_limit_kb ? ' / ' + fmtKB(m.commit_limit_kb) : '') : '–';
    v['mem.swap'] = m.swap_total_kb ? fmtKB(m.swap_used_kb > 0 ? m.swap_used_kb : (m.swap_total_kb - m.swap_free_kb)) + ' / ' + fmtKB(m.swap_total_kb) : '–';
  } else if (h.tab === 'io') {
    const dk = f.disk && f.disk.disks;
    if (!dk || !dk.length) return null;
    const d = dk[Math.min(h.sel, dk.length - 1)];
    const dv = d.deriv || {};
    v['io.busy'] = Math.round(d.busy_pct) + '%';
    v['io.temp'] = fmtN(d.temp, '°C', 1);
    v['io.rv'] = fmtDash(dv.r != null ? dv.r : d.r_bps);
    v['io.r5'] = fmtDash(dv.r5);
    v['io.rpk'] = fmtDash(dv.r_pk);
    v['io.wv'] = fmtDash(dv.w != null ? dv.w : d.w_bps);
    v['io.w5'] = fmtDash(dv.w5);
    v['io.wpk'] = fmtDash(dv.w_pk);
    dk.forEach((x, i) => {
      v['io.t' + i + '.busy'] = Math.round(x.busy_pct) + '%';
      v['io.t' + i + '.resp'] = fmtN(x.resp_ms, '', 1);
      v['io.t' + i + '.r'] = fmtRate(x.r_bps);
      v['io.t' + i + '.w'] = fmtRate(x.w_bps);
      v['io.t' + i + '.temp'] = fmtN(x.temp, '°C', 1);
    });
  } else if (h.tab === 'net') {
    const net = f.net;
    if (!net || !net.ifaces || !net.ifaces.length) return null;
    const d = net.ifaces[Math.min(h.iface, net.ifaces.length - 1)];
    if (d) { v['net.d'] = fmtRate(d.r_bps); v['net.u'] = fmtRate(d.t_bps); }
    v['net.conns'] = 'TCP ' + net.tcp + ' · UDP ' + net.udp;
    net.ifaces.forEach((x, i) => {
      v['net.t' + i + '.st'] = x.down ? '○ down' : '● up';
      v['net.t' + i + '.r'] = fmtRate(x.r_bps);
      v['net.t' + i + '.w'] = fmtRate(x.t_bps);
    });
  } else if (h.tab === 'gpu') {
    const g = f.gpu;
    if (!g || !g.ready || !g.states) return null;
    const procs = [];
    for (const [idx, ps] of Object.entries(g.procs || {})) for (const p of (ps || [])) procs.push([p, idx]);
    v['gpu.procs'] = procs.length ? procs.map(([p, idx]) =>
      `<tr><td class="mono">${esc(p.name)}</td><td class="num">${p.pid}</td><td class="num">${p.mem_mib ? Math.round(p.mem_mib) + ' MiB (卡' + idx + ')' : ''}</td></tr>`).join('') : '<tr><td colspan="3" class="dim">无计算进程</td></tr>';
    g.states.forEach((s) => {
      v['g' + s.index + '.util'] = Math.round(s.util) + '%';
      v['g' + s.index + '.temp'] = fmtN(s.temp, '°C', 0);
      v['g' + s.index + '.mem'] = Math.round(s.mem_used_mib) + ' / ' + Math.round(s.mem_total_mib) + ' MiB';
      v['g' + s.index + '.mempct'] = Math.round(s.mem_used_mib / (s.mem_total_mib || 1) * 100) + '%';
      v['g' + s.index + '.power'] = fmtN(s.power, 'W', 0);
      v['g' + s.index + '.plim'] = s.power_lim != null ? '限值 ' + Math.round(s.power_lim) + 'W' : '';
    });
  }
  return v;
}

// ---------- 各页画布(读数不重算; 粘滞轴按主机/盘/模式) ----------
function paintCharts(h) {
  const f = h.frame;
  const histVals = (arr) => (arr || []).filter((v) => v != null && !isNaN(v));
  if (h.tab === 'ov') {
    const c1 = $('#ovCpu');
    if (c1 && f.cpu) drawChart(c1, { series: [{ values: histVals(f.cpu.hist), color: '#22d3ee', fill: true }], yMax: 100, yFmt: (v) => Math.round(v) + '%', winSec: h.winSec() });
    const c2 = $('#ovNet');
    if (c2 && f.net) {
      const ups = f.net.ifaces.filter((i) => !i.down);
      const rx = [], tx = [];
      for (const i of ups) { for (const p of i.rx_pts || []) rx.push(p.r); for (const p of i.tx_pts || []) tx.push(p.w); }
      const n = Math.max(rx.length, tx.length, 1);
      while (rx.length < n) rx.unshift(0);
      while (tx.length < n) tx.unshift(0);
      const mx = Math.max(...rx, ...tx, KBf) * 1.15;
      const { scale } = rateUnit(mx);
      drawChart(c2, {
        series: [
          { values: rx.map((v) => v / scale), color: '#34d399', fill: true },
          { values: tx.map((v) => v / scale), color: '#60a5fa' },
        ],
        yMax: mx / scale, yFmt: axisNum, winSec: h.winSec(),
      });
    }
  } else if (h.tab === 'cpu' && f.cpu) {
    const c = $('#cpuChart');
    if (c) drawChart(c, { series: [{ values: histVals(f.cpu.hist), color: '#22d3ee', fill: true }], yMax: 100, yFmt: (v) => Math.round(v) + '%', winSec: h.winSec() });
    const pb = $('#procsBody');
    if (pb) {
      const rows = (f.cpu.procs || []).slice(0, 15).map((p) =>
        `<tr><td class="mono">${esc(p.name)}</td><td class="num">${p.pid}</td><td class="num">${fmtN(p.cpu, '', 1)}</td><td class="num">${fmtKB(p.rss_kb)}</td></tr>`).join('');
      if (pb.dataset.h !== rows) { pb.innerHTML = rows; pb.dataset.h = rows; } // tbody 不可点, 变化才换
    }
  } else if (h.tab === 'mem' && f.mem) {
    const c = $('#memChart');
    if (c) drawChart(c, { series: [{ values: histVals(f.mem.hist), color: '#a78bfa', fill: true }], yMax: 100, yFmt: (v) => Math.round(v) + '%', winSec: h.winSec() });
  } else if (h.tab === 'io' && f.disk && f.disk.disks && f.disk.disks.length) {
    const c = $('#ioChart');
    if (!c) return;
    const dks = f.disk.disks;
    const d = dks[Math.min(h.sel, dks.length - 1)];
    if (h.mode === 0) {
      $('#cbMode').textContent = '曲线: 活动 %';
      drawChart(c, { series: [{ values: histVals(d.busy_hist), color: '#34d399', fill: true }], yMax: 100, yFmt: (v) => Math.round(v) + '%', winSec: h.winSec() });
    } else {
      const pts = d.rate_pts || [];
      const raw = pts.map((x) => (h.mode === 1 ? x.r : x.w));
      const ax = h.axes['io:' + d.name + ':' + h.mode] || (h.axes['io:' + d.name + ':' + h.mode] = { v: 0, set: false });
      const mx = raw.length ? Math.max(...raw) : 0;
      if (mx > ax.v) ax.v = mx; // 粘滞: 只升不降, 尖峰焊死
      const disp = Math.max(ax.v, 10); // U12 兜底
      const { scale, unit } = rateUnit(disp);
      $('#cbMode').textContent = '曲线: ' + (h.mode === 1 ? '读' : '写') + ' ' + unit;
      drawChart(c, { series: [{ values: raw.map((v) => v / scale), color: h.mode === 1 ? '#22d3ee' : '#a78bfa', fill: true }], yMax: disp / scale, yFmt: axisNum, winSec: h.winSec() });
    }
  } else if (h.tab === 'net' && f.net && f.net.ifaces) {
    const c = $('#netChart');
    if (!c) return;
    const ifs = f.net.ifaces;
    const d = ifs[Math.min(h.iface, ifs.length - 1)];
    if (!d || d.down) return;
    const rx = (d.rx_pts || []).map((x) => x.r), tx = (d.tx_pts || []).map((x) => x.w);
    const mx = Math.max(...rx, ...tx, KBf) * 1.15;
    const { scale } = rateUnit(mx);
    drawChart(c, {
      series: [
        { values: rx.map((v) => v / scale), color: '#34d399', fill: true },
        { values: tx.map((v) => v / scale), color: '#60a5fa' },
      ],
      yMax: mx / scale, yFmt: axisNum, winSec: h.winSec(),
    });
  } else if (h.tab === 'gpu' && f.gpu && f.gpu.states) {
    // 进程表(tbody 无 id → 每次重设)
    const cards = $$('#detailBody .gpu-tiles .card');
    cards.forEach((card) => {
      const cv = card.querySelector('canvas.gpu-u');
      if (!cv) return;
      const idx = cv.dataset.card;
      const hist = (f.gpu.hist_u || {})[idx] || [];
      drawChart(cv, { series: [{ values: histVals(hist), color: '#fbbf24', fill: true }], yMax: 100, yFmt: (v) => Math.round(v) + '%', winSec: h.winSec() });
    });
  }
}

// ---------- 添加主机 / token 弹层(GWT-R3/R10) ----------
function toast(msg) {
  const t = $('#toast');
  t.textContent = msg;
  t.classList.add('show');
  clearTimeout(toast._tm);
  toast._tm = setTimeout(() => t.classList.remove('show'), 3200);
}
$('#addForm').addEventListener('submit', async (e) => {
  e.preventDefault();
  const addr = normAddr($('#addrIn').value);
  const tok = $('#tokIn').value.trim();
  if (!addr) { toast('地址不能为空'); return; }
  toast('连接中…');
  if (hosts.some((h) => h.addr === addr)) { toast('该地址已存在'); return; }
  try {
    let r = await fetch(addr + '/api/v1/snapshot', { headers: tok ? { Authorization: 'Bearer ' + tok } : {} });
    if (r.status === 401 || r.status === 403) {
      const h = new Host({ addr, name: addr, token: tok }, false);
      promptToken(h, () => {
        hosts.push(h); h.start(); saveRemotes();
        toast('已添加 ' + addr);
        $('#addrIn').value = ''; $('#tokIn').value = '';
        renderWall();
      });
      return;
    }
    if (!r.ok) throw new Error('HTTP ' + r.status);
    const j = await r.json();
    const h = new Host({ addr, name: j.host ? j.host.name : addr, token: tok }, false);
    hosts.push(h); h.start();
    saveRemotes();
    toast('已添加 ' + addr);
    $('#addrIn').value = ''; $('#tokIn').value = '';
    renderWall();
  } catch (err) {
    toast('连不上: ' + err.message);
  }
});
function promptToken(h, onOk) {
  $('#modal').classList.remove('hidden');
  $('#modalText').textContent = h.addr + ' 需要 token';
  $('#modalTok').value = h.token || '';
  $('#modalTok').focus();
  $('#modalRetry').onclick = async () => {
    const t = $('#modalTok').value.trim();
    if (!t) return;
    try {
      const r = await fetch(h.addr + '/api/v1/snapshot', { headers: { Authorization: 'Bearer ' + t } });
      if (!r.ok) throw new Error('HTTP ' + r.status);
      $('#modal').classList.add('hidden');
      h.token = t;
      h.status = 'connecting'; h.offSince = 0;
      if (onOk) onOk();
      else {
        if (h.isCur) localStorage.setItem('decktop.tok', JSON.stringify({ addr: h.addr, token: t }));
        else saveRemotes();
        h.restart(); // auth 失败后循环已退出, 补 token 后重新拉起
        renderWall();
        if (detailHost === h) renderDetail();
      }
    } catch (e2) { $('#modalText').textContent = '失败: ' + e2.message; }
  };
  $('#modalCancel').onclick = () => $('#modal').classList.add('hidden');
}

// ---------- 命令 Tab 终端(F2 §3.12: 卡片墙终端卡 + WS 终端视图) ----------
// 渲染口径=Go 侧屏幕仿真(红线4): agent 推 JSON 帧 {lines[[ch,w,fg,bg,attr]],cursor,exited},
// 浏览器只画 span(ANSI16/256/真彩/反色光标); 键入编码后二进制帧写回 PTY; resize 随窗口。
let termWs = null, termClosed = false, termExited = false, termCmds = [];
const ANSI16 = ['#000000', '#cd0000', '#00cd00', '#cdcd00', '#2f5fff', '#cd00cd', '#00cdcd', '#e5e5e5',
  '#7f7f7f', '#ff5f55', '#5faf5f', '#ffaf5f', '#5c8bff', '#ff5faf', '#5fdfdf', '#ffffff'];

function idx256CSS(n) {
  if (n < 16) return ANSI16[n];
  if (n < 232) {
    n -= 16;
    const q = [0, 95, 135, 175, 215, 255];
    return '#' + [q[(n / 36) | 0], q[((n / 6) | 0) % 6], q[n % 6]]
      .map((v) => v.toString(16).padStart(2, '0')).join('');
  }
  const v = 8 + (n - 232) * 10;
  return '#' + [v, v, v].map((x) => x.toString(16).padStart(2, '0')).join('');
}

function colorCSS(c) {
  if (!Array.isArray(c)) return null;
  if (c[0] === 'b') return ANSI16[c[1]] || null;
  if (c[0] === 'i') return idx256CSS(c[1]);
  if (c[0] === 'r') return c[1];
  return null;
}

function renderTermFrame(fr) {
  const grid = $('#termGrid');
  const cur = fr.cursor || {};
  const out = [];
  for (let y = 0; y < fr.lines.length; y++) {
    const row = fr.lines[y];
    let h = '<div class="term-line">';
    for (let x = 0; x < row.length; x++) {
      const cell = row[x];
      if (cell[1] === 0) continue; // 宽字符续格
      let fg = colorCSS(cell[2]), bg = colorCSS(cell[3]);
      const attr = cell[4] || 0;
      const isCur = cur.vis && cur.x === x && cur.y === y;
      if (isCur || (attr & 32)) { const t = fg; fg = bg || '#000000'; bg = t || '#cccccc'; } // 反色(光标/REVERSE)
      let st = '';
      if (fg) st += 'color:' + fg + ';';
      if (bg) st += 'background:' + bg + ';';
      if (attr & 1) st += 'font-weight:bold;';
      if (attr & 2) st += 'opacity:.6;';
      if (attr & 8) st += 'text-decoration:underline;';
      if (attr & 16) st += 'animation:termblink 1s step-end infinite;';
      h += '<span style="' + st + '">' + esc(cell[0] || ' ') + '</span>';
    }
    out.push(h + '</div>');
  }
  grid.innerHTML = out.join('');
}

function termProbe() {
  let p = document.getElementById('termProbe');
  if (!p) {
    p = document.createElement('div');
    p.id = 'termProbe';
    p.className = 'term-probe';
    p.textContent = 'M'.repeat(50);
    document.body.appendChild(p);
  }
  return p;
}

function termSendResize() {
  if (!termWs || termWs.readyState !== 1) return;
  const grid = $('#termGrid');
  const p = termProbe();
  const cw = p.offsetWidth / 50, chh = p.offsetHeight || 17;
  const cols = Math.max(20, Math.floor(grid.clientWidth / cw));
  const rows = Math.max(5, Math.floor((grid.clientHeight - 16) / chh));
  termWs.send(JSON.stringify({ type: 'resize', cols, rows }));
}

function termWinResize() { termSendResize(); }

function openTerm(idx) {
  const c = termCmds[idx];
  if (!c) return;
  $('#wallSec').classList.add('hidden');
  $('#wallSec').classList.remove('active');
  $('#detailSec').classList.add('hidden');
  $('#detailSec').classList.remove('active');
  $('#termSec').classList.remove('hidden');
  $('#termSec').classList.add('active');
  $('#termTitle').textContent = '终端 · ' + c.name;
  $('#termBanner').classList.add('hidden');
  $('#termGrid').innerHTML = '';
  termClosed = false; termExited = c.exited;
  const tok = hosts.find((x) => x.isCur);
  const t = tok ? tok.token : '';
  const url = (location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + '/api/v1/term?id=' + idx;
  termWs = new WebSocket(url, t ? [t] : undefined);
  termWs.onmessage = (ev) => {
    if (typeof ev.data !== 'string') return;
    let fr;
    try { fr = JSON.parse(ev.data); } catch (e) { return; }
    if (fr.type !== 'frame') return;
    renderTermFrame(fr);
    $('#termStat').innerHTML = fr.exited
      ? '<span class="status stale">已退出(输出保留)</span>'
      : '<span class="status live"><i class="dot on"></i>运行中</span>';
    if (fr.exited) termExited = true;
  };
  termWs.onclose = () => {
    if (!termClosed) {
      $('#termStat').innerHTML = '<span class="status stale">连接断开' + (termExited ? ' · 进程已退出' : '(鉴权失败?)') + '</span>';
    }
  };
  termWs.onerror = () => {};
  window.addEventListener('resize', termWinResize);
  setTimeout(termSendResize, 60);
  $('#termGrid').focus();
}

function closeTerm() {
  termClosed = true;
  if (termWs) { try { termWs.close(); } catch (e) { /* ignore */ } termWs = null; }
  window.removeEventListener('resize', termWinResize);
  $('#termSec').classList.remove('active');
  $('#termSec').classList.add('hidden');
  $('#wallSec').classList.remove('hidden');
  $('#wallSec').classList.add('active');
  renderWall();
}

// 键入编码 → 二进制帧写回 PTY(tmux attach 语义)。
function termKey(e) {
  if ($('#termSec').classList.contains('hidden')) return;
  if (!termWs || termWs.readyState !== 1) return;
  const k = e.key;
  let s = null;
  if (e.ctrlKey && k.length === 1) {
    const c = k.toLowerCase().charCodeAt(0) - 96; // a→1..z→26
    if (c >= 1 && c <= 26) s = String.fromCharCode(c);
    else if (k === '[') s = '\x1b';
  }
  if (s == null) {
    if (k === 'Enter') s = '\r';
    else if (k === 'Backspace') s = '\x7f';
    else if (k === 'Tab') s = '\t';
    else if (k === 'Escape') s = '\x1b';
    else if (k === 'ArrowUp') s = '\x1b[A';
    else if (k === 'ArrowDown') s = '\x1b[B';
    else if (k === 'ArrowRight') s = '\x1b[C';
    else if (k === 'ArrowLeft') s = '\x1b[D';
    else if (k === 'Home') s = '\x1b[H';
    else if (k === 'End') s = '\x1b[F';
    else if (k === 'PageUp') s = '\x1b[5~';
    else if (k === 'PageDown') s = '\x1b[6~';
    else if (k === 'Delete') s = '\x1b[3~';
    else if (k.length === 1 && !e.altKey) s = k;
  }
  if (s == null) return;
  e.preventDefault();
  termWs.send(new TextEncoder().encode(s));
}

async function loadCmds() {
  const h = hosts.find((x) => x.isCur);
  if (!h) return;
  try {
    const r = await fetch('/api/v1/commands', { headers: h.headers() });
    if (!r.ok) return;
    const j = await r.json();
    termCmds = j.commands || [];
    renderCmdWall();
  } catch (e) { /* agent 无命令/无鉴权: 静默 */ }
}

function renderCmdWall() {
  const el = $('#cmdWall');
  if (!el) return;
  if (!termCmds.length) { el.classList.add('hidden'); el.innerHTML = ''; return; }
  el.classList.remove('hidden');
  el.innerHTML = termCmds.map((c, i) => `
    <article class="host-card term-card" data-term="${i}">
      <div class="hc-top">
        <div class="hc-name"><i class="dot ${c.exited ? 'off' : 'on'}"></i><span class="mono">⌨ ${esc(c.name)}</span></div>
        <span class="status ${c.exited ? 'stale' : 'live'}">${c.exited ? '已退出' : '运行中'}</span>
      </div>
      <div class="hc-foot"><span class="hc-gpu">点开终端 · 输出实时/键入回传/resize 随窗口</span><span class="go">进入 →</span></div>
    </article>`).join('');
}

$('#cmdWall').addEventListener('click', (e) => {
  const card = e.target.closest('[data-term]');
  if (!card) return;
  openTerm(parseInt(card.dataset.term, 10));
});
$('#termBackBtn').addEventListener('click', closeTerm);
document.addEventListener('keydown', termKey);

// ---------- 启动 ----------
async function boot() {
  let curTok = '';
  try {
    const ct = JSON.parse(localStorage.getItem('decktop.tok'));
    if (ct && ct.addr === location.origin) curTok = ct.token || '';
  } catch (e) { /* ignore */ }
  const cur = new Host({ addr: location.origin, name: location.hostname || '本机' }, true);
  cur.token = curTok;
  hosts.push(cur);
  cur.start();
  for (const rc of loadRemotes()) {
    const h = new Host(rc, false);
    hosts.push(h); h.start();
  }
  // 每帧: 墙上只在总览; 详情走 refreshDetail(不重建)
  for (const h of hosts) h.onStart(() => { if (detailHost) refreshDetail(); else renderWall(); });
  renderWall();
  loadCmds(); // 命令 Tab 终端卡(F2 §3.12)
  setInterval(() => {
    if (!detailHost) { renderWall(); if ($('#termSec').classList.contains('hidden')) loadCmds(); }
    else refreshDetail();
  }, 1000);
  const tick = () => { $('#clock').textContent = new Date().toLocaleTimeString('zh-CN', { hour12: false }); };
  tick(); setInterval(tick, 1000);
}
boot();