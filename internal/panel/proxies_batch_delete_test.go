package panel

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"github.com/misakano7545/workbuddy2api-panel/internal/auth"
	"github.com/misakano7545/workbuddy2api-panel/internal/pool"
	"github.com/misakano7545/workbuddy2api-panel/internal/proxypool"
)

func TestProxyBatchDeleteAPI(t *testing.T) {
	manager, err := proxypool.New("", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer manager.Close()

	imported, err := manager.Import("http://127.0.0.1:19101\nhttp://127.0.0.1:19102")
	if err != nil || len(imported) != 2 {
		t.Fatalf("import: %+v err=%v", imported, err)
	}
	p1, p2 := imported[0].ID, imported[1].ID

	accounts := pool.New("")
	accounts.Add(&auth.Auth{UID: "u1", AccessToken: "tok"})
	if err := manager.Bind("u1", proxypool.Binding{Mode: "fixed", ProxyID: p1}); err != nil {
		t.Fatal(err)
	}
	if err := manager.BindRealm("cn", proxypool.Binding{Mode: "fixed", ProxyID: p1}); err != nil {
		t.Fatal(err)
	}

	p := New(Config{Pool: accounts, ProxyPool: manager, APIKey: "secret-key"})
	call := func(body string, authed bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/panel/api/proxies/batch-delete", strings.NewReader(body))
		if authed {
			req.Header.Set("Authorization", "Bearer secret-key")
		}
		rec := httptest.NewRecorder()
		p.ServeHTTP(rec, req)
		return rec
	}

	// 未鉴权必须拒绝
	if rec := call(`{"scope":"all","unbind":true}`, false); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated should be 401, got %d", rec.Code)
	}
	// 非法参数 400
	if rec := call(`{"scope":"bogus"}`, true); rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid scope should be 400, got %d %s", rec.Code, rec.Body.String())
	}
	// 预览单个已绑定代理
	rec := call(`{"ids":["`+p1+`"],"unbind":true,"dry_run":true}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview failed: %d %s", rec.Code, rec.Body.String())
	}
	var previewResp struct {
		OK     bool                        `json:"ok"`
		Result proxypool.BatchDeleteResult `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &previewResp); err != nil {
		t.Fatal(err)
	}
	if !previewResp.OK || previewResp.Result.Deleted != 1 || previewResp.Result.UnboundAccounts != 1 || len(previewResp.Result.UnboundRealms) != 1 || previewResp.Result.Remaining != 1 {
		t.Fatalf("unexpected preview response: %+v", previewResp)
	}
	if len(manager.Snapshot().Proxies) != 2 {
		t.Fatalf("preview should not delete proxies")
	}

	// 一键清空全部代理并自动解绑
	rec = call(`{"scope":"all","unbind":true}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("batch delete all failed: %d %s", rec.Code, rec.Body.String())
	}
	snap := manager.Snapshot()
	if len(snap.Proxies) != 0 || len(snap.Bindings) != 0 || len(snap.Realms) != 0 {
		t.Fatalf("expected empty pool/bindings/realms after delete all, got %+v", snap)
	}
	_ = p2
}

func TestForkExtProxyBatchDeleteFrontend(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	script := `
const fs = require('fs');
const vm = require('vm');
const assert = require('assert');

// 轻量 DOM 桩，验证 fork_ext.js 的低耦合代理批量/一键解绑删除逻辑。
const byId = {};

class FakeEl {
  constructor(tag, id = '') {
    this.nodeType = 1;
    this.tagName = tag.toUpperCase();
    this._id = '';
    this.className = '';
    this.children = [];
    this.parentNode = null;
    this.dataset = {};
    this.attrs = {};
    this.listeners = {};
    this.disabled = false;
    this.hidden = false;
    this.checked = false;
    this.indeterminate = false;
    this.title = '';
    this.textContent = '';
    this._innerHTML = '';
    if (id) this.id = id;
  }
  get id() { return this._id; }
  set id(v) {
    this._id = String(v || '');
    if (this._id) byId[this._id] = this;
  }
  get firstChild() { return this.children[0] || null; }
  appendChild(child) { child.parentNode = this; this.children.push(child); return child; }
  insertBefore(child, ref) {
    child.parentNode = this;
    const idx = this.children.indexOf(ref);
    if (idx < 0) this.children.push(child);
    else this.children.splice(idx, 0, child);
    return child;
  }
  setAttribute(k, v) {
    this.attrs[k] = String(v);
    if (k.startsWith('data-')) {
      const camel = k.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
      this.dataset[camel] = String(v);
    }
  }
  getAttribute(k) { return this.attrs[k]; }
  addEventListener(type, fn, capture = false) {
    const key = type + ':' + (capture ? '1' : '0');
    (this.listeners[key] || (this.listeners[key] = [])).push(fn);
  }
  matches(sel) {
    if (sel === 'input[data-proxy-select]') return this.tagName === 'INPUT' && 'proxySelect' in this.dataset;
    if (sel === 'button[data-proxy-action="remove"]') return this.tagName === 'BUTTON' && this.dataset.proxyAction === 'remove';
    if (sel === 'td[colspan="9"]') return this.tagName === 'TD' && this.attrs.colspan === '9';
    return false;
  }
  closest(sel) {
    let cur = this;
    while (cur) {
      if (cur.matches(sel)) return cur;
      cur = cur.parentNode;
    }
    return null;
  }
  querySelectorAll(sel) {
    const out = [];
    const walk = node => {
      for (const ch of node.children) {
        if (sel === 'tr' && ch.tagName === 'TR') out.push(ch);
        else if (sel === 'input[data-proxy-select]' && ch.matches(sel)) out.push(ch);
        else if (sel === '.proxy-section.bleed' && ch.className.includes('proxy-section') && ch.className.includes('bleed')) out.push(ch);
        else if (sel === '.tbl-wrap' && ch.className.includes('tbl-wrap')) out.push(ch);
        else if (sel === '.proxy-table thead tr' && ch.id === 'proxyHeadRow') out.push(ch);
        else if (ch.matches && ch.matches(sel)) out.push(ch);
        walk(ch);
      }
    };
    walk(this);
    return out;
  }
  querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
  dispatch(type, ev) {
    for (const key of [type + ':1', type + ':0']) {
      for (const fn of (this.listeners[key] || [])) {
        if (ev._stopped) break;
        fn(ev);
      }
    }
  }
}

const reg = el => el;

const head = new FakeEl('head');
const viewProxies = reg(new FakeEl('section', 'view-proxies'));
const bleed = new FakeEl('div'); bleed.className = 'proxy-section bleed';
const tblWrap = new FakeEl('div'); tblWrap.className = 'tbl-wrap';
const headRow = reg(new FakeEl('tr', 'proxyHeadRow'));
const proxyBody = reg(new FakeEl('tbody', 'proxyBody'));
const proxySummary = reg(new FakeEl('div', 'proxySummary'));
tblWrap.appendChild(headRow);
tblWrap.appendChild(proxyBody);
bleed.appendChild(tblWrap);
viewProxies.appendChild(bleed);

function buildProxyRows(list) {
  proxyBody.children = [];
  if (!list.length) {
    const tr = new FakeEl('tr');
    const td = new FakeEl('td'); td.setAttribute('colspan', '9');
    tr.appendChild(td); proxyBody.appendChild(tr);
    return;
  }
  for (const p of list) {
    const tr = new FakeEl('tr');
    const td = new FakeEl('td');
    const btn = new FakeEl('button');
    btn.setAttribute('data-proxy-action', 'remove');
    btn.setAttribute('data-id', p.id);
    btn.disabled = p.bound_count > 0;
    td.appendChild(btn);
    tr.appendChild(td);
    proxyBody.appendChild(tr);
  }
}

const apiCalls = [];
const confirmCalls = [];
const toasts = [];

function parseMiniHTML(container, html) {
  container.children = [];
  const re = /<(span|button|input)\b([^>]*)>([^<]*)<\/\1>|<input\b([^>]*)>/g;
  let m;
  while ((m = re.exec(html)) !== null) {
    const tag = m[1] || 'input';
    const attrs = m[2] || m[4] || '';
    const text = m[3] || '';
    const el = new FakeEl(tag);
    el.textContent = text;
    const idM = attrs.match(/id="([^"]+)"/);
    if (idM) { el.id = idM[1]; byId[el.id] = el; }
    const selM = attrs.match(/data-proxy-select="([^"]+)"/);
    if (selM) el.setAttribute('data-proxy-select', selM[1]);
    if (/\bchecked\b/.test(attrs)) el.checked = true;
    if (/\bhidden\b/.test(attrs)) el.hidden = true;
    container.appendChild(el);
  }
}

