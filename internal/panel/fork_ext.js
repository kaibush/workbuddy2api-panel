'use strict';
/* ── Fork 独立扩展脚本（账号详情 / 导入排序 / 代理均衡 / 11140 熔断 / 负载均衡卡 / 托管探测保护） ──
   紧随 app.js 同源加载，共享经典脚本顶层作用域，最大限度减少对上游 app.js 的侵入。 */

/* ── 路由、配置映射与定时刷新的低耦合挂接 ───────────────────────────────── */
if (typeof TITLES === 'object' && TITLES) {
  TITLES.restriction = '风控熔断';
}
if (typeof DURATION_FIELDS !== 'undefined' && Array.isArray(DURATION_FIELDS) && !DURATION_FIELDS.includes('session_active_window')) {
  DURATION_FIELDS.push('session_active_window');
}

if (typeof go === 'function') {
  const _forkOrigGo = go;
  go = function (v) {
    _forkOrigGo(v);
    if (v === 'restriction') loadRestriction();
    if (v === 'accounts' && typeof syncAccountProxyRender === 'function') syncAccountProxyRender();
  };
}

if (typeof refreshVisible === 'function') {
  const _forkOrigRefreshVisible = refreshVisible;
  refreshVisible = function () {
    if (pageHidden) return;
    if (view === 'restriction') {
      loadRestriction(true);
      return;
    }
    _forkOrigRefreshVisible();
  };
  if (typeof startPolling === 'function') startPolling();
}

function proxyAuthFailed(p) {
  return p.enabled && p.last_error === 'proxy authentication failed (HTTP 407)';
}

if (typeof renderProxies === 'function') {
  const _forkOrigRenderProxies = renderProxies;
  renderProxies = function () {
    _forkOrigRenderProxies();
    if (!proxyData || !$('proxySummary')) return;
    const list = proxyData.proxies || [];
    const groups = typeof proxyGroups === 'function' ? proxyGroups(list) : [];
    const healthy = list.filter(p => p.status === 'healthy').length;
    const known = list.filter(p => p.status === 'healthy' && p.exit?.ip).length;
    const rejected = list.filter(proxyAuthFailed);
    const bound = list.reduce((sum, p) => sum + (Number(p.bound_count) || 0), 0);
    const regionPart = groups.length ? (' · ' + groups.length + ' 个地区') : '';
    let summary = list.length + ' 个代理' + regionPart + ' · ' + healthy + ' 个可用，其中 ' + known + ' 个已识别出口 IP · ' + bound + ' 个账号绑定';
    if (rejected.length) {
      const affected = rejected.reduce((sum, p) => sum + (Number(p.bound_count) || 0), 0);
      summary += ' · 最近检测有 ' + rejected.length + ' 个代理认证失败（HTTP 407），涉及 ' + affected + ' 个绑定账号';
    }
    $('proxySummary').textContent = summary;
    if (typeof enhanceProxyBatchUI === 'function') enhanceProxyBatchUI();
  };
}

if (typeof releaseRestriction === 'function') {
  const _forkOrigReleaseRestriction = releaseRestriction;
  releaseRestriction = async function () {
    await _forkOrigReleaseRestriction();
    if (typeof loadRestriction === 'function' && view === 'restriction') await loadRestriction(true);
  };
  if ($('btnRestrictRelease')) $('btnRestrictRelease').onclick = releaseRestriction;
}

/* ── 账号详情弹窗 ──────────────────────────────────────────────────────── */
function fmtDetailTime(iso) {
  const ms = parseAPITime(iso);
  if (!ms) return '—';
  return fmtLocalDateTime(ms) + '（' + ago(iso) + '）';
}

function credKindLabel(kind) {
  const map = {
    oauth_jwt: 'OAuth 登录（JWT）',
    desktop_encrypted: '桌面端加密凭证',
    api_key: '静态 API Key',
    token: '访问令牌',
  };
  return map[kind] || kind || '未知';
}

function proxyDetailLabel(d) {
  if (!d.proxy_mode || d.proxy_mode === 'default' || d.proxy_mode === 'random') {
    return '跟随分区默认出口';
  }
  if (d.proxy_mode === 'direct') return '直连（不使用代理）';
  if (d.proxy_mode === 'fixed') {
    return '固定代理：' + (d.proxy_name || d.proxy_id || '未知节点');
  }
  return d.proxy_mode + (d.proxy_name ? '：' + d.proxy_name : '');
}

