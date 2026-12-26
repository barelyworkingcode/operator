// The page suite's browser driver. Go writes one JSON command per line on stdin; this answers one JSON line per command, in the
// same "id". One WebKit for the whole test binary, one context (and one page) per "ctx" command, called a tab.
const fs = require("fs");
const path = require("path");
const readline = require("readline");
const core = process.env.PW_CORE || "/opt/pw";
// The box image unpacks playwright-core at the core path; a worker image npm-installs it one level down.
const pw = fs.existsSync(path.join(core, "index.js")) ? require(core) : require(path.join(core, "node_modules", "playwright-core"));

const ART = path.join(process.env.OPTEST_ROOT || "/t", "page-artifacts");
const tabs = new Map();
let browser, seq = 0;

const safe = (s) => String(s || "test").replace(/[^A-Za-z0-9_.-]+/g, "_");

async function fail(tab, e) {
  let artifact = "";
  try {
    const dir = path.join(ART, safe(tab && tab.test), String(++seq));
    fs.mkdirSync(dir, { recursive: true });
    await tab.page.screenshot({ path: path.join(dir, "page.png") });
    fs.writeFileSync(path.join(dir, "dom.html"), await tab.page.content());
    artifact = dir;
  } catch (_) {}
  return { ok: false, error: String((e && e.message) || e).split("\n")[0], artifact };
}

const ops = {
  async ctx(c) {
    const v = c.view;
    const ctx = await browser.newContext({
      viewport: { width: v.width, height: v.height },
      deviceScaleFactor: v.scale,
      isMobile: v.touch,
      hasTouch: v.touch,
    });
    ctx.setDefaultTimeout(30000);
    if (c.clock) await ctx.clock.install();   // before any page script: Date and the timers are the clock's
    const page = await ctx.newPage();
    const tab = { ctx, page, touch: v.touch, test: c.test, errors: [], requests: [] };
    page.on("request", (r) => tab.requests.push(r.url()));
    page.on("console", (m) => { if (m.type() === "error") tab.errors.push(m.text()); });
    page.on("pageerror", (e) => tab.errors.push(String(e)));
    const id = String(++seq);
    tabs.set(id, tab);
    return { tab: id };
  },
  async open(c, tab) { await tab.page.goto(c.url, { waitUntil: "load" }); return {}; },
  async tap(c, tab) { await (tab.touch ? tab.page.tap(c.sel) : tab.page.click(c.sel)); return {}; },
  async click(c, tab) { await tab.page.click(c.sel); return {}; },
  async dblclick(c, tab) { await tab.page.dblclick(c.sel); return {}; },
  async fill(c, tab) { await tab.page.fill(c.sel, c.text); return {}; },
  async press(c, tab) { await tab.page.press(c.sel || "body", c.key); return {}; },
  // fileinput: set the files of an <input type=file> from bytes (base64), as a pick in the file chooser does; no dialog is opened.
  async fileinput(c, tab) {
    await tab.page.setInputFiles(c.sel, c.files.map((f) => ({ name: f.name, mimeType: f.type, buffer: Buffer.from(f.data, "base64") })));
    return {};
  },
  // download: tap or click sel, wait for the browser's download and answer its file name and sha-256.
  async download(c, tab) {
    const [d] = await Promise.all([tab.page.waitForEvent("download"), tab.touch ? tab.page.tap(c.sel) : tab.page.click(c.sel)]);
    const p = await d.path();
    return { value: { name: d.suggestedFilename(), sha: require("crypto").createHash("sha256").update(fs.readFileSync(p)).digest("hex") } };
  },
  async text(c, tab) { return { value: await tab.page.innerText(c.sel) }; },
  async count(c, tab) { return { value: await tab.page.locator(c.sel).count() }; },
  async wait(c, tab) {
    // expr is a JS function (with arg) or an expression; the wait polls it in the page until it is truthy.
    const f = c.arg === undefined || c.arg === null ? c.expr : new Function("return (" + c.expr + ")")();
    const opts = { timeout: c.timeout || 30000 };
    if (c.polling !== undefined) opts.polling = c.polling; // a timer poll, for a predicate that must be re-read without a frame
    await tab.page.waitForFunction(f, c.arg, opts);
    return {};
  },
  async eval(c, tab) { return { value: await tab.page.evaluate(c.expr) }; },
  async errors(c, tab) { return { value: tab.errors }; },
  // requests: every URL the tab asked for since it opened, the page's own included.
  async requests(c, tab) { return { value: tab.requests }; },
  async reload(c, tab) { await tab.page.reload({ waitUntil: "load" }); return {}; },
  // Drag: mouse down on the middle of sel, stepwise moves, up.
  async dragstart(c, tab) {
    const b = await tab.page.locator(c.sel).boundingBox();
    if (!b) throw new Error("dragstart: no box for " + c.sel);
    tab.drag = { x: b.x + b.width / 2, y: b.y + b.height / 2 };
    await tab.page.mouse.move(tab.drag.x, tab.drag.y);
    await tab.page.mouse.down();
    return {};
  },
  async dragmove(c, tab) {
    if (!tab.drag) throw new Error("dragmove: no drag started");
    const n = c.steps || 8;
    for (let i = 1; i <= n; i++) {
      await tab.page.mouse.move(tab.drag.x + (c.dx * i) / n, tab.drag.y + (c.dy || 0) * i / n);
      await tab.page.evaluate(() => new Promise((r) => requestAnimationFrame(() => r())));
    }
    return {};
  },
  async dragend(c, tab) { await tab.page.mouse.up(); tab.drag = null; return {}; },
  // Swipe: a touch swipe of sel by dx pixels, as touchstart and touchend events at the element's middle. Playwright has no touch drag and
  // WebKit has no CDP, so the events are dispatched in the page with the touch lists the page reads (clientX, clientY).
  async swipe(c, tab) {
    await tab.page.evaluate(({ sel, dx }) => {
      const e = document.querySelector(sel);
      if (!e) throw new Error("swipe: no element " + sel);
      const r = e.getBoundingClientRect(), x = r.x + r.width / 2, y = r.y + r.height / 2;
      const fire = (type, cx) => {
        const ev = new Event(type, { bubbles: true, cancelable: true });
        const t = [{ clientX: cx, clientY: y, target: e }];
        Object.defineProperty(ev, type === "touchend" ? "changedTouches" : "touches", { value: t });
        e.dispatchEvent(ev);
      };
      fire("touchstart", x);
      fire("touchend", x + dx);
    }, { sel: c.sel, dx: c.dx });
    return {};
  },
  // clock: move the installed clock forward by ms; due timers fire once (the page's 1 s ticker runs once per jump).
  async clock(c, tab) { await tab.ctx.clock.fastForward(c.ms); return {}; },
  // frameeval: evaluate expr in the first frame whose url contains c.match (a mockup frame is sandboxed and cross-site: only the driver reads it).
  async frameeval(c, tab) {
    const f = tab.page.frames().find((x) => x.url().includes(c.match));
    if (!f) throw new Error("frameeval: no frame matching " + c.match);
    return { value: await f.evaluate(c.expr) };
  },
  // scheme: emulate the system colour scheme ("light" or "dark") of the page and its frames.
  async scheme(c, tab) { await tab.page.emulateMedia({ colorScheme: c.scheme }); return {}; },
  // initscript: run script in every page of the tab's context before the page's own scripts (after the next load).
  async initscript(c, tab) { await tab.ctx.addInitScript({ content: c.script }); return {}; },
  // webauthn: add a CTAP2 platform authenticator that answers every ceremony at once (Chromium only; CDP).
  async webauthn(c, tab) {
    const cdp = await tab.ctx.newCDPSession(tab.page);
    await cdp.send("WebAuthn.enable");
    await cdp.send("WebAuthn.addVirtualAuthenticator", { options: {
      protocol: "ctap2", transport: "internal", hasResidentKey: true, hasUserVerification: true,
      isUserVerified: true, automaticPresenceSimulation: true,
    } });
    return {};
  },
  async shot(c, tab) {
    const dir = path.join(ART, safe(tab.test));
    fs.mkdirSync(dir, { recursive: true });
    await tab.page.screenshot({ path: path.join(dir, safe(c.name) + ".png") });
    return {};
  },
  async close(c, tab) { tabs.delete(c.tab); await tab.ctx.close(); return {}; },
};

