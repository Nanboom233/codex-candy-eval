const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const { createRequire } = require("node:module");
const source = process.argv[2] || process.env.SUB2API_SOURCE;
if (!source) throw new Error("Set SUB2API_SOURCE to the patched native source tree.");
const { JSDOM } = createRequire(path.resolve(source, "frontend/package.json"))("jsdom");
const web = path.resolve(source, "backend/internal/codexeval/web");
const read = (name) => fs.readFileSync(path.join(web, name), "utf8");
const variants = [
  { id: "original", label: "HTML fixture", prompt: "fixture-original" },
  { id: "all-in-one", label: "SVG fixture", prompt: "fixture-composite" },
];
const settings = () => ({ enabled: false, group_id: 101, account_type: "all", account_plan: "all", enabled_only: false,
  model: "saved/literal", effort: "low", test_type: "candy", max_tests_per_account: 3,
  min_wait_minutes: 15, max_wait_minutes: 35,
  include_patterns: [], exclude_patterns: [],
  adjust_priority: false, normal_priority: 10, degraded_priority: 99,
  control_models: false, notify_enabled: true, degraded_remove_models: ["gpt-6.1-sol", "gpt-6-sol", "gpt-5.6-sol", "gpt-6-astra", "gpt-6.1-terra", "gpt-6.2-sol", "gpt-6.1-astra", "gpt-6.2-astra", "gpt-6.3-astra"],
  ntfy_server: "https://ntfy.sh", ntfy_topic: "", ntfy_username: "", ntfy_password: "", bark_url: "",
  ntfy_password_configured: true, bark_url_configured: false });
const idle = { phase: "idle", enabled: false, running: false, results: [] };
const emptyState = () => ({ active: [], candy: {}, fingerprint: {}, audio: {}, pelican: {}, siwc: {} });
const deferred = () => { let resolve; const promise = new Promise((done) => { resolve = done; }); return { promise, resolve }; };
const tick = () => new Promise((resolve) => setImmediate(resolve));
function harness(fixture, preferences = {}) {
  const dom = new JSDOM(read("ui.html").replace("<!--PLUGIN_VERSION-->", "0.4.10"), { url: "http://127.0.0.1:60198/codex-eval", runScripts: "outside-only" });
  const w = dom.window;
  w.matchMedia = () => ({ matches: false, addEventListener() {} });
  w.CSS = { escape: (value) => String(value).replace(/[^a-zA-Z0-9_-]/g, (c) => "\\" + c) };
  w.AbortController = AbortController;
  w.AbortSignal = AbortSignal;
  w.HTMLDialogElement.prototype.showModal = function () { this.open = true; };
  w.HTMLDialogElement.prototype.close = function () {
    this.open = false;
    this.dispatchEvent(new w.Event("close"));
  };
  const timers = new Map();
  let timerID = 0;
  w.setTimeout = (callback, delay, ...args) => {
    timers.set(++timerID, { delay, run: () => callback(...args) });
    return timerID;
  };
  w.clearTimeout = (id) => timers.delete(id);
  async function advance(delay) {
    const pending = [...timers].filter(([, timer]) => timer.delay === delay);
    for (const [id, timer] of pending) {
      if (timers.delete(id)) timer.run();
    }
    await tick();
    return pending.length;
  }
  w.localStorage.setItem("auth_token", "synthetic-session");
  w.fetch = async (url, init) => {
    const body = init.body && JSON.parse(init.body);
    fixture.requests.push({ url, method: init.method, body, authorization: init.headers.Authorization });
    try {
      const data = await fixture.api(url, { ...init, body });
      return { ok: true, status: 200, text: async () => JSON.stringify({ data }) };
    } catch (error) {
      return { ok: false, status: error.status || 500, text: async () => JSON.stringify({ error: error.message }) };
    }
  };
  w.localStorage.setItem("sub2api-codex-eval.prefs", JSON.stringify({ model: "saved/literal" }));
  for (const [key, value] of Object.entries(preferences)) w.localStorage.setItem(key, value);
  w.eval([read("vendor/markdown-it.min.js"), read("vendor/markdown-it-cjk-friendly.min.js"),
    read("vendor/texmath.js"), read("vendor/temml.min.js"), read("storage.js"), read("credentials.js"), read("components.js"), read("catalog.js"),
    read("candy.js"), read("fingerprint.js"), read("audio.js"),
    read("pelican.js").replace("/*PELICAN_VARIANTS*/[]", JSON.stringify(variants)),
    read("siwc.js"), read("inspection.js"), read("app.js")].join("\n"));
  const $ = (id) => w.document.getElementById(id);
  const row = (prefix, id) => $(prefix + "rows").querySelector('[data-row="' + id + '"]');
  const ids = (prefix) => [...$(prefix + "rows").querySelectorAll("[data-row]")].map((r) => Number(r.dataset.row)).sort((a, b) => a - b);
  const field = (name) => $("inspection-settings").elements.namedItem(name);
  function edit(element, value, event = "input") {
    if (element.type === "checkbox") element.checked = value;
    else element.value = value;
    element.dispatchEvent(new w.Event(event, { bubbles: true }));
  }
  async function click(id) {
    $(id).click();
    await tick();
  }
  async function detail(type, account, id) {
    const list = $(type + "-rows");
    const item = row(type + "-", account);
    if (!item.closest(".row").classList.contains("open")) item.click();
    list.querySelector('[data-' + type + '-detail="' + id + '"]').click();
    await tick();
    assert.equal($(type + "-detail").open, true);
    return $(type + "-detail-body");
  }
  return { w, $, field, edit, row, ids, click, advance, detail, close: () => w.close() };
}
function choose(ctx, id, value) {
  const select = ctx.$(id + "-select");
  select.value = value;
  select.dispatchEvent(new ctx.w.Event("change", { bubbles: true }));
}
const fixtureAccount = (id, name, group_ids, extra = {}) => ({ id, name, group_ids, platform: "openai",
  type: "apikey", status: "active", schedulable: true, priority: 10, credentials: {}, ...extra });