function renderAccountDetail(d) {
  const title = d.remark ? (d.remark + '（' + (d.nickname || d.uid) + '）') : (d.nickname || d.uid || '账号详情');
  if ($('accDetailTitle')) $('accDetailTitle').textContent = title;
  if ($('accDetailSub')) {
    const bits = [
      d.realm === 'global' ? '国际版 Global' : '国内版 CN',
      d.domain || '',
      d.group ? ('分组：' + d.group) : '',
    ].filter(Boolean);
    $('accDetailSub').textContent = bits.join(' · ');
  }
  const emailVal = d.email
    ? esc(d.email) + (d.email_verified === true
      ? '<span class="acc-detail-badge ok">已验证</span>'
      : (d.email_verified === false ? '<span class="acc-detail-badge warn">未验证</span>' : ''))
    : '<span style="color:var(--ink-3)">未记录</span>';
  const providerVal = d.auth_provider
    ? '<span class="tag ok">' + esc(d.auth_provider) + '</span>'
    : '<span style="color:var(--ink-3)">未返回</span>';
  const providerSub = d.auth_provider_note
    ? '<div class="acc-detail-sub">' + esc(d.auth_provider_note) + '</div>'
    : '';
  const loginName = [d.preferred_username, d.name && d.name !== d.preferred_username ? d.name : ''].filter(Boolean).join(' / ');
  const credExtra = [
    d.has_refresh ? '含 Refresh Token（可续期）' : '无 Refresh Token',
    d.encrypted_file ? '桌面端信封加密' : '',
    d.enterprise ? ('企业版' + (d.enterprise_id ? ' #' + d.enterprise_id : '')) : '',
  ].filter(Boolean).join(' · ');
  const creditsText = (d.credits == null ? '—' : Number(d.credits).toLocaleString('zh-CN')) +
    (d.credits_total > 0 ? ' / ' + Number(d.credits_total).toLocaleString('zh-CN') : '') +
    (d.disabled && d.credits_raw > 0 ? '（禁用前快照 ' + Number(d.credits_raw).toLocaleString('zh-CN') + '）' : '');
  const stateMap = {
    ok: '正常',
    renew_dead: 'RT 失效（待重登）',
    session_dead: '登录态异常（待重登）',
    reauth: '已禁用（需重登）',
    restricted: '上游封禁 / 风控',
    disabled: '已禁用',
  };
  const stateText = (d.paused ? '已暂停选号 · ' : '') + (stateMap[d.auth_state] || d.auth_state || '—');

  const items = [
    { k: '注册邮箱', v: emailVal, raw: true },
    { k: '第三方授权来源（GitHub / X 等）', v: providerVal + providerSub, raw: true },
    { k: '登录用户名 / 姓名', v: loginName || '—', mono: Boolean(loginName) },
    { k: '导入时间', v: fmtDetailTime(d.imported_at), mono: true },
    { k: '凭证类型', v: credKindLabel(d.credential_kind), sub: credExtra },
    { k: '出口代理', v: proxyDetailLabel(d) },
    { k: '最近授权时间（auth_time）', v: fmtDetailTime(d.auth_time), mono: true },
    { k: 'Token 到期时间', v: fmtDetailTime(d.access_expires), mono: true },
    { k: '账号状态 / 积分', v: stateText + ' · ' + creditsText, sub: d.reason ? ('原因：' + d.reason) : '' },
    { k: '调用统计 / 最近成功', v: (d.success_count || 0) + ' 成功 / ' + (d.err_total || 0) + ' 失败', sub: '最近成功：' + fmtDetailTime(d.last_success) },
    { k: 'UID', v: d.uid || '—', mono: true },
    { k: '凭证文件', v: d.file_name || '—', mono: true },
    { k: '签发方（Issuer）', v: d.issuer || '—', mono: true, wide: true, sub: [d.client_id ? 'client_id: ' + d.client_id : '', d.scope ? 'scope: ' + d.scope : ''].filter(Boolean).join(' · ') },
  ];

  if (d.exit_history_error) {
    items.push({ k: '历史出口 IP', v: '读取失败', wide: true });
  } else if (d.recent_exits && d.recent_exits.length) {
    const rows = d.recent_exits.map(record =>
      '<tr><td>' + esc(record.ip) + '</td><td>' + esc(fmtLocalDateTime(parseAPITime(record.first_seen))) +
      '</td><td>' + esc(fmtLocalDateTime(parseAPITime(record.last_seen))) + '</td></tr>'
    ).join('');
    items.push({
      k: '历史出口 IP（最近 10 个）', wide: true, raw: true,
      v: '<div class="tbl-wrap"><table class="acc"><thead><tr><th>IP</th><th>首次记录</th><th>最近记录</th></tr></thead><tbody>' + rows + '</tbody></table></div>',
    });
  }

  const html = '<div class="acc-detail-grid">' + items.map(item =>
    '<div class="acc-detail-item' + (item.wide ? ' wide' : '') + '">' +
      '<div class="acc-detail-k">' + esc(item.k) + '</div>' +
      '<div class="acc-detail-v' + (item.mono ? ' mono' : '') + '">' + (item.raw ? item.v : esc(item.v)) + '</div>' +
      (item.sub ? '<div class="acc-detail-sub">' + esc(item.sub) + '</div>' : '') +
    '</div>'
  ).join('') + '</div>';
  setHTML($('accDetailBody'), html);
}

async function openAccountDetail(uid) {
  const veil = $('accDetailVeil');
  if (!veil) return;
  if ($('accDetailTitle')) $('accDetailTitle').textContent = '账号详情';
  if ($('accDetailSub')) $('accDetailSub').textContent = 'uid: ' + uid;
  setHTML($('accDetailBody'), '<div class="empty">读取中…</div>');
  veil.classList.add('on');
  try {
    const data = await api('accounts/' + encodeURIComponent(uid) + '/detail');
    renderAccountDetail(data);
  } catch (e) {
    setHTML($('accDetailBody'), '<div class="empty">读取失败：' + esc(e.message || e) + '</div>');
  }
}

function closeAccountDetail() {
  if ($('accDetailVeil')) $('accDetailVeil').classList.remove('on');
}

if ($('btnAccDetailClose')) $('btnAccDetailClose').onclick = closeAccountDetail;
if ($('accDetailVeil')) {
  $('accDetailVeil').addEventListener('click', ev => {
    if (ev.target === $('accDetailVeil')) closeAccountDetail();
  });
}
if ($('accBody')) {
  $('accBody').addEventListener('click', ev => {
    const b = ev.target && ev.target.closest ? ev.target.closest('button[data-a="detail"]') : null;
    if (!b) return;
    ev.stopImmediatePropagation();
    openAccountDetail(b.dataset.u);
  }, true);
}

/* ── 导入时间排序 / 代理均衡 / 11140 熔断设置 ─────────────────────────────── */
var accImportSort = 'desc';
if ($('thAccImported')) {
  $('thAccImported').onclick = () => {
    accImportSort = accImportSort === 'desc' ? 'asc' : 'desc';
    if ($('accImportSortMark')) $('accImportSortMark').textContent = accImportSort === 'desc' ? '↓' : '↑';
    renderAccounts(lastAccountsList);
  };
}

function installProxyIPReuse() {
  const strategy = $('proxyBalanceStrategy'), result = $('proxyBalanceResult');
  if (!strategy || !result || strategy.querySelector('option[value="reuse_ip"]')) return;
  const option = document.createElement('option');
  option.value = 'reuse_ip';
  option.textContent = '换池复用历史出口 IP';
  strategy.appendChild(option);
  const note = document.createElement('div');
  note.className = 'note';
  note.id = 'proxyReuseIPNote';
  note.textContent = '请等新池出口 IP 探测完成后再预览。按账号从最近用过的 IP 开始匹配，找不到时保留健康绑定或按负载分配，节点间的账号数可能不均。点击「检测」可立即刷新该节点的出口 IP。';
  note.hidden = strategy.value !== 'reuse_ip';
  result.before(note);
  strategy.addEventListener('change', () => {
    note.hidden = strategy.value !== 'reuse_ip';
    result.textContent = '';
  });
}
installProxyIPReuse();