const sandbox = {
  document: {
    head,
    createElement: tag => new FakeEl(tag),
    getElementById: id => byId[id] || null,
  },
  $: id => byId[id] || null,
  esc: s => String(s == null ? '' : s),
  setHTML: (el, html) => parseMiniHTML(el, html),
  toast: (msg, tone) => toasts.push({ msg, tone }),
  confirm: msg => { confirmCalls.push(msg); return true; },
  proxyData: {
    proxies: [
      { id: 'p1', name: 'HK-1', status: 'healthy', enabled: true, bound_count: 3, region_key: 'HK' },
      { id: 'p2', name: 'US-bad', status: 'unhealthy', enabled: true, bound_count: 0, region_key: 'US' },
      { id: 'p3', name: 'SG-1', status: 'healthy', enabled: true, bound_count: 1, region_key: 'SG' },
    ],
    realms: { cn: { mode: 'fixed', proxy_id: 'p1' } },
  },
  proxyRegion: '',
  proxyGroups: list => [{ key: 'HK', proxies: list.filter(x => x.region_key === 'HK') }, { key: 'US', proxies: list.filter(x => x.region_key === 'US') }],
  proxyRegionKey: p => p.region_key || '',
  renderProxies: function () { buildProxyRows(sandbox.proxyData.proxies); },
  loadProxies: async function () { sandbox.renderProxies(); },
  loadOverview: function () {},
  api: async function (path, opts) {
    const body = opts && opts.body ? JSON.parse(opts.body) : {};
    apiCalls.push({ path, body });
    if (path === 'proxies/batch-delete') {
      const ids = body.scope === 'all' ? sandbox.proxyData.proxies.map(x => x.id)
        : (body.scope === 'unhealthy' ? sandbox.proxyData.proxies.filter(x => x.status === 'unhealthy').map(x => x.id) : (body.ids || []));
      const result = {
        matched: ids.length, deleted: ids.length, deleted_ids: ids,
        unbound_accounts: ids.includes('p1') ? 3 : 0,
        unbound_realms: ids.includes('p1') ? ['cn'] : [],
        remaining: sandbox.proxyData.proxies.length - ids.length,
        dry_run: !!body.dry_run,
      };
      if (!body.dry_run) {
        sandbox.proxyData.proxies = sandbox.proxyData.proxies.filter(x => !ids.includes(x.id));
        if (ids.includes('p1')) sandbox.proxyData.realms = {};
      }
      return { ok: true, result };
    }
    return { ok: true };
  },
  TITLES: {},
  DURATION_FIELDS: [],
  console, Set, Map, Array, Object, Number, String, Boolean, JSON, Promise,
};
sandbox.window = sandbox;
sandbox.globalThis = sandbox;
vm.createContext(sandbox);
const extSrc = fs.readFileSync('fork_ext.js', 'utf8');
vm.runInContext(extSrc, sandbox, { filename: 'fork_ext.js' });