function groupFixture() {
  const accounts = [fixtureAccount(11, "A only", [101]), fixtureAccount(22, "B only", [202]),
    fixtureAccount(33, "shared", [101, 202], { type: "oauth", credentials: { plan_type: "pro" } }),
    fixtureAccount(44, "ungrouped", []), fixtureAccount(55, "disabled", [202], { schedulable: false }),
    fixtureAccount(66, "restricted", [202], { status: "error", error_message: "native restriction" }),
    fixtureAccount(77, "busy", [202])];
  const calls = [];
  const data = emptyState();
  data.active.push({ id: "busy-candy", type: "candy", target: { account_id: 77, group_id: 202 }, progress: { done: 0, total: 1 } });
  const fixture = { accounts, calls, data, requests: [], writes: [], starts: [], settings: settings(), inspection: idle,
    groups: [{ id: 101, name: "A" }, { id: 202, name: "B" }], models: ["provider/raw", "gpt-6.1-sol", "gpt-5.4", "catalog/extra"],
    async api(url, { method, body }) {
    calls.push(url);
    if (url.includes("/settings/")) {
      if (method === "PUT") {
        fixture.writes.push(body);
        fixture.settings = { ...body, ntfy_password: "", ntfy_password_configured: true, bark_url: "" };
      }
      return fixture.settings;
    }
    if (url.includes("/groups/all")) return fixture.groups;
    if (url.includes("/accounts?")) {
      const query = new URL(url, "http://fixture").searchParams;
      assert.equal(query.has("group_id"), false);
      const group = query.get("group");
      const selected = group ? accounts.filter((a) => a.group_ids.includes(Number(group))) : accounts;
      const page = Number(query.get("page"));
      return { pages: Math.max(1, selected.length), items: JSON.parse(JSON.stringify(selected.slice(page - 1, page))) };
    }
    if (url.endsWith("/inspection/state")) return fixture.inspection;
    if (url.endsWith("/state")) return data;
    if (url.endsWith("/models")) return fixture.models.map((id) => ({ id }));
    if (url.includes("/records/")) {
      const [scope, account, id] = url.split("/").slice(-3);
      return { [scope]: data[scope][account].find((record) => record.id === id) };
    }
    if (url.endsWith("/start")) {
      fixture.starts.push(body);
      return { started: [], busy: [], unavailable: [] };
    }
    throw new Error(url);
  } };
  return fixture;
}

async function page(fixture, check, preferences) {
  const ctx = harness(fixture, preferences);
  try {
    await tick();
    await check(ctx);
  } finally {
    ctx.close();
  }
}

const prefixes = ["", "fp-", "pl-"];
const targetIDs = (body) => body.targets.map((target) => target.account_id).sort((a, b) => a - b);
const tagIDs = ($) => [...$("inspection-model-tags").querySelectorAll("[data-remove-model]")].map((el) => el.dataset.removeModel);
const running = { ...idle, running: true, phase: "testing", started_at: "2026-10-17T12:00:00Z", done: 1, total: 2 };

async function checkEntry() {
  const f = groupFixture(), initial = deferred(), catalog = deferred();
  const serve = f.api;
  let reads = 0;
  f.api = (url, options) => {
    if (url.includes("/settings/") && ++reads === 1) return initial.promise;
    if (url.includes("/groups/all")) return catalog.promise;
    return serve(url, options);
  };
  f.settings.group_id = 202;
  await page(f, async ({ $, ids, click }) => {
    assert.equal($("settings-panel").hidden, false);
    assert.equal(f.requests.length, 1);
    initial.resolve(f.settings);
    await tick();
    assert.ok(f.requests.some((r) => r.url.endsWith("/groups/all")));
    catalog.resolve(f.groups);
    await tick();
    const tabs = [...$("app").querySelectorAll('[role="tab"]')];
    assert.deepEqual(tabs.map((tab) => tab.textContent), ["糖果", "指纹", "音频检测", "鹈鹕", "SIWC", "设置"]);
    for (const tab of tabs) assert.equal($(tab.getAttribute("aria-controls")).getAttribute("aria-labelledby"), tab.id);
    for (const [prefix, tab] of [["", "candy"], ["fp-", "fingerprint"], ["audio-", "audio"], ["pl-", "pelican"], ["siwc-", "siwc"]]) {
      await click("tab-" + tab);
      assert.equal($(tab + "-panel").hidden, false);
      assert.deepEqual([...$(prefix + "group").options].map((o) => o.textContent), ["A", "B"]);
      assert.equal($(prefix + "group").value, "202");
      assert.deepEqual(ids(prefix), prefix === "siwc-" ? [33] : [22, 33, 55, 66, 77]);
    }
    assert.equal(reads, 1);
    await click("tab-settings");
    assert.equal(reads, 2);
    assert.ok(f.requests.every((r) => r.authorization === "Bearer synthetic-session"));
  }, { "sub2api-codex-eval.prefs.tab": JSON.stringify("settings") });
}

async function checkPreferences() {
  const f = groupFixture();
  f.data.pelican["11"] = [
    { id: "original", variant: "original", status: "completed", time: "2026-10-20T12:00:00Z", model: "fixture", html: "<html>fixture</html>" },
    { id: "failed", variant: "all-in-one", status: "failed", error: "fixture failure", time: "2026-10-20T13:00:00Z", model: "fixture" },
    { id: "cancelled", variant: "original", status: "cancelled", error: "cancelled", time: "2026-10-20T14:00:00Z", model: "fixture" },
  ];
  await page(f, async (ctx) => {
    const { $, edit, w, click } = ctx;
    assert.equal($("pl-variant").value, "original");
    assert.equal($("pl-prompt").textContent, variants[0].prompt);
    edit($("pl-variant"), "all-in-one");
    assert.equal($("pl-prompt").textContent, variants[1].prompt);
    assert.deepEqual(JSON.parse(w.localStorage.getItem("sub2api-codex-eval.prefs.pelican")), { model: "saved/pelican", effort: "high", variant: "all-in-one" });
    let copied;
    w.navigator.clipboard = { writeText: async (text) => { copied = text; } };
    $("pl-prompt").parentElement.parentElement.querySelector(".copy-btn").click();
    await tick();
    assert.equal(copied, variants[1].prompt);
    assert.equal($("model-select").value, "saved/literal");
    const values = [["runs", "7"], ["fp-concurrency", "3"], ["effort", "high"], ["pl-effort", "max"]];
    for (const id of ["model", "fp-model", "audio-model", "pl-model", "siwc-model"]) {
      choose(ctx, id, "provider/raw");
      assert.equal($(id).value, "provider/raw");
      const select = $(id + "-select");
      select.selectedIndex = select.options.length - 1;
      select.dispatchEvent(new w.Event("change", { bubbles: true }));
      assert.equal($(id).hidden, false);
      values.push([id, "typed/" + id]);
    }
    for (const [id, value] of values) edit($(id), value);
    f.models = [];
    await click("refresh");
    for (const [id, value] of values) assert.equal($(id).value, value, id);
    await page(f, async (reload) => {
      for (const [id, value] of values) assert.equal(reload.$(id).value, value, id);
      assert.equal(reload.$("pl-variant").value, "all-in-one");
      assert.equal(reload.$("pl-prompt").textContent, variants[1].prompt);
      const body = await reload.detail("pl", 11, "original");
      assert.ok(body.textContent.includes(variants[0].label));
      assert.equal(body.querySelector("iframe").getAttribute("sandbox"), "allow-scripts");
      assert.equal(body.querySelector("iframe").srcdoc, f.data.pelican["11"][0].html);
      const cards = reload.$("pl-rows").querySelectorAll(".history-card");
      for (const [i, record] of [...f.data.pelican["11"]].reverse().entries()) {
        assert.ok(cards[i].textContent.includes(variants.find((v) => v.id === record.variant).label));
        if (record.error) assert.equal(cards[i].querySelector(".detail-warning").textContent, record.error);
      }
      await reload.click("pl-detail-close");
      assert.equal(body.innerHTML, "");
    }, Object.fromEntries(Object.entries(w.localStorage)));
    $("model").value = "";
    await click("refresh");
    assert.equal($("model").value, "");
  }, { "sub2api-codex-eval.prefs.pelican": JSON.stringify({ model: "saved/pelican", effort: "high", variant: "obsolete" }) });
}