async function runProxyBalance(dryRun) {
  const preview = $('proxyBalancePreview'), apply = $('proxyBalanceApply'), out = $('proxyBalanceResult');
  const body = { scope: $('proxyBalanceScope').value, strategy: $('proxyBalanceStrategy').value, dry_run: dryRun };
  if (!dryRun && body.strategy === 'rebalance' && !confirm('全量均衡可能更换部分账号的固定出口。确定继续？')) return;
  preview.disabled = apply.disabled = true;
  try {
    const r = await api('proxies/balance', { method: 'POST', body: JSON.stringify(body) });
    const x = r.result || {};
    const realms = Object.entries(x.realms || {}).map(([k, v]) => ({ cn: '国内版', global: '国际版', unknown: '未知域' }[k] || k) + ' ' + v).join('，') || '无';
    const reuse = body.strategy === 'reuse_ip'
      ? '；复用出口 IP ' + (x.reused_ip || 0) + '（其中更早的 IP ' + (x.older_ip || 0) + '），未匹配 ' + (x.accounts - (x.reused_ip || 0)) +
        (x.unknown_ip_proxies ? '；' + x.unknown_ip_proxies + ' 个健康代理的出口 IP 未知' : '')
      : '';
    out.textContent = (dryRun ? '预览' : '已应用') + '：' + x.accounts + ' 个账号 → ' + x.proxies + ' 个健康代理' + reuse +
      '；节点变更 ' + x.changed + '，保留原节点 ' + x.kept +
      '；每个代理 ' + x.min_per_proxy + '–' + x.max_per_proxy + ' 个账号；' + realms +
      (x.skipped_direct ? '；跳过直连 ' + x.skipped_direct : '') + (r.excluded ? '；排除禁用 ' + r.excluded : '') + '。';
    if (!dryRun) {
      toast('代理均衡分配已保存', 'ok');
      await loadProxies(true);
      if (typeof loadOverview === 'function') loadOverview(true);
    }
  } catch (e) {
    out.textContent = (dryRun ? '预览' : '分配') + '失败：' + e.message;
    toast(e.message, 'err');
  } finally { preview.disabled = apply.disabled = false; }
}
if ($('proxyBalancePreview')) $('proxyBalancePreview').onclick = () => runProxyBalance(true);
if ($('proxyBalanceApply')) $('proxyBalanceApply').onclick = () => runProxyBalance(false);

const RESTRICT_FIELDS = {
  restrictHold: ['restriction_hold_seconds', true],
  restrictWindow: ['restriction_wave_window_seconds', true],
  restrictWaveMin: ['restriction_wave_min', false],
  restrictWaveDiv: ['restriction_wave_div', false],
  restrictHoldBase: ['restriction_hold_base_seconds', true],
  restrictHoldMax: ['restriction_hold_max_seconds', true],
  restrictCalm: ['restriction_calm_reset_seconds', true],
};
let restrictLoading = false, restrictDirty = false;

function restrictMinutes(seconds) {
  const n = Number(seconds) || 0;
  return Number.isInteger(n / 60) ? String(n / 60) : String(Math.round(n / 6) / 10);
}
function restrictDuration(seconds) {
  const n = Math.max(0, Number(seconds) || 0);
  if (n >= 3600 && n % 3600 === 0) return n / 3600 + ' 小时';
  if (n >= 60) return restrictMinutes(n) + ' 分钟';
  return n + ' 秒';
}
function restrictCollect() {
  const upstream = {};
  for (const [id, [key, minutes]] of Object.entries(RESTRICT_FIELDS)) {
    const raw = $(id).value.trim();
    const value = Number(raw);
    if (!raw || !Number.isFinite(value)) throw new Error('请填写完整的熔断参数');
    upstream[key] = minutes ? Math.round(value * 60) : Math.trunc(value);
  }
  if (upstream.restriction_wave_window_seconds < 1 || upstream.restriction_hold_base_seconds < 1 || upstream.restriction_hold_max_seconds < 1) throw new Error('统计窗口和暂停时长至少 1 秒');
  if (upstream.restriction_wave_min < 1) throw new Error('触发账号数至少为 1');
  if (upstream.restriction_wave_div < 0 || upstream.restriction_hold_seconds < 0 || upstream.restriction_calm_reset_seconds < 0) throw new Error('参数不能为负数');
  if (upstream.restriction_hold_max_seconds < upstream.restriction_hold_base_seconds) throw new Error('退避上限不能小于首次暂停');
  return upstream;
}
function renderRestrictPreview() {
  const box = $('restrictPreview');
  if (!box) return;
  try {
    const u = restrictCollect();
    if (!u.restriction_hold_seconds) { box.textContent = '当前预览：域级暂停已关闭；命中 11140 的请求仍会立即停止换号。'; return; }
    const cap = Math.min(u.restriction_hold_max_seconds, u.restriction_hold_seconds), seq = [];
    let pause = Math.min(u.restriction_hold_base_seconds, cap);
    for (let i = 0; i < 6; i++) {
      if (!seq.includes(pause)) seq.push(pause);
      if (pause >= cap) break;
      pause = Math.min(pause * 2, cap);
    }
    const threshold = u.restriction_wave_div ? 'max(' + u.restriction_wave_min + '，可用号数 ÷ ' + u.restriction_wave_div + ')' : u.restriction_wave_min;
    box.textContent = '当前预览：' + restrictDuration(u.restriction_wave_window_seconds) + '内同一域有 ' + threshold + ' 个不同账号受限即熔断；暂停 ' + seq.map(restrictDuration).join(' → ') + '。';
  } catch (e) { box.textContent = e.message; }
}
function renderRestrictionStatus(st) {
  const names = { cn: '国内版', global: '国际版' };
  setHTML($('restrictStatus'), ['cn', 'global'].map(realm => {
    const x = (st.realms || {})[realm] || {};
    const value = x.paused ? '暂停 ' + restrictDuration(x.remaining_seconds) : '正常';
    const meta = '窗口内 ' + (x.hits || 0) + '/' + (x.threshold || st.wave_min || 0) + ' · 可用 ' + (x.healthy || 0) + ' · 连续 ' + (x.streak || 0);
    return '<div class="st"><span class="k">' + names[realm] + '</span><span class="v ' + (x.paused ? 'bad' : 'ok') + '">' + esc(value) + '</span><span class="k">' + esc(meta) + '</span></div>';
  }).join(''));
}
async function loadRestriction(quiet = false) {
  if (restrictLoading) return;
  restrictLoading = true;
  try {
    const [cfgResp, status] = await Promise.all([api('config'), api('restriction')]);
    const upstream = cfgResp.config?.upstream || {}, managed = new Set(cfgResp.environment_managed_fields || []);
    if (!restrictDirty) {
      for (const [id, [key, minutes]] of Object.entries(RESTRICT_FIELDS)) {
        $(id).value = minutes ? restrictMinutes(upstream[key]) : String(upstream[key] ?? '');
        $(id).disabled = managed.has('upstream.' + key);
        $(id).title = $(id).disabled ? '由环境变量托管，面板保存不会覆盖运行值' : '';
      }
    }
    renderRestrictionStatus(status);
    renderRestrictPreview();
    $('restrictNote').textContent = '运行中策略已加载';
  } catch (e) {
    $('restrictNote').textContent = '读取失败：' + e.message;
    if (!quiet) toast(e.message, 'err');
  } finally { restrictLoading = false; }
}
async function saveRestriction(ev) {
  ev.preventDefault();
  const btn = $('restrictSave');
  btn.disabled = true;
  try {
    const upstream = restrictCollect();
    const r = await api('config', { method: 'POST', body: JSON.stringify({ upstream }) });
    if ((r.restart_required || []).some(f => f.startsWith('upstream.restriction_'))) throw new Error('服务端仍要求重启，请检查运行版本');
    restrictDirty = false;
    toast('风控熔断参数已保存并立即生效', 'ok');
    await loadRestriction(true);
  } catch (e) { toast('保存失败：' + e.message, 'err'); }
  finally { btn.disabled = false; }
}
if ($('restrictForm')) {
  $('restrictForm').onsubmit = saveRestriction;
  $('restrictForm').oninput = () => { restrictDirty = true; renderRestrictPreview(); };
}
if ($('restrictRecommended')) $('restrictRecommended').onclick = () => {
  const values = { restrictHold: 30, restrictWindow: 15, restrictWaveMin: 3, restrictWaveDiv: 0, restrictHoldBase: 5, restrictHoldMax: 30, restrictCalm: 30 };
  for (const [id, value] of Object.entries(values)) if (!$(id).disabled) $(id).value = value;
  restrictDirty = true;
  renderRestrictPreview();
};
if ($('restrictDefault')) $('restrictDefault').onclick = () => {
  const values = { restrictHold: 30, restrictWindow: 15, restrictWaveMin: 2, restrictWaveDiv: 10, restrictHoldBase: 0.5, restrictHoldMax: 10, restrictCalm: 30 };
  for (const [fieldId, fieldVal] of Object.entries(values)) if (!$(fieldId).disabled) $(fieldId).value = fieldVal;
  restrictDirty = true;
  renderRestrictPreview();
};

