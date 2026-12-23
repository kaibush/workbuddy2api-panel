package panel

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestBalanceCardStandaloneAndPresets(t *testing.T) {
	htmlBytes, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(htmlBytes)

	cfgStart := strings.Index(html, `<form id="cfgForm">`)
	if cfgStart < 0 {
		t.Fatal("cfgForm not found")
	}
	cfgEnd := strings.Index(html[cfgStart:], "</form>")
	if cfgEnd < 0 {
		t.Fatal("cfgForm closing tag not found")
	}
	cfgHTML := html[cfgStart : cfgStart+cfgEnd]

	boxIdx := strings.Index(cfgHTML, `id="cfgBalanceBox"`)
	svcIdx := strings.Index(cfgHTML, `<h3>服务</h3>`)
	if boxIdx < 0 || svcIdx < 0 || boxIdx >= svcIdx {
		t.Fatalf("cfgBalanceBox should appear before 服务 card (boxIdx=%d, svcIdx=%d)", boxIdx, svcIdx)
	}

	for _, marker := range []string{
		`id="btnBalanceRecommended"`,
		`id="btnBalanceDefault"`,
		`id="btnBalanceSave"`,
		`id="cfgBalanceHint"`,
	} {
		if !strings.Contains(cfgHTML, marker) {
			t.Errorf("cfgForm missing marker %s", marker)
		}
	}
	if !strings.Contains(html, `id="restrictDefault"`) {
		t.Errorf("view-restriction missing id=\"restrictDefault\"")
	}

	boxHTML := cfgHTML[boxIdx:svcIdx]
	for _, field := range []string{
		`name="selection_strategy"`,
		`name="session_assign_strategy"`,
		`name="ttl"`,
		`name="session_active_window"`,
		`name="session_soft_cap_ratio"`,
	} {
		if count := strings.Count(cfgHTML, field); count != 1 {
			t.Errorf("expected %s once in cfgForm, got %d", field, count)
		}
		if !strings.Contains(boxHTML, field) {
			t.Errorf("expected %s inside cfgBalanceBox", field)
		}
	}
}

func TestAppJSBalancePresetsAndPartialSave(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	script := `
const fs = require('fs');
const vm = require('vm');
const src = fs.readFileSync('app.js', 'utf8');
const extSrc = fs.readFileSync('fork_ext.js', 'utf8');

function mkInput(name, value = '') {
  return {
    name, value, disabled: false, title: '',
    classList: { toggle() {}, add() {}, remove() {} },
    focus() {},
  };
}
const fields = {
  selection_strategy: mkInput('selection_strategy', 'weighted'),
  session_assign_strategy: mkInput('session_assign_strategy', 'hash'),
  ttl: mkInput('ttl', '30m'),
  session_active_window: mkInput('session_active_window', '5m'),
  session_soft_cap_ratio: mkInput('session_soft_cap_ratio', '0'),
};
const nodes = {
  cfgForm: { elements: fields, addEventListener() {}, querySelectorAll: () => [], querySelector: () => null },
  cfgBalanceBox: { addEventListener() {} },
  cfgBalanceHint: { textContent: '' },
  btnBalanceRecommended: { onclick: null },
  btnBalanceDefault: { onclick: null },
  btnBalanceSave: { onclick: null, disabled: false, textContent: '保存此项' },
  btnCfgReload: { onclick: null },
  restrictDefault: { onclick: null },
};
const inert = new Proxy(function () {}, {
  get(target, prop) { if (prop === Symbol.toPrimitive) return () => ''; return inert; },
  set() { return true; },
  apply() { return inert; },
  construct() { return inert; },
  has() { return true; },
});
const calls = [];
const sandbox = new Proxy({
  location: { hash: '#config' },
  history: { replaceState() {} },
  localStorage: { getItem: () => null, setItem() {} },
  navigator: { clipboard: { writeText: () => Promise.resolve() } },
  document: {
    querySelectorAll: () => [],
    querySelector: () => inert,
    getElementById: id => nodes[id] || inert,
    addEventListener() {},
    documentElement: inert, head: inert, body: inert, createElement: () => inert, cookie: '',
  },
  fetch: (url, opts) => {
    calls.push({ url, opts });
    return Promise.resolve({
      ok: true, status: 200,
      headers: { get: () => 'application/json' },
      json: () => Promise.resolve({ config: {}, restart_required: [], environment_managed_fields: [] }),
      text: () => Promise.resolve(JSON.stringify({ config: {}, restart_required: [], environment_managed_fields: [] })),
    });
  },
  addEventListener() {}, removeEventListener() {},
  matchMedia: () => ({ matches: false, addEventListener() {} }),
  setInterval: () => 1, clearInterval() {}, setTimeout: () => 1, clearTimeout() {},
  console, JSON, Math, Date, Number, String, Boolean, Object, Array, Promise, Map, Set, WeakMap, RegExp, Error, TypeError, isNaN, parseInt, parseFloat, encodeURIComponent, decodeURIComponent, URL, Symbol, Proxy, Reflect,
}, { get(target, prop) { return target[prop]; }, has() { return true; } });
sandbox.window = sandbox;
sandbox.globalThis = sandbox;
vm.createContext(sandbox);
vm.runInContext("'use strict';\n" + src, sandbox, { filename: 'app.js' });
vm.runInContext("'use strict';\n" + extSrc, sandbox, { filename: 'fork_ext.js' });

nodes.btnBalanceRecommended.onclick();
if (fields.selection_strategy.value !== 'least_loaded' ||
    fields.session_assign_strategy.value !== 'least_loaded' ||
    fields.ttl.value !== '10m' ||
    fields.session_active_window.value !== '5m' ||
    fields.session_soft_cap_ratio.value !== '1.8') {
  throw new Error('recommended preset mismatch: ' + JSON.stringify(fields));
}

fields.ttl.disabled = true;
nodes.btnBalanceDefault.onclick();
if (fields.selection_strategy.value !== 'weighted' ||
    fields.session_assign_strategy.value !== 'hash' ||
    fields.ttl.value !== '10m' ||
    fields.session_active_window.value !== '5m' ||
    fields.session_soft_cap_ratio.value !== '0') {
  throw new Error('default preset mismatch or disabled field overwritten: ' + JSON.stringify(fields));
}

calls.length = 0;
fields.ttl.disabled = false;
nodes.btnBalanceRecommended.onclick();
Promise.resolve(nodes.btnBalanceSave.onclick()).then(() => {
  const postCall = calls.find(entry => entry.opts && entry.opts.method === 'POST');
  if (!postCall) throw new Error('expected POST /panel/api/config');
  const body = JSON.parse(postCall.opts.body);
  if (body.pool.selection_strategy !== 'least_loaded' ||
      body.session_sticky.assign_strategy !== 'least_loaded' ||
      body.session_sticky.ttl !== '10m' ||
      body.session_sticky.active_window !== '5m' ||
      body.session_sticky.soft_cap_ratio !== 1.8) {
    throw new Error('unexpected partial save payload: ' + JSON.stringify(body));
  }
  console.log('BALANCE_CARD_OK');
}).catch(err => { console.error(err); process.exit(1); });
`
	cmd := exec.Command(node, "-e", script)
	cmd.Dir = "."
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node verification failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "BALANCE_CARD_OK") {
		t.Fatalf("unexpected node output:\n%s", out)
	}
}