async function checkFingerprint() {
  const f = groupFixture();
  const partial = { id: "partial", model: "openai/gpt-6.1-sol", model_match: true, status: "partial",
    time: "2026-10-19T12:00:00Z", duration_ms: 10, concurrency: 3,
    attribution: { decision: "partial", prediction_name: "GPT-6 Astra", family_prediction_name: "GPT", used_outputs: 2,
      results: [{ display_name: "GPT-6 Astra", score: 1.2, probability: null }] },
    samples: [{ prompt: "sample-1", expected_count: 300, parsed_numbers: 200, attempts: 2, accepted: true, text: "fixture output" }] };
  const scored = { ...partial, id: "scored", status: "completed", attribution: { ...partial.attribution, decision: "", probability: 0.875,
    used_outputs: 3, results: [{ display_name: "GPT-6 Astra", probability: 0.875 }] } };
  f.data.fingerprint["11"] = [partial, { ...scored, id: "mismatch", model_match: false },
    { ...scored, id: "unknown", model_match: null, attribution: { ...scored.attribution, probability: null, results: partial.attribution.results } },
    { ...partial, id: "cancelled", status: "cancelled" },
    { ...partial, id: "not-model", attribution: { decision: "not_model", results: null } }, scored];
  await page(f, async ({ $, row, detail }) => {
    assert.equal($("candy-panel").hidden, false);
    assert.equal(row("fp-", 11).querySelector(".outcome.ok .fingerprint-probability").textContent, "87.5%");
    const headings = new Set();
    for (const [id, tone, width, count] of [["partial", "ok", "0%", "2 / 3"], ["scored", "ok", "87.5%", "3 / 3"],
      ["unknown", "neutral", "0%", "3 / 3"], ["mismatch", "warn", "87.5%", "3 / 3"]]) {
      const body = await detail("fp", 11, id);
      const summary = body.querySelector(".fingerprint-summary." + tone);
      assert.equal(summary.children.length, 3);
      assert.ok(summary.textContent.includes(count));
      assert.equal(body.querySelectorAll(".fingerprint-rank").length, 1);
      assert.equal(body.querySelector(".fingerprint-bar > span").style.width, width);
      assert.equal(body.querySelectorAll("details.fingerprint-sample").length, 1);
      assert.ok(body.querySelector("details.fingerprint-sample .verdict.ok"));
      assert.ok(body.querySelector("details.fingerprint-sample .meta").textContent.includes("200 / 300"));
      headings.add(body.querySelector(".fingerprint-heading .meta").textContent);
      if (width === "87.5%") assert.equal(summary.querySelector("small").textContent, width);
    }
    assert.equal(headings.size, 3);
    for (const [id, tone] of [["cancelled", "neutral"], ["not-model", "warn"]]) {
      const body = await detail("fp", 11, id);
      assert.ok(body.querySelector(".outcome." + tone));
      assert.equal(body.querySelectorAll(".fingerprint-rank").length, 0);
      assert.equal(body.querySelectorAll("details.fingerprint-sample").length, 1);
      if (tone === "warn") assert.ok(body.querySelector(".detail-note").textContent);
    }
  }, { "sub2api-codex-eval.prefs.tab": JSON.stringify("modeltrace") });
}