/* ── 负载均衡独立配置卡（预设 + 局部热保存） ─────────────────────────────── */
const BALANCE_PRESETS = {
  recommended: {
    selection_strategy: 'least_loaded',
    session_assign_strategy: 'least_loaded',
    ttl: '10m',
    session_active_window: '5m',
    session_soft_cap_ratio: '1.8',
  },
  default: {
    selection_strategy: 'weighted',
    session_assign_strategy: 'hash',
    ttl: '30m',
    session_active_window: '5m',
    session_soft_cap_ratio: '0',
  },
};

const BALANCE_FIELD_NAMES = [
  'selection_strategy',
  'session_assign_strategy',
  'ttl',
  'session_active_window',
  'session_soft_cap_ratio',
];

function matchBalancePreset(vals, preset) {
  const ratioCur = Number(vals.session_soft_cap_ratio || 0);
  const ratioWant = Number(preset.session_soft_cap_ratio || 0);
  return vals.selection_strategy === preset.selection_strategy &&
    vals.session_assign_strategy === preset.session_assign_strategy &&
    vals.ttl === preset.ttl &&
    vals.session_active_window === preset.session_active_window &&
    Number.isFinite(ratioCur) && Math.abs(ratioCur - ratioWant) < 1e-9;
}

function renderBalanceHint(pendingNotice) {
  const hint = $('cfgBalanceHint');
  const form = $('cfgForm');
  if (!hint || !form || !form.elements) return;
  const vals = {};
  const locked = [];
  for (const fieldName of BALANCE_FIELD_NAMES) {
    const elem = form.elements[fieldName];
    if (!elem) continue;
    vals[fieldName] = String(elem.value ?? '').trim();
    if (elem.disabled) locked.push(fieldName);
  }
  let modeLabel = '自定义策略';
  if (matchBalancePreset(vals, BALANCE_PRESETS.recommended)) modeLabel = '推荐均衡 + 护缓存';
  else if (matchBalancePreset(vals, BALANCE_PRESETS.default)) modeLabel = '原版默认';
  const ratioText = Number(vals.session_soft_cap_ratio) > 0 ? '软水位 ' + vals.session_soft_cap_ratio + '×' : '软水位关闭';
  const summary = '当前模式：' + modeLabel + '（选号 ' + (vals.selection_strategy || 'weighted') +
    ' · 新会话 ' + (vals.session_assign_strategy || 'hash') +
    ' · TTL ' + (vals.ttl || '30m') +
    ' · 热窗口 ' + (vals.session_active_window || '5m') +
    ' · ' + ratioText + '）';
  const extra = [];
  if (pendingNotice) extra.push(pendingNotice);
  if (locked.length) extra.push('环境变量托管中：' + locked.join('、'));
  hint.textContent = extra.length ? summary + ' — ' + extra.join('；') : summary;
}

function applyBalancePreset(kind) {
  const preset = BALANCE_PRESETS[kind];
  const form = $('cfgForm');
  if (!preset || !form || !form.elements) return;
  let skipped = 0;
  for (const [fieldName, fieldVal] of Object.entries(preset)) {
    const elem = form.elements[fieldName];
    if (!elem) continue;
    if (elem.disabled) { skipped++; continue; }
    elem.value = fieldVal;
  }
  markDurationFields();
  const label = kind === 'recommended' ? '已填入推荐值' : '已填入原版默认值';
  const note = label + (skipped ? '（已跳过 ' + skipped + ' 项环境变量托管字段）' : '') + '，请点击「保存此项」立即生效';
  renderBalanceHint(note);
}

async function saveBalanceConfig() {
  const form = $('cfgForm');
  const btn = $('btnBalanceSave');
  if (!form || !form.elements) return;
  markDurationFields();
  for (const durName of ['ttl', 'session_active_window']) {
    if (durationBad(durName)) {
      const badEl = form.elements[durName];
      if (badEl) badEl.focus();
      toast('时长格式无效：' + DURATION_TIP, 'err');
      return;
    }
  }
  const poolPatch = {};
  const stickyPatch = {};
  const selEl = form.elements['selection_strategy'];
  if (selEl && !selEl.disabled && selEl.value.trim()) poolPatch.selection_strategy = selEl.value.trim();
  const ttlEl = form.elements['ttl'];
  if (ttlEl && !ttlEl.disabled && ttlEl.value.trim()) stickyPatch.ttl = ttlEl.value.trim();
  const assignEl = form.elements['session_assign_strategy'];
  if (assignEl && !assignEl.disabled && assignEl.value.trim()) stickyPatch.assign_strategy = assignEl.value.trim();
  const winEl = form.elements['session_active_window'];
  if (winEl && !winEl.disabled && winEl.value.trim()) stickyPatch.active_window = winEl.value.trim();
  const ratioEl = form.elements['session_soft_cap_ratio'];
  if (ratioEl && !ratioEl.disabled && ratioEl.value.trim() !== '') {
    const ratioNum = Number(ratioEl.value.trim());
    if (!Number.isFinite(ratioNum) || ratioNum < 0 || (ratioNum > 0 && ratioNum < 1)) {
      ratioEl.focus();
      toast('过载软水位倍率须为 0（关闭）或 ≥ 1.0', 'err');
      return;
    }
    stickyPatch.soft_cap_ratio = ratioNum;
  }
  const payload = {};
  if (Object.keys(poolPatch).length) payload.pool = poolPatch;
  if (Object.keys(stickyPatch).length) payload.session_sticky = stickyPatch;
  if (!Object.keys(payload).length) {
    toast('当前负载均衡字段均由环境变量托管，无需保存', 'warn');
    return;
  }
  if (btn) { btn.disabled = true; btn.textContent = '保存中…'; }
  try {
    const resp = await api('config', { method: 'POST', body: JSON.stringify(payload) });
    const pending = (resp.restart_required || []).filter(item =>
      item === 'pool.selection_strategy' || item.startsWith('session_sticky.'));
    if (pending.length) toast('已保存，但有项仍需重启：' + pending.join('、'), 'warn');
    else toast('负载均衡与缓存策略已保存并立即生效', 'ok');
    await loadConfig();
  } catch (err) {
    toast('保存失败：' + (err.message || err), 'err');
  } finally {
    if (btn) { btn.disabled = false; btn.textContent = '保存此项'; }
  }
}