async function handle(line) {
  let c;
  try { c = JSON.parse(line); } catch (e) { return; }
  const out = (o) => process.stdout.write(JSON.stringify({ id: c.id, ...o }) + "\n");
  if (c.cmd === "quit") {
    try { await browser.close(); } catch (_) {}
    out({ ok: true });
    process.exit(0);
  }
  const tab = tabs.get(c.tab);
  try {
    if (!ops[c.cmd]) throw new Error("unknown command " + c.cmd);
    if (c.cmd !== "ctx" && !tab) throw new Error("no such tab " + c.tab);
    const timeout = new Promise((_, rej) => setTimeout(() => rej(new Error(c.cmd + " timed out after 30s")), (c.timeout || 30000) + 2000).unref());
    out({ ok: true, ...(await Promise.race([ops[c.cmd](c, tab), timeout])) });
  } catch (e) {
    out(await fail(tab, e));
  }
}

(async () => {
  browser = await pw[process.env.PW_ENGINE || "webkit"].launch();
  process.stdout.write(JSON.stringify({ id: 0, ok: true }) + "\n");
  const rl = readline.createInterface({ input: process.stdin });
  rl.on("line", (l) => { handle(l); });
  rl.on("close", async () => { try { await browser.close(); } catch (_) {} process.exit(0); });
})().catch((e) => { console.error(e); process.exit(1); });