async function checkAudio() {
  const f = groupFixture();
  f.models.push("gpt-6.3-astra", "alias(high)");
  f.accounts.push(fixtureAccount(12, "relay", [101], { type: "upstream" }),
    fixtureAccount(13, "other key", [101], { platform: "anthropic" }),
    fixtureAccount(15, "OpenAI setup", [101], { type: "setup-token" }),
    fixtureAccount(16, "other setup", [101], { platform: "anthropic", type: "setup-token" }),
    fixtureAccount(14, "other OAuth", [101], { platform: "gemini", type: "oauth" }));
  const serve = f.api;
  f.api = (url, options) => {
    if (url.endsWith("/clear-history")) {
      if (options.body.scope === "audio") f.data.audio = {};
      return { cleared: true };
    }
    if (url.endsWith("/cancel")) {
      f.data.active.find((a) => a.id === options.body.run_id).status = "cancelling";
      return { cancelled: true };
    }
    return serve(url, options);
  };
  await page(f, async (ctx) => {
    const { $, w, click, row, ids, edit } = ctx;
    const footer = w.document.querySelector(".page-footer");
    assert.deepEqual([...footer.querySelectorAll("a")].map((a) => a.textContent), ["CPA Codex Candy Eval", "MIT", "LGPL-3.0"]);
    assert.ok(footer.lastElementChild.textContent.endsWith("版本 v0.4.10"));
    $("tab-fingerprint").dispatchEvent(new w.KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true }));
    assert.equal(w.document.activeElement, $("tab-audio"));
    assert.equal($("tab-audio").getAttribute("aria-selected"), "true");
    assert.ok(!$("audio-panel").hidden && $("fingerprint-panel").hidden);
    const intro = $("audio-panel").querySelector(".panel-intro p");
    assert.equal(intro.textContent, "向所选模型发送一段长短不一的蜂鸣，检查实际响应的模型能否听到。GPT 模型中只有 gpt-6.3-astra 支持音频输入。");
    assert.equal(intro.querySelector("span.mono").textContent, "gpt-6.3-astra");
    assert.equal($("audio-credentials").querySelector(".list-head").children.length, 5);
    assert.equal($("audio-detail"), null);
    assert.equal($("audio-model-select").value, "gpt-6.3-astra");
    for (const id of ["model", "fp-model", "pl-model", "siwc-model"]) assert.equal($(id).value, "gpt-6.1-sol");
    assert.deepEqual(ids("audio-"), [11, 12, 15, 33]);
    const types = $("audio-credential-type");
    assert.deepEqual([...types.options].map((o) => o.value), ["all", "openai:apikey", "openai:oauth", "openai:setup-token", "openai:upstream"]);
    assert.equal(types.options[0].textContent, "全部 OpenAI 账户");
    assert.ok(!$("audio-plan-filter").hidden && $("audio-credential-plan").options.length > 1);
    edit(types, "openai:setup-token", "change");
    assert.deepEqual(ids("audio-"), [15]);
    edit(types, "openai:apikey", "change");
    assert.deepEqual(ids("audio-"), [11]);
    assert.ok($("audio-plan-filter").hidden);
    assert.ok($("audio-clear").disabled && $("clear-all").disabled);
    const item = () => row("audio-", 11);
    item().querySelector("[data-audio-run]").click();
    await tick();
    assert.deepEqual(f.starts, [{ type: "audio", model: "gpt-6.3-astra", targets: [{ group_id: 101, account_id: 11 }] }]);
    edit(types, "all", "change");
    choose(ctx, "audio-model", "alias(high)");
    assert.equal(JSON.parse(w.localStorage.getItem("sub2api-codex-eval.prefs.audio")).model, "alias(high)");
    row("audio-", 12).querySelector("[data-audio-select]").click();
    await click("audio-run-batch");
    assert.deepEqual(f.starts[1], { type: "audio", model: "alias(high)", targets: [{ group_id: 101, account_id: 12 }] });
    await click("audio-mask");
    assert.ok(w.document.body.classList.contains("masked"));
    for (const prefix of ["", "fp-", "audio-", "pl-", "siwc-"]) assert.equal($(prefix + "mask").getAttribute("aria-pressed"), "true");
    await click("mask");
    assert.equal($("audio-mask").getAttribute("aria-pressed"), "false");

    const results = [
      ["heard", "ok", "听到音频", { answer: "LSLLSL" }],
      ["unsupported", "bad", "不支持音频", {}],
      ["unheard", "err", "没听到", { answer: "<NO_AUDIO>" }],
      ["cancelled", "skip", "测试已停止", { error: "cancelled" }],
      ["skipped", "skip", "已跳过", {}],
      ["failed", "err", "出错", { error: "<failure>" }],
    ];
    f.data.audio["11"] = results.map(([status, , , fields]) => ({ status, model: "alias(high)", time: "2026-10-17T12:00:00Z", ...fields }));
    await click("refresh");
    assert.ok(!$("audio-clear").disabled && !$("clear-all").disabled);
    assert.equal(item().querySelector(".latest .verdict.err").textContent, "出错");
    assert.equal(item().querySelectorAll(".model-meta").length, 1);
    item().querySelector(".toggle").click();
    assert.equal(item().querySelector(".toggle").getAttribute("aria-expanded"), "true");
    const cards = [...$("audio-rows").querySelectorAll(".history-card-body")].reverse();
    assert.equal(cards.length, results.length);
    for (const [i, [, tone, verdict, fields]] of results.entries()) {
      assert.equal(cards[i].querySelector(".verdict." + tone).textContent, verdict);
      assert.equal(cards[i].querySelector("span.mono")?.textContent, fields.answer);
      assert.equal(cards[i].querySelector("span.detail-warning")?.textContent, fields.error);
    }
    item().click();
    assert.equal(item().querySelector(".toggle").getAttribute("aria-expanded"), "false");
    await click("audio-clear");
    $("confirm-clear").returnValue = "confirm";
    $("confirm-clear").close();
    await tick();
    assert.deepEqual(f.requests.find((r) => r.url.endsWith("/clear-history")).body, { scope: "audio" });
    assert.ok($("audio-clear").disabled && $("clear-all").disabled);

    f.data.active.push({ id: "busy-audio", type: "audio", status: "running", target: { account_id: 33, group_id: 101 }, progress: null });
    await click("refresh");
    const shared = () => row("audio-", 33);
    const progress = shared().querySelector("progress");
    assert.deepEqual([progress.value, progress.max], [0, 1]);
    assert.ok(shared().querySelector("[data-audio-select]").disabled);
    assert.ok(row("fp-", 33).querySelector("[data-fp-run]").disabled);
    edit(types, "openai:oauth", "change");
    assert.ok($("audio-run-batch").disabled);
    shared().querySelector("[data-audio-cancel]").click();
    await tick();
    assert.deepEqual(f.requests.find((r) => r.url.endsWith("/cancel")).body, { run_id: "busy-audio" });
    assert.ok(shared().querySelector("[data-audio-cancel]").disabled);
    edit($("audio-group"), "202", "change");
    await tick();
    const blocked = shared().querySelector("[data-audio-run]");
    assert.ok(blocked.disabled && blocked.dataset.tip.includes("音频检测（其他分组）"));
  }, { "sub2api-codex-eval.prefs": "{}" });
}

async function checkGroupSelections() {
  const f = groupFixture();
  await page(f, async ({ $, row, edit, click }) => {
    const tabs = [["", "candy"], ["fp-", "fp"], ["audio-", "audio"], ["pl-", "pl"], ["siwc-", "siwc"]];
    const selections = () => tabs.map(([prefix, type]) => row(prefix, 33).querySelector("[data-" + type + "-select]"));
    for (const control of selections()) control.click();
    assert.ok(selections().every((control) => control.checked));
    f.settings.group_id = 202;
    await click("tab-settings");
    assert.equal($("audio-group").value, "202");
    assert.ok(selections().every((control) => !control.checked));
    for (const control of selections()) control.click();
    assert.ok(selections().every((control) => control.checked));
    edit($("audio-group"), "101", "change");
    await tick();
    assert.ok(selections().every((control) => !control.checked));
    for (const [prefix] of tabs) assert.equal($(prefix + "group").value, "101");
  });
}