(async () => {
  sandbox.renderProxies();

  // 1) 已绑定代理的删除按钮应被解锁并允许一键解绑删除
  const removeButtons = proxyBody.querySelectorAll('button[data-proxy-action="remove"]');
  assert.strictEqual(removeButtons.length, 3);
  assert.strictEqual(removeButtons[0].disabled, false, 'bound proxy delete button must be enabled');
  assert.ok(removeButtons[0].title.includes('一键解绑并删除'), 'tooltip should explain force delete');
  assert.ok(byId.proxyBatchBar, 'batch bar should be injected');
  assert.ok(byId.proxySelectAllPage, 'header select-all checkbox should be injected');

  // 2) 点击已绑定代理的行尾垃圾桶：应预览 + 确认 + 调用 batch-delete(unbind:true)
  const ev = {
    target: removeButtons[0],
    _stopped: false,
    stopImmediatePropagation() { this._stopped = true; },
    preventDefault() {},
  };
  proxyBody.dispatch('click', ev);
  await new Promise(r => setImmediate(r));
  await new Promise(r => setImmediate(r));
  assert.strictEqual(ev._stopped, true, 'bound delete click must be intercepted');
  assert.strictEqual(confirmCalls.length, 1);
  assert.ok(confirmCalls[0].includes('3 个账号绑定') && confirmCalls[0].includes('国内版'));
  assert.strictEqual(apiCalls.length, 2);
  assert.deepStrictEqual(apiCalls[0].body, { ids: ['p1'], unbind: true, dry_run: true });
  assert.deepStrictEqual(apiCalls[1].body, { ids: ['p1'], unbind: true, dry_run: false });
  assert.strictEqual(sandbox.proxyData.proxies.length, 2);

  // 3) 勾选单个复选框并点击「删除所选」
  const boxes = proxyBody.querySelectorAll('input[data-proxy-select]');
  assert.strictEqual(boxes.length, 2);
  boxes[0].checked = true;
  proxyBody.dispatch('change', { target: boxes[0] });
  assert.strictEqual(byId.proxyBatchDeleteSel.disabled, false);
  byId.proxyBatchDeleteSel.onclick();
  await new Promise(r => setImmediate(r));
  await new Promise(r => setImmediate(r));
  assert.strictEqual(apiCalls.length, 4);
  assert.deepStrictEqual(apiCalls[2].body, { ids: ['p2'], unbind: true, dry_run: true });
  assert.deepStrictEqual(apiCalls[3].body, { ids: ['p2'], unbind: true, dry_run: false });
  assert.strictEqual(sandbox.proxyData.proxies.length, 1);

  // 4) 一键清空代理池：应调用 scope=all, unbind=true
  byId.proxyBatchDeleteAll.onclick();
  await new Promise(r => setImmediate(r));
  await new Promise(r => setImmediate(r));
  assert.strictEqual(apiCalls.length, 6);
  assert.deepStrictEqual(apiCalls[4].body, { scope: 'all', unbind: true, dry_run: true });
  assert.deepStrictEqual(apiCalls[5].body, { scope: 'all', unbind: true, dry_run: false });
  assert.strictEqual(sandbox.proxyData.proxies.length, 0);

  console.log('PROXY_BATCH_DELETE_FRONTEND_OK');
})().catch(err => { console.error(err); process.exit(1); });
`
	cmd := exec.Command(node, "-e", script)
	cmd.Dir = "."
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node frontend verification failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "PROXY_BATCH_DELETE_FRONTEND_OK") {
		t.Fatalf("unexpected output:\n%s", out)
	}
}

func TestForkExtAccountProxySyncAndPendingLabel(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	script := `
const fs = require('fs');
const vm = require('vm');
const assert = require('assert');

