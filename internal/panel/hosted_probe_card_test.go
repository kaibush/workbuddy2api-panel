package panel

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestHostedProbeCardStaysOutsideConfigForm(t *testing.T) {
	htmlBytes, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(htmlBytes)
	boxIdx := strings.Index(html, `id="hostedProbeBox"`)
	formIdx := strings.Index(html, `<form id="cfgForm">`)
	viewIdx := strings.Index(html, `id="view-config"`)
	if viewIdx < 0 || boxIdx < viewIdx || formIdx < boxIdx {
		t.Fatalf("hostedProbeBox 应在 view-config 内、cfgForm 之前（view=%d box=%d form=%d）", viewIdx, boxIdx, formIdx)
	}
	card := html[boxIdx:formIdx]
	for _, marker := range []string{
		`id="hostedProbeTimeout"`,
		`id="hostedProbeEffort"`,
		`id="hostedProbeEarlyStop"`,
		`id="hostedProbeHint"`,
		`id="btnHostedProbeRecommended"`,
		`id="btnHostedProbeDefault"`,
		`id="btnHostedProbeSave"`,
	} {
		if !strings.Contains(card, marker) {
			t.Errorf("卡片缺少 %s", marker)
		}
	}
	if strings.Contains(card, `hostedProbeWebSearch`) {
		t.Error("hosted_probe 卡片不应保留重复的 web_search 开关（已对齐上游 features.hosted_web_search_enabled）")
	}
	if strings.Contains(card, ` name="`) {
		t.Error("卡片控件不应带 name 属性（避免进入 CFG_MAP）")
	}
}

func TestAppJSHostedProbePresetsAndSave(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	script := `
const fs = require('fs');
const vm = require('vm');
const src = fs.readFileSync('app.js', 'utf8');
const extSrc = fs.readFileSync('fork_ext.js', 'utf8');

const nodes = {
  hostedProbeBox: { addEventListener() {} },
  hostedProbeTimeout: { value: '0', focus() {} },
  hostedProbeEffort: { value: '' },
  hostedProbeEarlyStop: { value: 'false' },
  hostedProbeHint: { textContent: '' },
  btnHostedProbeRecommended: { onclick: null },
  btnHostedProbeDefault: { onclick: null },
  btnHostedProbeSave: { onclick: null, disabled: false, textContent: '' },
};
const inert = new Proxy(function () {}, {
  get(target, prop) { if (prop === Symbol.toPrimitive) return () => ''; return inert; },
  set() { return true; },
  apply() { return inert; },
  construct() { return inert; },
  has() { return true; },
});
const calls = [];
const reply = { config: { hosted_probe: { timeout_seconds: 45, effort: 'medium', early_stop: false } }, restart_required: [], environment_managed_fields: [] };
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
      json: () => Promise.resolve(reply),
      text: () => Promise.resolve(JSON.stringify(reply)),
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

function snapshot() {
  return [nodes.hostedProbeTimeout.value, nodes.hostedProbeEffort.value, nodes.hostedProbeEarlyStop.value].join('|');
}

nodes.btnHostedProbeDefault.onclick();
if (snapshot() !== '0||false') throw new Error('default preset mismatch: ' + snapshot());
nodes.btnHostedProbeRecommended.onclick();
if (snapshot() !== '20|low|true') throw new Error('recommended preset mismatch: ' + snapshot());
if (!nodes.hostedProbeHint.textContent.includes('推荐保护')) throw new Error('hint: ' + nodes.hostedProbeHint.textContent);

calls.length = 0;
Promise.resolve(nodes.btnHostedProbeSave.onclick()).then(() => {
  const postCall = calls.find(entry => entry.opts && entry.opts.method === 'POST');
  if (!postCall) throw new Error('expected POST /panel/api/config');
  const body = JSON.parse(postCall.opts.body);
  const keys = Object.keys(body);
  if (keys.length !== 1 || keys[0] !== 'hosted_probe') throw new Error('payload must only carry hosted_probe: ' + keys);
  const probe = body.hosted_probe;
  if (Object.hasOwn(probe, 'web_search_enabled') || probe.timeout_seconds !== 20 || probe.effort !== 'low' || probe.early_stop !== true) {
    throw new Error('unexpected payload: ' + JSON.stringify(body));
  }
  if (snapshot() !== '45|medium|false') throw new Error('card should reload saved values: ' + snapshot());
  if (!nodes.hostedProbeHint.textContent.includes('自定义')) throw new Error('hint after reload: ' + nodes.hostedProbeHint.textContent);

  nodes.hostedProbeTimeout.value = '1.5';
  calls.length = 0;
  return Promise.resolve(nodes.btnHostedProbeSave.onclick()).then(() => {
    if (calls.some(entry => entry.opts && entry.opts.method === 'POST')) throw new Error('invalid timeout must not be posted');
    console.log('HOSTED_PROBE_CARD_OK');
  });
}).catch(err => { console.error(err); process.exit(1); });
`
	cmd := exec.Command(node, "-e", script)
	cmd.Dir = "."
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node verification failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "HOSTED_PROBE_CARD_OK") {
		t.Fatalf("unexpected node output:\n%s", out)
	}
}