async function checkSettings() {
  const f = groupFixture(), save = deferred(), oldRead = deferred();
  const serve = f.api;
  let holdRead = false, active = 0, peak = 0;
  Object.assign(f.settings, { account_type: "oauth", account_plan: "Pro ALL", enabled_only: true, degraded_remove_models: ["saved/absent"] });
  f.api = async (url, options) => {
    if (url.includes("/settings/")) {
      if (options.method === "GET" && holdRead) return oldRead.promise;
      if (options.method === "PUT") {
        peak = Math.max(peak, ++active);
        const response = await serve(url, options);
        if (f.writes.length === 1) await save.promise;
        active--;
        return response;
      }
    }
    return serve(url, options);
  };
  await page(f, async ({ $, field, w, edit, advance, click, ids }) => {
    assert.deepEqual(ids(""), [33]);
    assert.equal($("credential-plan").value, "Pro ALL");
    const secret = field("ntfy_password"), topic = field("ntfy_topic");
    assert.ok(secret.placeholder);
    assert.equal(secret.value, "");
    assert.equal(field("bark_url").placeholder, "");
    for (const value of ["a", "ab", "abc"]) edit(topic, value);
    edit(secret, "fixture-secret");
    assert.equal(await advance(400), 1);
    assert.equal(f.writes.length, 1);
    const first = f.writes[0];
    assert.deepEqual([first.group_id, first.account_type, first.account_plan, first.enabled_only], [101, "oauth", "Pro ALL", true]);
    assert.equal(first.ntfy_topic, "abc");
    assert.equal(first.ntfy_password, "fixture-secret");
    assert.deepEqual(first.degraded_remove_models, ["saved/absent"]);
    assert.equal($("inspection-settings").getAttribute("aria-busy"), "true");
    edit(secret, "newer-secret");
    edit(field("min_wait_minutes"), "22");
    edit(field("control_models"), true);
    $("inspection-model-tags").querySelector("button").click();
    edit($("inspection-model-custom"), "newer/absent");
    await click("inspection-model-add");
    await advance(400);
    assert.equal(f.writes.length, 1);
    save.resolve();
    await tick();
    assert.equal(peak, 1);
    assert.equal(f.writes.length, 2);
    assert.equal(f.writes[1].ntfy_password, "newer-secret");
    assert.equal(secret.type, "password");
    assert.equal(secret.value, "newer-secret");
    assert.equal(field("min_wait_minutes").value, "22");
    assert.deepEqual(tagIDs($), ["newer/absent"]);
    assert.deepEqual(f.writes[1].degraded_remove_models, ["newer/absent"]);
    secret.dispatchEvent(new w.Event("change", { bubbles: true }));
    await advance(400);
    assert.equal(f.writes.length, 2);
    holdRead = true;
    await click("tab-settings");
    edit(field("model"), "newly/saved");
    await advance(400);
    assert.equal(f.writes[2].ntfy_password, "");
    oldRead.resolve(settings());
    await tick();
    assert.equal(field("model").value, "newly/saved");
    holdRead = false;
    f.settings.ntfy_topic = "remote-value";
    f.settings.max_wait_minutes = 33;
    edit(field("model"), "newer/unsaved");
    await click("tab-settings");
    assert.equal(field("model").value, "newer/unsaved");
    assert.equal(secret.value, "newer-secret");
    assert.equal(topic.value, "remote-value");
    assert.equal(field("max_wait_minutes").value, "33");
    assert.ok(!JSON.stringify(w.localStorage).includes("newer-secret"));
    await page(f, async (reload) => {
      assert.equal(reload.field("ntfy_password").value, "");
      assert.ok(reload.field("ntfy_password").placeholder);
    }, Object.fromEntries(Object.entries(w.localStorage)));
  });
}

async function checkSettingsFailure() {
  const f = groupFixture(), serve = f.api, initial = deferred();
  let failing = true, attempts = 0;
  f.api = (url, options) => {
    if (url.includes("/settings/")) {
      if (options.method === "GET") return initial.promise;
      attempts++;
      if (failing) throw new Error("fixture-write");
    }
    return serve(url, options);
  };
  await page(f, async ({ $, w, field, edit, advance, ids }) => {
    edit(field("model"), "edited/before-load");
    initial.resolve({ ...settings(), group_id: 999, account_type: "oauth", account_plan: "Free", ntfy_password_configured: false });
    await tick();
    assert.equal(field("ntfy_password").placeholder, "");
    assert.equal(field("model").value, "edited/before-load");
    assert.equal($("group").value, "999");
    assert.equal($("credential-plan").value, "Free");
    assert.deepEqual(ids(""), []);
    edit(field("ntfy_topic"), "retain-after-failure");
    await advance(400);
    assert.equal($("inspection-save-status").textContent, "fixture-write");
    assert.equal(field("ntfy_topic").value, "retain-after-failure");
    failing = false;
    $("inspection-settings").dispatchEvent(new w.Event("submit", { bubbles: true, cancelable: true }));
    await tick();
    assert.equal(attempts, 2);
    assert.equal(f.writes[0].ntfy_topic, "retain-after-failure");
    assert.equal(f.writes[0].model, "edited/before-load");
    assert.equal($("inspection-save-status").hidden, true);
  });
}

async function checkInspectionPoll() {
  const f = groupFixture(), serve = f.api;
  const stateURL = "/api/v1/admin/codex-eval/inspection/state";
  const failure = "fixture-inspection-503";
  const reads = () => f.requests.filter((r) => r.url === stateURL && r.method === "GET").length;
  f.inspection = running;
  f.api = (url, options) => {
    if (url !== stateURL) return serve(url, options);
    f.api = serve;
    throw Object.assign(new Error(failure), { status: 503 });
  };
  await page(f, async ({ $, advance }) => {
    assert.equal(reads(), 1);
    for (const panel of ["candy-panel", "settings-panel"]) {
      assert.equal($(panel).textContent.includes(failure), false);
    }
    assert.equal($("inspection-status").hidden, true);
    await advance(20000);
    assert.equal(reads(), 2);
    assert.equal($("candy-panel").hidden, false);
    assert.equal($("inspection-status").hidden, false);
    assert.ok($("inspection-progress").textContent.includes("1/2"));
  });
}