let renderCount = 0;
let lastRenderedHTML = '';
let overviewPayload = null;
let overviewSig = '';

const sandbox = {
  document: { head: null, createElement: () => ({}), getElementById: () => null },
  $: () => null,
  esc: s => String(s == null ? '' : s),
  setHTML: () => {},
  toast: () => {},
  proxyData: null,
  overviewData: null,
  proxyRegion: '',
  TITLES: {},
  DURATION_FIELDS: [],
  accountProxyHTML(uid) {
    const b = sandbox.proxyData && sandbox.proxyData.bindings && sandbox.proxyData.bindings[uid];
    if (!b || b.mode !== 'fixed') return '';
    const p = (sandbox.proxyData.proxies || []).find(x => x.id === b.proxy_id);
    const bad = !p || p.status !== 'healthy' || !p.enabled;
    return '<div class="account-proxy">' + (p ? p.name : 'missing') + (bad ? '<span class="proxy-binding-error">绑定代理不可用</span>' : '') + '</div>';
  },
  renderAccounts(list) {
    renderCount++;
    lastRenderedHTML = list.map(a => sandbox.accountProxyHTML(a.uid)).join('');
  },
  async loadOverview() {
    const d = overviewPayload;
    sandbox.overviewData = d;
    if (d.proxy_pool) sandbox.proxyData = d.proxy_pool;
    // 复现上游 app.js 的行为：overviewSig 只包含 accounts 与 model_locks，不含 proxy_pool。
    const sig = JSON.stringify([d.accounts || [], d.model_locks || []]);
    if (sig !== overviewSig) {
      overviewSig = sig;
      sandbox.renderAccounts(d.accounts || []);
    }
  },
  go() {},
  console, Set, Map, Array, Object, Number, String, Boolean, JSON, Promise,
};
sandbox.window = sandbox;
sandbox.globalThis = sandbox;
vm.createContext(sandbox);
vm.runInContext(fs.readFileSync('fork_ext.js', 'utf8'), sandbox, { filename: 'fork_ext.js' });