/* ── 托管工具探测保护（hosted_probe，热生效） ───────────────────────────── */
const HOSTED_PROBE_PRESETS = {
  recommended: { timeout_seconds: 20, effort: 'low', early_stop: true },
  default: { timeout_seconds: 0, effort: '', early_stop: false },
};
let hostedProbeDirty = false;

function hostedProbeSame(left, right) {
  return left.timeout_seconds === right.timeout_seconds &&
    left.effort === right.effort && left.early_stop === right.early_stop;
}
function readHostedProbe() {
  const timeoutRaw = String($('hostedProbeTimeout').value ?? '').trim();
  return {
    timeout_seconds: timeoutRaw === '' ? NaN : Number(timeoutRaw),
    effort: String($('hostedProbeEffort').value || ''),
    early_stop: $('hostedProbeEarlyStop').value !== 'false',
  };
}
function fillHostedProbe(values) {
  $('hostedProbeTimeout').value = String(values.timeout_seconds ?? 0);
  $('hostedProbeEffort').value = values.effort || '';
  $('hostedProbeEarlyStop').value = values.early_stop ? 'true' : 'false';
}
function renderHostedProbeHint(pendingNotice) {
  const hint = $('hostedProbeHint');
  if (!hint) return;
  const values = readHostedProbe();
  let modeLabel = '自定义';
  if (hostedProbeSame(values, HOSTED_PROBE_PRESETS.recommended)) modeLabel = '推荐保护';
  else if (hostedProbeSame(values, HOSTED_PROBE_PRESETS.default)) modeLabel = '原版默认（无保护）';
  const summary = '当前：' + modeLabel + '（探测超时 ' + (values.timeout_seconds > 0 ? values.timeout_seconds + ' 秒' : '不限') +
    ' · 档位 ' + (values.effort || '沿用请求') + ' · 提前结束' + (values.early_stop ? '开启' : '关闭') + '）';
  hint.textContent = pendingNotice ? summary + ' — ' + pendingNotice : summary;
}
async function loadHostedProbe() {
  if (!$('hostedProbeBox') || hostedProbeDirty) return;
  try {
    const resp = await api('config');
    if (hostedProbeDirty) return;
    fillHostedProbe(resp.config?.hosted_probe || HOSTED_PROBE_PRESETS.recommended);
    renderHostedProbeHint();
  } catch (err) {
    if ($('hostedProbeHint')) $('hostedProbeHint').textContent = '读取失败：' + (err.message || err);
  }
}
function applyHostedProbePreset(kind) {
  const preset = HOSTED_PROBE_PRESETS[kind];
  if (!preset) return;
  fillHostedProbe(preset);
  hostedProbeDirty = true;
  renderHostedProbeHint((kind === 'recommended' ? '已填入推荐值' : '已填入原版默认值') + '，请点击「保存并立即生效」');
}
async function saveHostedProbe() {
  const btn = $('btnHostedProbeSave');
  const values = readHostedProbe();
  if (!Number.isInteger(values.timeout_seconds) || values.timeout_seconds < 0 || values.timeout_seconds > 600) {
    $('hostedProbeTimeout').focus();
    toast('探测超时须为 0–600 的整数秒（0 = 不限）', 'err');
    return;
  }
  if (btn) { btn.disabled = true; btn.textContent = '保存中…'; }
  try {
    const resp = await api('config', { method: 'POST', body: JSON.stringify({ hosted_probe: values }) });
    const pending = (resp.restart_required || []).filter(item => String(item).startsWith('hosted_probe.'));
    if (pending.length) toast('已保存，但有项仍需重启：' + pending.join('、'), 'warn');
    else toast('托管工具探测保护已保存并立即生效', 'ok');
    hostedProbeDirty = false;
    await loadHostedProbe();
  } catch (err) {
    toast('保存失败：' + (err.message || err), 'err');
  } finally {
    if (btn) { btn.disabled = false; btn.textContent = '保存并立即生效'; }
  }
}

if (typeof loadConfig === 'function') {
  const _forkOrigLoadConfig = loadConfig;
  loadConfig = async function () {
    const result = await _forkOrigLoadConfig();
    renderBalanceHint();
    loadHostedProbe();
    return result;
  };
}
if ($('btnCfgReload')) $('btnCfgReload').onclick = () => { hostedProbeDirty = false; return loadConfig(); };
if ($('btnBalanceRecommended')) $('btnBalanceRecommended').onclick = () => applyBalancePreset('recommended');
if ($('btnBalanceDefault')) $('btnBalanceDefault').onclick = () => applyBalancePreset('default');
if ($('btnBalanceSave')) $('btnBalanceSave').onclick = () => saveBalanceConfig();
if ($('cfgBalanceBox')) {
  $('cfgBalanceBox').addEventListener('input', () => renderBalanceHint());
  $('cfgBalanceBox').addEventListener('change', () => renderBalanceHint());
}
if ($('btnHostedProbeRecommended')) $('btnHostedProbeRecommended').onclick = () => applyHostedProbePreset('recommended');
if ($('btnHostedProbeDefault')) $('btnHostedProbeDefault').onclick = () => applyHostedProbePreset('default');
if ($('btnHostedProbeSave')) $('btnHostedProbeSave').onclick = () => saveHostedProbe();
if ($('hostedProbeBox')) {
  $('hostedProbeBox').addEventListener('input', () => { hostedProbeDirty = true; renderHostedProbeHint(); });
  $('hostedProbeBox').addEventListener('change', () => { hostedProbeDirty = true; renderHostedProbeHint(); });
}