async function checkControls() {
  const f = groupFixture(), serve = f.api, actions = [];
  let conflict = true;
  f.api = (url, options) => {
    if (url.includes("/inspection/") && options.method === "POST") {
      if (conflict) throw new Error("fixture-conflict");
      actions.push(url.split("/").at(-1));
      f.inspection = url.endsWith("/start") ? running : { ...idle, phase: "cancelled" };
      return f.inspection;
    }
    return serve(url, options);
  };
  await page(f, async ({ $, w, edit, click, field, advance }) => {
    const auto = $("inspection-auto-fields"), priority = $("inspection-priority-fields");
    const models = $("inspection-model-fields"), notify = $("inspection-notification-fields");
    for (const input of [$("inspection-enabled"), field("adjust_priority"), field("control_models"), field("notify_enabled")]) {
      assert.ok(input.getAttribute("aria-label"));
      assert.equal(input.closest("label").textContent.trim(), "");
    }
    assert.ok(auto.hidden && priority.hidden && models.hidden && !notify.hidden);
    const grid = auto.querySelector(".settings-grid");
    assert.equal(grid.children.length, 6);
    for (const [index, name] of [[0, "model"], [1, "effort"], [1, "test_type"], [4, "include_patterns"], [5, "exclude_patterns"]]) {
      assert.ok(grid.children[index].contains(field(name)));
    }
    assert.equal(models.closest("section").previousElementSibling, priority.closest("section"));
    edit(field("degraded_priority"), "5");
    await advance(400);
    assert.ok(field("degraded_priority").validity.customError);
    assert.equal($("inspection-save-status").textContent, field("degraded_priority").validationMessage);
    assert.equal(f.writes.length, 0);
    field("adjust_priority").click();
    assert.equal(priority.hidden, false);
    edit(field("normal_priority"), "0");
    assert.equal(field("normal_priority").checkValidity(), false);
    edit(field("normal_priority"), "1");
    edit(field("degraded_priority"), "99");
    assert.equal(field("normal_priority").checkValidity(), true);
    field("adjust_priority").click();
    edit(field("ntfy_topic"), "retained-topic");
    field("notify_enabled").click();
    assert.ok(notify.hidden);
    assert.deepEqual(tagIDs($), settings().degraded_remove_models);
    field("control_models").click();
    assert.ok(!models.hidden && auto.hidden);
    await click("inspection-model-trigger");
    assert.equal($("inspection-model-trigger").getAttribute("aria-expanded"), "true");
    assert.ok(models.querySelector('[data-inspection-model="gpt-6-astra"]'));
    edit($("inspection-model-search"), "catalog/extra");
    assert.equal($("inspection-model-options").children.length, 1);
    $("inspection-model-options").firstElementChild.click();
    assert.ok(tagIDs($).includes("catalog/extra"));
    models.querySelector('[data-remove-model="catalog/extra"]').click();
    assert.ok(!tagIDs($).includes("catalog/extra"));
    $("inspection-model-search").dispatchEvent(new w.KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    assert.ok($("inspection-model-dropdown").hidden);
    assert.equal(w.document.activeElement, $("inspection-model-trigger"));
    await click("inspection-model-trigger");
    await click("inspection-save-status");
    assert.ok($("inspection-model-dropdown").hidden);
    f.models = [];
    await click("refresh");
    edit($("inspection-model-custom"), "custom/absent");
    await click("inspection-model-add");
    assert.equal($("inspection-model-custom").value, "");
    field("control_models").click();
    $("inspection-enabled").click();
    assert.ok(!auto.hidden && models.hidden);
    edit(field("model"), "custom/collapsed-model");
    edit(field("min_wait_minutes"), "22");
    edit(field("max_wait_minutes"), "31");
    edit(field("max_tests_per_account"), "2");
    $("inspection-enabled").click();
    await advance(400);
    const saved = f.writes.at(-1);
    assert.deepEqual([saved.enabled, saved.model, saved.min_wait_minutes, saved.max_wait_minutes, saved.max_tests_per_account],
      [false, "custom/collapsed-model", 22, 31, 2]);
    assert.deepEqual([saved.control_models, saved.notify_enabled, saved.ntfy_topic], [false, false, "retained-topic"]);
    assert.deepEqual(saved.degraded_remove_models, [...settings().degraded_remove_models, "custom/absent"]);
    assert.ok(auto.hidden && $("inspection-status").hidden);
    assert.equal($("inspection-start").disabled, false);
    await click("inspection-start");
    assert.ok($("inspection-save-status").classList.contains("error"));
    assert.equal($("inspection-save-status").textContent, "fixture-conflict");
    conflict = false;
    await click("inspection-start");
    assert.equal($("inspection-stop").disabled, false);
    const phase = $("inspection-phase").textContent;
    assert.ok(phase);
    assert.ok($("inspection-progress").textContent.includes("1/2"));
    await click("inspection-stop");
    assert.ok($("inspection-phase").textContent);
    assert.notEqual($("inspection-phase").textContent, phase);
    assert.deepEqual(actions, ["start", "stop"]);
    f.inspection = { ...idle, phase: "failed", error: "fixture-failure" };
    await click("tab-settings");
    assert.equal($("inspection-status").hidden, true);
    assert.equal($("inspection-progress").textContent, "");
    assert.equal($("inspection-phase").textContent, "");
    f.inspection = { ...idle, next_run_at: "2026-10-17T12:00:00Z" };
    await click("tab-settings");
    assert.ok(!$("inspection-status").hidden && $("inspection-next").textContent);
    for (const [value, id] of [["fingerprint", "fp-credentials"], ["candy", "candy-credentials"]]) {
      edit(field("test_type"), value, "change");
      assert.equal($("inspection-status").parentElement, $(id).querySelector(".credential-head"));
    }
    $("inspection-enabled").click();
    assert.equal(field("min_wait_minutes").value, "22");
    assert.equal(field("model").value, "custom/collapsed-model");
  });
}

async function checkInventory() {
  const f = groupFixture(), serve = f.api, late = deferred();
  let error = "", hold = false;
  const shared = f.accounts.find((a) => a.id === 33);
  shared.extra = { codex_eval_inspection_verdict: "degraded" };
  const notification = "fixture-notification-33";
  f.settings.enabled = true;
  f.inspection = { ...idle, enabled: true, phase: "completed", done: 1, total: 1,
    finished_at: "2026-10-17T12:04:00Z", next_run_at: "2026-10-17T12:24:00Z",
    results: [{ account_id: 33, account_name: "before-rename", priority: 42, target_priority: 80,
      tests: 1, outcome: "updated", run_ids: ["inspection-run"], notification_error: notification }] };
  f.data.candy["33"] = [{ run_id: "inspection-run:1", time: "2026-10-17T12:00:00Z", model: "saved/literal",
    effort: "low", ok: true, answer: "**shared Candy answer**", duration_ms: 20, input_tokens: 10, output_tokens: 4 }];
  f.api = async (url, options) => {
    if (error && url.includes(error)) throw Object.assign(new Error("fixture-offline"), { status: error === "/codex-eval/state" ? 503 : 500 });
    if (hold && url.includes("group=101")) await late.promise;
    return serve(url, options);
  };
  await page(f, async ({ $, w, row, click, ids, edit, advance }) => {
    assert.ok(f.calls.some((url) => url.endsWith("/inspection/state")));
    assert.ok(!$("inspection-status").hidden && $("inspection-next").textContent);
    for (const panel of ["candy-panel", "settings-panel"]) {
      assert.equal($(panel).textContent.includes(notification), false);
    }
    for (const prefix of prefixes) {
      assert.deepEqual(ids(prefix), [11, 33]);
      const tags = row(prefix, 33).querySelectorAll(".tags > .tag");
      assert.equal(tags.length, 4);
      assert.equal(tags[2].textContent, "P10");
      assert.ok(tags[2].nextElementSibling);
    }
    const models = () => f.calls.filter((url) => url.endsWith("/models")).length;
    const before = models();
    await advance(20000);
    assert.equal(models(), before);
    const account = row("", 33);
    assert.equal(account.querySelector(".name").textContent, "shared");
    const mark = account.querySelector("[data-auth]");
    mark.dispatchEvent(new w.MouseEvent("mouseover", { bubbles: true }));
    assert.equal($("tip").querySelector("strong").textContent, "shared Candy answer");
    mark.dispatchEvent(new w.MouseEvent("mouseout", { bubbles: true }));
    account.click();
    const history = account.closest(".row");
    assert.equal(history.querySelector(".answer-content strong").textContent, "shared Candy answer");
    history.querySelector("[data-answer]").click();
    assert.equal(history.querySelector("[data-answer]").getAttribute("aria-expanded"), "true");
    edit($("pl-variant"), "all-in-one");
    for (const prefix of prefixes) await click(prefix + "run-batch");
    assert.deepEqual(f.starts.map(targetIDs), [[11, 33], [11, 33], [11, 33]]);
    assert.deepEqual(f.starts.map((b) => b.type), ["candy", "fingerprint", "pelican"]);
    row("pl-", 11).querySelector("[data-pl-run]").click();
    await tick();
    edit($("pl-variant"), "original");
    assert.deepEqual(targetIDs(f.starts[3]), [11]);
    assert.ok(f.starts.slice(2).every((b) => b.variant === "all-in-one"));
    assert.ok(f.starts.every((b) => b.targets.every((a) => a.group_id === 101)));
    f.accounts.find((a) => a.id === 11).group_ids = [202];
    error = "/accounts?";
    await advance(20000);
    assert.equal($("catalog-error").hidden, false);
    for (const prefix of prefixes) {
      assert.ok($(prefix + "run-batch").disabled);
      assert.ok(row(prefix, 33).querySelector("button.btn").disabled);
      await click(prefix + "run-batch");
    }
    assert.equal(f.starts.length, 4);
    error = "/codex-eval/state";
    Object.assign(shared, { name: "updated", priority: 99, extra: { codex_eval_inspection_verdict: "normal" } });
    await advance(20000);
    assert.ok($("catalog-error").hidden && !$("load-error").hidden);
    for (const prefix of prefixes) {
      assert.deepEqual(ids(prefix), [33]);
      assert.equal(row(prefix, 33).querySelector(".name").textContent, "updated");
      const tags = row(prefix, 33).querySelectorAll(".tags > .tag");
      assert.equal(tags.length, 3);
      assert.equal(tags[2].textContent, "P99");
      assert.equal(tags[2].nextElementSibling, null);
      await click(prefix + "run-batch");
      assert.deepEqual(f.starts.at(-1).targets, [{ group_id: 101, account_id: 33 }]);
    }
    assert.equal(f.starts.length, 7);
    assert.equal($("load-error").hidden, false);
    assert.equal($("rows").querySelector(".answer-content strong").textContent, "shared Candy answer");
    error = "/models";
    await click("refresh");
    assert.ok(!$("catalog-error").hidden && $("load-error").hidden);
    row("", 33).querySelector("[data-candy-run]").click();
    await tick();
    assert.equal(f.starts.length, 8);
    error = "";
    hold = true;
    $("refresh").click();
    await tick();
    edit($("group"), "202", "change");
    await tick();
    late.resolve();
    await tick();
    for (const prefix of prefixes) {
      assert.equal($(prefix + "group").value, "202");
      assert.deepEqual(ids(prefix), [11, 22, 33, 55, 66, 77]);
      await click(prefix + "run-batch");
      assert.deepEqual(targetIDs(f.starts.at(-1)), [11, 22, 33]);
      assert.ok(f.starts.at(-1).targets.every((target) => target.group_id === 202));
    }
  });
}

async function checkParticipation() {
  const f = groupFixture(), serve = f.api, saving = deferred(), refresh = deferred();
  const shared = f.accounts.find((a) => a.id === 33);
  let delay = false, reject = false;
  f.data.candy["33"] = [{ time: "2026-10-17T12:00:00Z", model: "saved/literal", error: "original test error" }];
  f.api = async (url, options) => {
    if (url.endsWith("/accounts/33/codex-eval-inspection")) {
      if (reject) throw new Error("fixture-save");
      await saving.promise;
      shared.extra = { codex_eval_inspection_enabled: options.body.enabled };
      return { account_id: 33, enabled: options.body.enabled };
    }
    if (delay && url.includes("/accounts?")) await refresh.promise;
    return serve(url, options);
  };
  await page(f, async ({ $, row, click, advance }) => {
    const cols = $("candy-credentials").querySelectorAll(".list-head > div");
    assert.equal(cols.length, 7);
    assert.notEqual(cols[5].textContent, cols[4].textContent);
    assert.equal($("fp-credentials").querySelectorAll(".list-head > div").length, 6);
    const item = row("", 33);
    const control = () => item.querySelector("[data-inspection-enable]");
    const labels = [control(), item.querySelector("[data-enable]")].map((e) => e.getAttribute("aria-label"));
    assert.ok(labels.every(Boolean) && labels[0] !== labels[1]);
    item.querySelector("[data-candy-select]").click();
    item.click();
    assert.equal(item.closest(".row").querySelector(".answer-content").textContent, "original test error");
    delay = true;
    await advance(20000);
    assert.equal(row("", 33), item);
    assert.ok(item.querySelector("[data-candy-select]").checked);
    assert.ok(item.closest(".row").classList.contains("open"));
    delay = false;
    refresh.resolve();
    await tick();
    assert.equal(row("", 33), item);
    control().click();
    await click("refresh");
    assert.ok(!control().checked && control().disabled);
    assert.ok(item.querySelector("[data-enable]").checked);
    assert.ok(row("", 11).querySelector("[data-inspection-enable]").checked);
    assert.equal($("inspection-enabled").checked, false);
    saving.resolve();
    await tick();
    assert.deepEqual(f.requests.filter((r) => r.method === "PUT").map((r) => r.body), [{ enabled: false }]);
    assert.ok(!control().checked && !control().disabled);
    reject = true;
    control().click();
    await tick();
    assert.ok(!control().checked && !control().disabled);
    assert.ok(item.querySelector(".inspection-cell [role=alert]").textContent.includes("fixture-save"));
    assert.equal($("inspection-save-status").textContent, "");
    f.inspection = running;
    await click("tab-settings");
    shared.priority = 99;
    shared.extra = { codex_eval_inspection_verdict: "degraded" };
    f.inspection = { ...idle, phase: "completed", finished_at: "2026-10-17T12:04:00Z" };
    await click("tab-settings");
    assert.equal(item.querySelectorAll(".tags > .tag").length, 4);
    const before = f.calls.filter((url) => url.includes("/accounts?")).length;
    await click("tab-settings");
    assert.equal(f.calls.filter((url) => url.includes("/accounts?")).length, before);
    row("audio-", 33).querySelector("[data-audio-select]").click();
    assert.ok($("audio-select-all").indeterminate);
    f.api = async () => { throw Object.assign(new Error("session"), { status: 401 }); };
    await click("refresh");
    assert.ok($("app").hidden && !$("login").hidden);
    assert.equal($("rows").querySelectorAll("[data-row]").length, 0);
    assert.equal($("audio-rows").querySelectorAll("[data-row]").length, 0);
    assert.ok($("audio-select-all").disabled && !$("audio-select-all").indeterminate);
    const total = f.requests.length;
    await advance(20000);
    assert.equal(f.requests.length, total);
  });
}

async function checkProviders() {
  const f = groupFixture();
  f.groups.push({ id: 303, name: "Composite Mix", platform: "composite" }, { id: 404, name: "DeepSeek Pool", platform: "deepseek" });
  const providers = ["anthropic", "gemini", "antigravity", "deepseek"];
  f.accounts.push(fixtureAccount(88, "shadow", [101], { type: "oauth", parent_plan_type: "pro" }),
    ...providers.map((platform, i) => fixtureAccount(91 + i, platform, [101], { platform })));
  Object.assign(f.settings, { account_type: "oauth", account_plan: "Pro ALL", test_type: "fingerprint",
    include_patterns: ["*team*", "*@company.com"], exclude_patterns: ["*staging*"] });
  f.data.siwc = {
    "33": [{ id: "siwc-33", model: "gpt-5.4", status: "available", time: "2026-10-17T12:00:00Z", duration_ms: 42, input_tokens: 5, output_tokens: 1 }],
    "88": [{ id: "siwc-88", model: "gpt-5.4", status: "restricted", time: "2026-10-17T12:01:00Z", duration_ms: 30, http_status: 403,
      code: "subscription_sharing_user_not_eligible", error: "fixture-restriction" }],
  };
  await page(f, async (ctx) => {
    const { $, edit, field, ids, advance, detail, click } = ctx;
    assert.deepEqual([...$("group").options].map((o) => o.value), ["101", "202", "303", "404"]);
    assert.equal($("inspection-status").parentElement, $("fp-credentials").querySelector(".credential-head"));
    assert.deepEqual(ids(""), [33, 88]);
    edit($("credential-plan"), "Pro 200", "change");
    assert.deepEqual(ids(""), [33, 88]);
    edit($("credential-plan"), "all", "change");
    assert.ok([...$("credential-type").options].some((o) => o.value === "deepseek:apikey"));
    for (const [i, platform] of providers.entries()) {
      edit($("credential-type"), platform + ":apikey", "change");
      assert.deepEqual(ids(""), [91 + i]);
    }
    const include = field("include_patterns");
    assert.equal(include.value, "*team*, *@company.com");
    edit(include, "[unclosed");
    await advance(400);
    assert.ok(include.validity.customError && include.validationMessage !== "");
    edit(include, "*prod*, *@example.com");
    await advance(400);
    assert.equal(f.writes[0].test_type, "fingerprint");
    assert.deepEqual(f.writes[0].include_patterns, ["*prod*", "*@example.com"]);
    assert.deepEqual(f.writes[0].exclude_patterns, ["*staging*"]);
    await click("tab-siwc");
    choose(ctx, "siwc-model", "gpt-5.4");
    assert.deepEqual(ids("siwc-"), [33, 88]);
    const ok = await detail("siwc", 33, "siwc-33");
    assert.ok(ok.querySelector(".verdict.ok"));
    assert.equal(ok.querySelector(".result-dialog-meta .mono").textContent, f.data.siwc["33"][0].model);
    await click("siwc-detail-close");
    const denied = await detail("siwc", 88, "siwc-88");
    assert.ok(denied.querySelector(".verdict.bad"));
    assert.ok(denied.querySelector(".result-dialog-meta").textContent.includes("403"));
    assert.equal(denied.querySelector(".meta.mono").textContent, f.data.siwc["88"][0].code);
    assert.equal(denied.querySelector(".detail-warning").textContent, f.data.siwc["88"][0].error);
    await click("siwc-detail-close");
    await click("siwc-run-batch");
    assert.equal(f.starts[0].type, "siwc");
    assert.equal(f.starts[0].model, "gpt-5.4");
    assert.deepEqual(targetIDs(f.starts[0]), [33, 88]);
  });
}

async function checkRateLimit() {
  const f = groupFixture(), until = new Date(Date.now() + 3600000).toISOString();
  f.accounts.find((a) => a.id === 33).rate_limit_reset_at = until;
  const restrictions = [{}, { schedulable: false }, { temp_unschedulable_until: until }, { status: "error" },
    { overload_until: until }, { rate_limit_reset_at: until, temp_unschedulable_until: until }, {}];
  f.accounts.push(...restrictions.map((extra, i) => fixtureAccount(88 + i, "oauth-" + i, [101], { type: "oauth", ...extra })));
  f.data.active.push({ id: "busy-siwc", type: "siwc", target: { account_id: 94, group_id: 101 }, progress: { done: 0, total: 1 } });
  await page(f, async ({ $, row, click }) => {
    const item = () => row("siwc-", 33);
    const selected = () => item().querySelector("[data-siwc-select]");
    assert.equal(item().querySelectorAll(".tags > .tag.warn").length, 1);
    assert.equal(row("siwc-", 88).querySelectorAll(".tags > .tag.warn").length, 0);
    assert.equal(item().querySelector('[data-siwc-run="33"]').disabled, false);
    assert.equal(selected().disabled, false);
    for (const id of [89, 90, 91, 92, 93]) assert.ok(row("siwc-", id).querySelector("[data-siwc-run]").disabled);
    for (const [prefix, type] of [["", "candy"], ["fp-", "fp"], ["pl-", "pl"]]) {
      assert.ok(row(prefix, 33).querySelector('[data-' + type + '-run="33"]').disabled);
    }
    item().querySelector("[data-siwc-run]").click();
    await tick();
    assert.deepEqual(targetIDs(f.starts[0]), [33]);
    selected().click();
    await click("refresh");
    assert.ok(selected().checked);
    await click("siwc-run-batch");
    assert.deepEqual(targetIDs(f.starts[1]), [33]);
    selected().click();
    await click("siwc-select-all");
    assert.ok(selected().checked);
    await click("siwc-run-batch");
    assert.deepEqual(targetIDs(f.starts[2]), [33, 88]);
    assert.equal(f.accounts.find((a) => a.id === 33).rate_limit_reset_at, until);
  });
}

(async () => {
  for (const check of [checkEntry, checkPreferences, checkFingerprint, checkAudio, checkGroupSelections, checkSettings, checkSettingsFailure,
    checkInspectionPoll, checkControls, checkInventory, checkParticipation, checkProviders, checkRateLimit]) await check();
  console.log("Codex page checks passed.");
})().catch((error) => { console.error(error); process.exitCode = 1; });