(async () => {
  const accounts = [{ uid: 'u1', nickname: 'alice' }];

  // 1) 代理 pending 时显示「绑定代理待检测」，而非红字「绑定代理不可用」
  overviewPayload = {
    accounts,
    model_locks: [],
    proxy_pool: {
      proxies: [{ id: 'p1', name: '1.1.1.1:3129', enabled: true, status: 'pending', latency_ms: 0 }],
      bindings: { u1: { mode: 'fixed', proxy_id: 'p1' } },
      realms: {},
    },
  };
  await sandbox.loadOverview(true);
  assert.strictEqual(renderCount, 1);
  assert.ok(lastRenderedHTML.includes('绑定代理待检测'), 'pending proxy should show 待检测: ' + lastRenderedHTML);
  assert.ok(!lastRenderedHTML.includes('绑定代理不可用'), 'pending proxy should not show 不可用');

  // 2) 账号未变、仅 proxy_pool 探测变 healthy：必须触发重绘并清除警告
  overviewPayload = {
    accounts,
    model_locks: [],
    proxy_pool: {
      proxies: [{ id: 'p1', name: '1.1.1.1:3129', enabled: true, status: 'healthy', latency_ms: 250, region_key: 'US', region_label: '美国' }],
      bindings: { u1: { mode: 'fixed', proxy_id: 'p1' } },
      realms: {},
    },
  };
  await sandbox.loadOverview(true);
  assert.strictEqual(renderCount, 2, 'proxy status change must re-render accounts table');
  assert.ok(!lastRenderedHTML.includes('proxy-binding-error'), 'healthy proxy should clear warning: ' + lastRenderedHTML);

  // 3) 仅 latency_ms 波动（状态/绑定未变）：不应触发无意义重绘
  overviewPayload = {
    accounts,
    model_locks: [],
    proxy_pool: {
      proxies: [{ id: 'p1', name: '1.1.1.1:3129', enabled: true, status: 'healthy', latency_ms: 310, region_key: 'US', region_label: '美国' }],
      bindings: { u1: { mode: 'fixed', proxy_id: 'p1' } },
      realms: {},
    },
  };
  await sandbox.loadOverview(true);
  assert.strictEqual(renderCount, 2, 'latency jitter alone must not re-render accounts table');

  // 4) 代理真变 unhealthy：必须重绘并恢复红字「绑定代理不可用」
  overviewPayload = {
    accounts,
    model_locks: [],
    proxy_pool: {
      proxies: [{ id: 'p1', name: '1.1.1.1:3129', enabled: true, status: 'unhealthy', latency_ms: 0 }],
      bindings: { u1: { mode: 'fixed', proxy_id: 'p1' } },
      realms: {},
    },
  };
  await sandbox.loadOverview(true);
  assert.strictEqual(renderCount, 3, 'unhealthy status must re-render accounts table');
  assert.ok(lastRenderedHTML.includes('绑定代理不可用'), 'unhealthy proxy must show 不可用');

  // 5) 在代理页更新 proxyData 后切回账号页 go('accounts')：立即同步重绘，不必等 5s 轮询
  sandbox.proxyData = {
    proxies: [{ id: 'p2', name: '2.2.2.2:3129', enabled: true, status: 'healthy' }],
    bindings: { u1: { mode: 'fixed', proxy_id: 'p2' } },
    realms: {},
  };
  sandbox.go('accounts');
  assert.strictEqual(renderCount, 4, 'switching back to accounts view must sync updated proxyData');
  assert.ok(lastRenderedHTML.includes('2.2.2.2:3129') && !lastRenderedHTML.includes('proxy-binding-error'));

  const selected = sandbox.proxyData.proxies[0];
  selected.exit = { ip: '192.0.2.1' };
  sandbox.go('accounts');
  assert.strictEqual(renderCount, 5, 'exit IP alone must refresh account proxy labels');
  selected.status = 'pending';
  selected.last_error = 'proxy authentication failed (HTTP 407)';
  sandbox.go('accounts');
  assert.ok(lastRenderedHTML.includes('代理认证失败（HTTP 407）'));
  selected.last_error = '';
  sandbox.go('accounts');
  assert.ok(lastRenderedHTML.includes('绑定代理待检测'));

  console.log('ACCOUNT_PROXY_SYNC_OK');
})().catch(err => { console.error(err); process.exit(1); });
`
	cmd := exec.Command(node, "-e", script)
	cmd.Dir = "."
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node account proxy sync test failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "ACCOUNT_PROXY_SYNC_OK") {
		t.Fatalf("unexpected output:\n%s", out)
	}
}