/* ── 代理池低耦合批量删除 / 一键解绑删除 ────────────────────────────────── */
const proxySelectedIDs = new Set();
let proxyBatchBusy = false;
let proxyBatchDelegated = false;

function isRealNode(el) {
  return Boolean(el && typeof el === 'object' && el.nodeType === 1);
}

function ensureProxyBatchStyle() {
  if (typeof document === 'undefined' || !isRealNode(document.head) || typeof document.createElement !== 'function') return;
  if (isRealNode($('forkProxyBatchStyle'))) return;
  const st = document.createElement('style');
  if (!isRealNode(st)) return;
  st.id = 'forkProxyBatchStyle';
  st.textContent =
    '.proxy-batch-bar{display:flex;flex-wrap:wrap;align-items:center;gap:8px;padding:0 18px 12px}' +
    '.proxy-batch-bar .proxy-batch-info{font-size:12.5px;color:var(--ink-2);margin-right:auto}' +
    '.proxy-sel-col{width:34px;text-align:center;padding-left:12px!important;padding-right:4px!important}' +
    '.proxy-sel-col input[type="checkbox"]{cursor:pointer}';
  document.head.appendChild(st);
}

function proxyRealmBindingsOf(id) {
  const realms = (proxyData && proxyData.realms) || {};
  const out = [];
  for (const r of ['cn', 'global']) {
    const b = realms[r];
    if (b && b.mode === 'fixed' && b.proxy_id === id) out.push(r);
  }
  return out;
}

function proxyVisibleListForBatch() {
  const list = (proxyData && proxyData.proxies) || [];
  const region = typeof proxyRegion === 'string' ? proxyRegion : '';
  if (!region) return list;
  const keyFn = typeof proxyRegionKey === 'function' ? proxyRegionKey : (p => String(p?.region_key || ''));
  return list.filter(p => region === '__unknown__' ? !keyFn(p) : keyFn(p) === region);
}

function formatRealmLabels(realms) {
  const names = { cn: '国内版', global: '国际版' };
  return (realms || []).map(r => names[r] || r).join('、');
}

function buildBatchDeleteConfirmText(label, preview) {
  const lines = [label + '：将删除 ' + preview.deleted + ' 个代理'];
  const unbindParts = [];
  if (preview.unbound_accounts > 0) unbindParts.push(preview.unbound_accounts + ' 个账号绑定');
  if (preview.unbound_realms && preview.unbound_realms.length) {
    unbindParts.push(preview.unbound_realms.length + ' 个分区默认出口（' + formatRealmLabels(preview.unbound_realms) + '）');
  }
  if (unbindParts.length) {
    lines.push('将自动解除 ' + unbindParts.join('、') + '，解除后账号恢复默认随机/直连（显式直连账号不受影响）。');
  }
  lines.push('删除后代理池剩余 ' + preview.remaining + ' 个代理。确定继续？');
  return lines.join('\n');
}

function setProxyBatchDisabled(disabled) {
  for (const id of [
    'proxyBatchSelectFiltered', 'proxyBatchClearSel', 'proxyBatchDeleteSel',
    'proxyBatchDeleteUnhealthy', 'proxyBatchDeleteDisabled', 'proxyBatchDeleteRegion', 'proxyBatchDeleteAll',
  ]) {
    const btn = $(id);
    if (isRealNode(btn)) btn.disabled = disabled;
  }
}

async function runProxyBatchDelete(reqBody, label, triggerBtn) {
  if (proxyBatchBusy) return;
  proxyBatchBusy = true;
  if (triggerBtn) triggerBtn.disabled = true;
  setProxyBatchDisabled(true);
  try {
    const preResp = await api('proxies/batch-delete', {
      method: 'POST',
      body: JSON.stringify(Object.assign({}, reqBody, { dry_run: true })),
    });
    const preview = preResp && preResp.result;
    if (!preview || !preview.deleted) {
      toast('没有可删除的代理', 'warn');
      return;
    }
    if (typeof confirm === 'function' && !confirm(buildBatchDeleteConfirmText(label, preview))) {
      return;
    }
    const resp = await api('proxies/batch-delete', {
      method: 'POST',
      body: JSON.stringify(Object.assign({}, reqBody, { dry_run: false })),
    });
    const res = (resp && resp.result) || {};
    const deletedIds = Array.isArray(res.deleted_ids) ? res.deleted_ids : [];
    for (const id of deletedIds) proxySelectedIDs.delete(id);
    if (typeof proxyEditID !== 'undefined' && proxyEditID && deletedIds.includes(proxyEditID)) {
      proxyEditID = null;
      if (isRealNode($('proxyEditor'))) $('proxyEditor').hidden = true;
    }
    const extra = [];
    if (res.unbound_accounts > 0) extra.push('自动解绑 ' + res.unbound_accounts + ' 个账号');
    if (res.unbound_realms && res.unbound_realms.length) extra.push('清除分区默认 ' + formatRealmLabels(res.unbound_realms));
    toast('已删除 ' + (res.deleted || 0) + ' 个代理' + (extra.length ? '（' + extra.join('，') + '）' : ''), 'ok');
    if (typeof loadProxies === 'function') await loadProxies(true);
    if (typeof loadOverview === 'function') loadOverview(true);
  } catch (e) {
    toast('删除失败：' + (e && e.message ? e.message : e), 'err');
  } finally {
    proxyBatchBusy = false;
    if (triggerBtn) triggerBtn.disabled = false;
    syncProxyBatchToolbar();
  }
}

