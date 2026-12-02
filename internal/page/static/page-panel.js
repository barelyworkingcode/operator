"use strict";
// ---------- panel: the chrome Settings uses (a popover on a wide screen, a bottom sheet on a phone) ----------
// One panel at a time. data-state runs opening, open, closing; the element is gone after closing.
(function () {
  const NARROW = "(max-width:640px)";
  const DRAG_CLOSE = 64;
  let cur = null; // {el, scrim, opener}

  function mk(tag, cls, text) { const e = document.createElement(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; }
  function reduced() { return !!(window.opPrefs && window.opPrefs.reduceMotion()); }
  function animates(e) { return !reduced() && parseFloat(getComputedStyle(e).transitionDuration) > 0; }

  window.panelIsSheet = function () { return !!(window.matchMedia && matchMedia(NARROW).matches); };

  // done runs fn once the element's transition ends; at once when none runs. The timer only covers a transition that never fires (a hidden tab).
  function after(e, fn) {
    if (!animates(e)) return fn();
    let fired = false;
    const go = () => { if (fired) return; fired = true; e.removeEventListener("transitionend", on); fn(); };
    const on = ev => { if (ev.target === e) go(); };
    e.addEventListener("transitionend", on);
    setTimeout(go, 600);
  }

  function closeCurrent() {
    if (!cur) return;
    const {el, scrim, opener} = cur;
    cur = null;
    if (scrim) scrim.remove();
    if (opener) { opener.setAttribute("aria-expanded", "false"); if (document.contains(opener)) opener.focus({preventScroll: true}); }
    el.style.transform = "";
    el.dataset.state = "closing";
    after(el, () => el.remove());
  }

  window.panelCloseAll = function () {
    closeCurrent();
    const k = document.getElementById("keysPanel");
    if (k) { k.remove(); if (typeof keyCapture !== "undefined") keyCapture = null; }
  };

  // dragHandle closes the sheet when a finger pulls the handle down past DRAG_CLOSE px.
  function dragHandle(handle, panel, close) {
    let y0 = null;
    handle.addEventListener("pointerdown", ev => { y0 = ev.clientY; handle.setPointerCapture(ev.pointerId); panel.style.transition = "none"; });
    handle.addEventListener("pointermove", ev => {
      if (y0 === null) return;
      panel.style.transform = "translateY(" + Math.max(0, ev.clientY - y0) + "px)";
    });
    const end = ev => {
      if (y0 === null) return;
      const dy = ev.clientY - y0; y0 = null;
      panel.style.transition = "";
      if (ev.type !== "pointercancel" && dy > DRAG_CLOSE) close(); else panel.style.transform = "";
    };
    handle.addEventListener("pointerup", end);
    handle.addEventListener("pointercancel", end);
  }

  window.panelOpen = function (o) {
    window.panelCloseAll();
    const sheet = window.panelIsSheet();
    const p = mk("section", "panel" + (sheet ? " sheet" : ""));
    p.id = o.id; p.setAttribute("role", "dialog"); p.setAttribute("aria-label", o.title); p.tabIndex = -1;
    p.dataset.state = "opening";
    const close = () => { if (cur && cur.el === p) closeCurrent(); };
    let scrim = null;
    if (sheet) {
      scrim = mk("div", "scrim"); scrim.id = "panelScrim";
      scrim.addEventListener("click", close);
      document.body.appendChild(scrim);
      const h = mk("div", "handle"); h.setAttribute("aria-hidden", "true"); h.appendChild(mk("span"));
      dragHandle(h, p, close);
      p.appendChild(h);
    }
    const head = mk("div", "ph"); head.appendChild(mk("h2", null, o.title));
    p.appendChild(head);
    const body = mk("div", "pb"); body.appendChild(o.body);
    p.appendChild(body);
    if (o.footer || sheet) {
      const pf = mk("div", "pf");
      if (o.footer) { o.footer.classList.add("pfin"); pf.appendChild(o.footer); }
      if (sheet) {
        const done = mk("button", "btn primary", "Done"); done.type = "button"; done.dataset.panel = "done";
        done.addEventListener("click", close);
        pf.appendChild(done);
      }
      p.appendChild(pf);
    }
    if (!sheet) {
      const bar = document.querySelector("header.top");
      if (bar) p.style.top = Math.round(bar.getBoundingClientRect().bottom + 4) + "px";
    }
    document.body.appendChild(p);
    cur = {el: p, scrim, opener: o.opener};
    if (o.opener) o.opener.setAttribute("aria-expanded", "true");
    p.focus({preventScroll: true});
    if (animates(p)) {
      void p.offsetWidth; // commit the opening style, then let the transition run
      p.classList.add("go");
      after(p, () => { if (p.isConnected && p.dataset.state === "opening") p.dataset.state = "open"; });
    } else p.dataset.state = "open";
    return {el: p, close};
  };

  // Esc closes the panel and stops there: page.js would otherwise zoom out.
  addEventListener("keydown", ev => {
    if (ev.key !== "Escape") return;
    if (cur) { ev.preventDefault(); ev.stopPropagation(); closeCurrent(); return; }
    // The Keys panel closes on Esc too; an Esc that page.js uses to cancel a key capture (keyCapture set) leaves it open.
    if (!(typeof keyCapture !== "undefined" && keyCapture) && closeKeys()) { ev.preventDefault(); ev.stopPropagation(); }
  }, true);

  function closeKeys() {
    const k = document.getElementById("keysPanel");
    if (!k) return false;
    k.remove(); if (typeof keyCapture !== "undefined") keyCapture = null;
    return true;
  }

  // A tap outside the Keys panel closes it; its button (wide screen) toggles it by itself.
  document.addEventListener("pointerdown", ev => {
    const k = document.getElementById("keysPanel");
    if (!k || k.contains(ev.target)) return;
    const b = document.getElementById("keysBtn");
    if (b && b.contains(ev.target)) return;
    closeKeys();
  }, true);

  // A tap outside a wide panel closes it; the opener is left to its own click, which toggles.
  document.addEventListener("pointerdown", ev => {
    if (!cur || cur.scrim) return;
    const t = ev.target;
    if (cur.el.contains(t) || (cur.opener && cur.opener.contains(t))) return;
    closeCurrent();
  }, true);

  // Crossing the 640 px break swaps panel for sheet, so the open one closes.
  if (window.matchMedia) matchMedia(NARROW).addEventListener("change", () => window.panelCloseAll());
})();