function ensureProxyBatchContainers() {
  const viewEl = $('view-proxies');
  if (!isRealNode(viewEl) || typeof viewEl.querySelector !== 'function') return false;
  ensureProxyBatchStyle();

  const bleed = viewEl.querySelector('.proxy-section.bleed');
  const tblWrap = bleed && typeof bleed.querySelector === 'function' ? bleed.querySelector('.tbl-wrap') : null;
  if (isRealNode(bleed) && isRealNode(tblWrap) && !isRealNode($('proxyBatchBar')) && typeof document.createElement === 'function') {
    const bar = document.createElement('div');
    bar.id = 'proxyBatchBar';
    bar.className = 'proxy-batch-bar';
    setHTML(bar,
      '<span class="proxy-batch-info" id="proxyBatchInfo">未选择代理</span>' +
      '<button type="button" class="xs ghost" id="proxyBatchSelectFiltered">全选筛选</button>' +
      '<button type="button" class="xs ghost" id="proxyBatchClearSel">清空选择</button>' +
      '<button type="button" class="xs danger" id="proxyBatchDeleteSel">删除所选</button>' +
      '<button type="button" class="xs danger" id="proxyBatchDeleteUnhealthy">删除异常</button>' +
      '<button type="button" class="xs danger" id="proxyBatchDeleteDisabled" hidden>删除停用</button>' +
      '<button type="button" class="xs danger" id="proxyBatchDeleteRegion" hidden>删除当前地区</button>' +
      '<button type="button" class="xs danger" id="proxyBatchDeleteAll">一键清空代理池</button>');
    bleed.insertBefore(bar, tblWrap);

    $('proxyBatchSelectFiltered').onclick = () => {
      for (const p of proxyVisibleListForBatch()) proxySelectedIDs.add(p.id);
      syncProxyBatchCheckboxes();
      syncProxyBatchToolbar();
    };
    $('proxyBatchClearSel').onclick = () => {
      proxySelectedIDs.clear();
      syncProxyBatchCheckboxes();
      syncProxyBatchToolbar();
    };
    $('proxyBatchDeleteSel').onclick = () => {
      const ids = [...proxySelectedIDs];
      if (!ids.length) return;
      runProxyBatchDelete({ ids, unbind: true }, '批量删除所选代理', $('proxyBatchDeleteSel'));
    };
    $('proxyBatchDeleteUnhealthy').onclick = () =>
      runProxyBatchDelete({ scope: 'unhealthy', unbind: true }, '删除全部异常代理', $('proxyBatchDeleteUnhealthy'));
    $('proxyBatchDeleteDisabled').onclick = () =>
      runProxyBatchDelete({ scope: 'disabled', unbind: true }, '删除全部停用代理', $('proxyBatchDeleteDisabled'));
    $('proxyBatchDeleteRegion').onclick = () => {
      const region = typeof proxyRegion === 'string' ? proxyRegion : '';
      if (!region) return;
      runProxyBatchDelete({ scope: 'region', region, unbind: true }, '删除当前地区代理', $('proxyBatchDeleteRegion'));
    };
    $('proxyBatchDeleteAll').onclick = () =>
      runProxyBatchDelete({ scope: 'all', unbind: true }, '一键清空代理池', $('proxyBatchDeleteAll'));
  }

  const headRow = viewEl.querySelector('.proxy-table thead tr');
  if (isRealNode(headRow) && !isRealNode($('proxySelectAllPage')) && typeof document.createElement === 'function') {
    const th = document.createElement('th');
    th.className = 'proxy-sel-col';
    setHTML(th, '<input type="checkbox" id="proxySelectAllPage" aria-label="全选本页代理" title="全选本页代理">');
    headRow.insertBefore(th, headRow.firstChild);
    const allCb = $('proxySelectAllPage');
    if (isRealNode(allCb)) {
      allCb.onchange = () => {
        const body = $('proxyBody');
        if (!isRealNode(body) || typeof body.querySelectorAll !== 'function') return;
        for (const cb of body.querySelectorAll('input[data-proxy-select]')) {
          const id = cb.dataset.proxySelect;
          if (!id) continue;
          cb.checked = allCb.checked;
          if (allCb.checked) proxySelectedIDs.add(id);
          else proxySelectedIDs.delete(id);
        }
        syncProxyBatchToolbar();
      };
    }
  }

  if (!proxyBatchDelegated && isRealNode($('proxyBody'))) {
    proxyBatchDelegated = true;
    $('proxyBody').addEventListener('change', ev => {
      const target = ev.target;
      if (!target || typeof target.matches !== 'function' || !target.matches('input[data-proxy-select]')) return;
      const id = target.dataset.proxySelect;
      if (!id) return;
      if (target.checked) proxySelectedIDs.add(id);
      else proxySelectedIDs.delete(id);
      syncProxyBatchToolbar();
    });
    // 捕获阶段拦截已绑定代理的单行删除：自动解绑并删除，无需先手动逐个解绑账号/分区。
    $('proxyBody').addEventListener('click', ev => {
      const btn = ev.target && typeof ev.target.closest === 'function'
        ? ev.target.closest('button[data-proxy-action="remove"]') : null;
      if (!btn) return;
      const id = btn.dataset && btn.dataset.id;
      if (!id) return;
      const item = ((proxyData && proxyData.proxies) || []).find(p => p.id === id);
      if (!item) return;
      const hasBindings = (Number(item.bound_count) || 0) > 0 || proxyRealmBindingsOf(id).length > 0;
      if (!hasBindings) return;
      ev.stopImmediatePropagation();
      ev.preventDefault();
      runProxyBatchDelete({ ids: [id], unbind: true }, '解绑并删除代理「' + (item.name || id) + '」', btn);
    }, true);
  }
  return true;
}

function syncProxyBatchCheckboxes() {
  const body = $('proxyBody');
  if (!isRealNode(body) || typeof body.querySelectorAll !== 'function') return;
  for (const cb of body.querySelectorAll('input[data-proxy-select]')) {
    cb.checked = proxySelectedIDs.has(cb.dataset.proxySelect);
  }
}

function syncProxyBatchToolbar() {
  const list = (proxyData && proxyData.proxies) || [];
  const visible = proxyVisibleListForBatch();
  const unhealthyCount = list.filter(p => p.enabled && p.status === 'unhealthy').length;
  const disabledCount = list.filter(p => !p.enabled).length;
  const selectedCount = proxySelectedIDs.size;
  const region = typeof proxyRegion === 'string' ? proxyRegion : '';

  const info = $('proxyBatchInfo');
  if (isRealNode(info)) {
    info.textContent = selectedCount > 0
      ? ('已选 ' + selectedCount + ' / ' + list.length + ' 个代理（删除将自动解绑关联账号与分区）')
      : ('共 ' + list.length + ' 个代理 · 可多选批量删除，或直接点行尾垃圾桶解绑并删除');
  }
  const selFiltered = $('proxyBatchSelectFiltered');
  if (isRealNode(selFiltered)) {
    selFiltered.disabled = proxyBatchBusy || !visible.length;
    selFiltered.textContent = region ? ('全选本地区 (' + visible.length + ')') : ('全选全部 (' + visible.length + ')');
  }
  const clearSel = $('proxyBatchClearSel');
  if (isRealNode(clearSel)) clearSel.disabled = proxyBatchBusy || selectedCount === 0;
  const delSel = $('proxyBatchDeleteSel');
  if (isRealNode(delSel)) {
    delSel.disabled = proxyBatchBusy || selectedCount === 0;
    delSel.textContent = selectedCount > 0 ? ('删除所选 (' + selectedCount + ')') : '删除所选';
  }
  const delUnhealthy = $('proxyBatchDeleteUnhealthy');
  if (isRealNode(delUnhealthy)) {
    delUnhealthy.disabled = proxyBatchBusy || unhealthyCount === 0;
    delUnhealthy.textContent = unhealthyCount > 0 ? ('删除异常 (' + unhealthyCount + ')') : '删除异常';
  }
  const delDisabled = $('proxyBatchDeleteDisabled');
  if (isRealNode(delDisabled)) {
    delDisabled.hidden = disabledCount === 0;
    delDisabled.disabled = proxyBatchBusy || disabledCount === 0;
    delDisabled.textContent = '删除停用 (' + disabledCount + ')';
  }
  const delRegion = $('proxyBatchDeleteRegion');
  if (isRealNode(delRegion)) {
    delRegion.hidden = !region || visible.length === 0;
    delRegion.disabled = proxyBatchBusy || !region || visible.length === 0;
    delRegion.textContent = '删除当前地区 (' + visible.length + ')';
  }
  const delAll = $('proxyBatchDeleteAll');
  if (isRealNode(delAll)) {
    delAll.disabled = proxyBatchBusy || list.length === 0;
    delAll.textContent = list.length > 0 ? ('一键清空代理池 (' + list.length + ')') : '一键清空代理池';
  }

  const allCb = $('proxySelectAllPage');
  const body = $('proxyBody');
  if (isRealNode(allCb) && isRealNode(body) && typeof body.querySelectorAll === 'function') {
    const pageBoxes = [...body.querySelectorAll('input[data-proxy-select]')];
    const checkedOnPage = pageBoxes.filter(cb => cb.checked).length;
    allCb.disabled = pageBoxes.length === 0;
    allCb.checked = pageBoxes.length > 0 && checkedOnPage === pageBoxes.length;
    allCb.indeterminate = checkedOnPage > 0 && checkedOnPage < pageBoxes.length;
  }
}

function enhanceProxyBatchUI() {
  if (!ensureProxyBatchContainers()) return;
  const list = (proxyData && proxyData.proxies) || [];
  const byId = new Map(list.map(p => [p.id, p]));
  for (const id of [...proxySelectedIDs]) {
    if (!byId.has(id)) proxySelectedIDs.delete(id);
  }
  const body = $('proxyBody');
  if (isRealNode(body) && typeof body.querySelectorAll === 'function') {
    for (const tr of body.querySelectorAll('tr')) {
      const spanCell = tr.querySelector && tr.querySelector('td[colspan="9"]');
      if (spanCell) {
        spanCell.setAttribute('colspan', '10');
        continue;
      }
      const removeBtn = tr.querySelector && tr.querySelector('button[data-proxy-action="remove"]');
      const id = removeBtn && removeBtn.dataset ? removeBtn.dataset.id : '';
      if (!id) continue;
      if (!tr.querySelector('input[data-proxy-select]') && typeof document.createElement === 'function') {
        const td = document.createElement('td');
        td.className = 'proxy-sel-col';
        const checked = proxySelectedIDs.has(id) ? ' checked' : '';
        const item = byId.get(id);
        setHTML(td, '<input type="checkbox" data-proxy-select="' + esc(id) + '" aria-label="' +
          esc('选择 ' + ((item && item.name) || id)) + '"' + checked + '>');
        tr.insertBefore(td, tr.firstChild);
      }
      const item = byId.get(id);
      if (item && removeBtn) {
        const boundCount = Number(item.bound_count) || 0;
        const realms = proxyRealmBindingsOf(id);
        if (boundCount > 0 || realms.length > 0) {
          removeBtn.disabled = false;
          const parts = [];
          if (boundCount > 0) parts.push(boundCount + ' 个账号');
          if (realms.length > 0) parts.push('分区默认 ' + formatRealmLabels(realms));
          const tip = '一键解绑并删除（当前已绑 ' + parts.join('、') + '）';
          removeBtn.title = tip;
          removeBtn.setAttribute('aria-label', tip + ' ' + (item.name || id));
        }
      }
    }
  }
  syncProxyBatchToolbar();
}

/* ── 账号池代理状态同步与待检测区分（低耦合修复上游 overviewSig 漏算 proxy_pool） ── */
let _forkLastProxyAccSig = '';

function proxyPoolAccountSig(pd) {
  if (!pd) return '';
  const proxies = (Array.isArray(pd.proxies) ? pd.proxies : []).map(p => [
    p.id || '', p.name || '', p.enabled ? 1 : 0, p.status || '', p.region_key || '', p.region_label || '',
    p.exit?.ip || '', proxyAuthFailed(p),
  ]);
  return JSON.stringify([proxies, pd.bindings || {}, pd.realms || {}]);
}

function syncAccountProxyRender() {
  if (typeof renderAccounts !== 'function' || typeof overviewData === 'undefined' || !overviewData || !Array.isArray(overviewData.accounts)) return;
  const sig = proxyPoolAccountSig(typeof proxyData !== 'undefined' ? proxyData : null);
  if (sig !== _forkLastProxyAccSig) {
    renderAccounts(overviewData.accounts);
  }
}

if (typeof accountProxyHTML === 'function') {
  const _forkOrigAccountProxyHTML = accountProxyHTML;
  accountProxyHTML = function (uid) {
    const html = _forkOrigAccountProxyHTML(uid);
    if (!html || typeof proxyData === 'undefined' || !proxyData) return html;
    const binding = proxyData.bindings && proxyData.bindings[uid];
    if (!binding || binding.mode !== 'fixed') return html;
    const list = Array.isArray(proxyData.proxies) ? proxyData.proxies : [];
    const selected = list.find(p => p.id === binding.proxy_id);
    if (selected && proxyAuthFailed(selected)) {
      const error = '<span class="proxy-binding-error">代理认证失败（HTTP 407）</span>';
      if (selected.status === 'healthy') return html.replace('</select>', '</select>' + error);
      return html.replace('<span class="proxy-binding-error">绑定代理不可用</span>', error);
    }
    if (selected && selected.enabled && selected.status === 'pending') {
      return html.replace(
        '<span class="proxy-binding-error">绑定代理不可用</span>',
        '<span class="proxy-binding-error" style="color:var(--warn)">绑定代理待检测</span>'
      );
    }
    return html;
  };
}

if (typeof renderAccounts === 'function') {
  const _forkOrigRenderAccounts = renderAccounts;
  renderAccounts = function (list) {
    _forkLastProxyAccSig = proxyPoolAccountSig(typeof proxyData !== 'undefined' ? proxyData : null);
    return _forkOrigRenderAccounts(list);
  };
}

if (typeof loadOverview === 'function') {
  const _forkOrigLoadOverview = loadOverview;
  loadOverview = async function (quiet) {
    const res = await _forkOrigLoadOverview(quiet);
    syncAccountProxyRender();
    return res;
  };
}
