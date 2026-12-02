"use strict";
// ---------- settings: the gear and the panel it opens ----------
// Display choices go through window.opPrefs (prefs.js). Only the start-open rows write storage here, in op-page-fold.
(function () {
  const gear = document.getElementById("gearBtn");
  if (!gear) return;
  if (!window.opPrefs || typeof panelOpen !== "function") { gear.remove(); return; }

  const ACCENTS = {teal: "#2d5f73", blue: "#2f5fc0", violet: "#5f44b8", green: "#23784c", amber: "#9a5b00", rose: "#b0205a"};
  const THEMES = [["system", "System", ["#fbfbfc", "#171c20"]], ["light", "Light", ["#fbfbfc"]], ["dark", "Dark", ["#171c20"]], ["contrast", "High contrast", ["#000000"]]];
  const SIZES = [["small", "Small"], ["default", "Default"], ["large", "Large"], ["xlarge", "Extra large"]];
  const FONTS = [["system", "System"], ["rounded", "Rounded"], ["serif", "Serif"]];
  const FOLD_ROWS = ["inbound", "summary", "reminder", "echo"];

  function mk(tag, cls, text) { const e = document.createElement(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; }
  function btn(cls, text) { const b = mk("button", cls, text); b.type = "button"; return b; }
  function group(name, label, cls) { const g = mk("span", cls); g.setAttribute("role", "group"); g.setAttribute("aria-label", label); g.dataset.pref = name; return g; }
  function row(label, control, note) {
    const r = mk("div", "prow"), l = mk("div", "pl", label);
    if (note) { const s = mk("small", null, note); s.className = "pnote"; l.appendChild(s); }
    r.append(l, control);
    return r;
  }
  function choice(g, value, text) { const b = btn(null, text); b.dataset.value = value; b.setAttribute("aria-pressed", "false"); g.appendChild(b); return b; }
  function seg(name, label, options) { const g = group(name, label, "seg p"); options.forEach(o => choice(g, o[0], o[1])); return g; }

  let panel = null, previewNote = null, accentNote = null, backdropNote = null, fontNote = null, imageRow = null, imageNote = null;

  // foldExpand is the stored list of kinds that start open, with "all" written out in full.
  function foldExpand() {
    let v = null;
    try { v = JSON.parse(localStorage.getItem(FOLD_KEY)); } catch (e) { v = null; }
    const a = v && Array.isArray(v.expand) ? v.expand : [];
    return a.includes("all") ? FOLD_KINDS.concat(a.filter(k => k !== "all" && !FOLD_KINDS.includes(k))) : a;
  }
  function foldToggle(kind) {
    const a = foldExpand(), i = a.indexOf(kind);
    if (i >= 0) a.splice(i, 1); else a.push(kind);
    try { localStorage.setItem(FOLD_KEY, JSON.stringify({expand: a})); } catch (e) { /* storage is blocked: the chip stays as it was */ }
    sync();
    publish("fold");
  }

  function sync() {
    if (!panel) return;
    const p = opPrefs.get();
    panel.querySelectorAll("[data-pref]").forEach(g => {
      g.querySelectorAll("[data-value]").forEach(b => b.setAttribute("aria-pressed", String(b.dataset.value === p[g.dataset.pref])));
    });
    const open = foldStart();
    panel.querySelectorAll("[data-fold]").forEach(c => c.setAttribute("aria-pressed", String(open.has(c.dataset.fold))));
    fontNote.hidden = p.style !== "terminal";
    const custom = FONTS.every(f => f[0] !== p.font);
    previewNote.textContent = custom ? "Chat text uses " + p.font : "";
    previewNote.hidden = !custom;
    // High contrast keeps its own yellow accent; the saved accent stays in storage and returns with another theme.
    const locked = p.theme === "contrast", accents = panel.querySelector('[data-pref="accent"]');
    accents.setAttribute("aria-disabled", String(locked));
    accents.querySelectorAll("button").forEach(b => { b.disabled = locked; b.setAttribute("aria-disabled", String(locked)); });
    accentNote.hidden = !locked;
    ["backdrop", "glass"].forEach(name => {
      const g = panel.querySelector('[data-pref="' + name + '"]');
      g.setAttribute("aria-disabled", String(locked));
      g.querySelectorAll("button").forEach(b => { b.disabled = locked; b.setAttribute("aria-disabled", String(locked)); });
    });
    panel.querySelectorAll("[data-pref-range]").forEach(input => {
      input.value = p[input.dataset.prefRange];
      input.disabled = locked || p.glass === "off";
      input.setAttribute("aria-disabled", String(input.disabled));
    });
    const blur = panel.querySelector('[data-pref-range="blur"]');
    const blurLabel = p.backdrop === "none" ? "Blur (no backdrop to blur)" : "Blur";
    blur.setAttribute("aria-label", blurLabel);
    blur.closest(".prow").querySelector(".pl").textContent = blurLabel;
    backdropNote.hidden = !locked;
    imageRow.hidden = p.backdrop !== "custom";
    imageRow.querySelectorAll("input, button").forEach(control => { control.disabled = locked; });
    imageNote.setAttribute("aria-disabled", String(locked));
  }

  function reset() {
    opPrefs.reset();
    try { localStorage.removeItem(FOLD_KEY); } catch (e) { /* nothing stored */ }
    sync();
    publish("fold");
  }

  function build() {
    const body = mk("div", "sbody");
    if (panelIsSheet()) {
      body.appendChild(mk("h3", null, "Keys"));
      const k = btn("prow rowbtn", null); k.id = "stepKeysRow";
      const l = mk("span", "pl", "Step keys"); l.appendChild(mk("small", "pnote", "Previous, next, up to the list"));
      const go = mk("span", "go", "›"); go.setAttribute("aria-hidden", "true");
      k.append(l, go);
      k.addEventListener("click", () => { panelCloseAll(); keysPanel(); });
      body.appendChild(k);
    }
    body.appendChild(mk("h3", null, "Appearance"));
    const themes = group("theme", "Theme", "theme-tiles");
    THEMES.forEach(t => {
      const b = choice(themes, t[0], null); b.classList.add("ttile");
      const sw = mk("span", "sw2"); sw.style.background = t[2].length > 1 ? "linear-gradient(100deg," + t[2][0] + " 50%," + t[2][1] + " 50%)" : t[2][0];
      b.append(sw, mk("span", null, t[1]));
    });
    body.appendChild(themes);
    const styles = group("style", "Style", "theme-tiles");
    [["chat", "Chat", "Aa"], ["terminal", "Terminal", ">_"]].forEach(s => {
      const b = choice(styles, s[0], null); b.classList.add("ttile");
      b.append(mk("span", "sw2 sty-" + s[0], s[2]), mk("span", null, s[1]));
    });
    body.appendChild(styles);
    const acc = group("accent", "Accent", "swatches");
    Object.keys(ACCENTS).forEach(n => {
      const b = choice(acc, n, null); b.classList.add("sw"); b.style.setProperty("--c", ACCENTS[n]); b.setAttribute("aria-label", "Accent " + n); b.title = n;
    });
    const accentRow = row("Accent", acc, "Brand, buttons, links, focus");
    accentNote = mk("small", "pnote", "Contrast keeps its yellow accent");
    accentNote.dataset.note = "accent";
    accentNote.hidden = true;
    accentRow.firstChild.appendChild(accentNote);
    body.appendChild(accentRow);
    const backdrops = group("backdrop", "Backdrop", "theme-tiles");
    [["none", "None"], ["matrix", "Matrix"], ["holiday", "Holiday"], ["custom", "Image"]].forEach(v => {
      const b = choice(backdrops, v[0], null); b.classList.add("ttile");
      const sw = mk("span", "sw2 bd-" + v[0]); sw.dataset.preview = "";
      b.append(sw, mk("span", null, v[1]));
    });
    const backdropRow = row("Backdrop", backdrops);
    backdropNote = mk("small", "pnote", "High contrast keeps panes opaque and hides the backdrop");
    backdropNote.dataset.note = "backdrop";
    backdropRow.firstChild.appendChild(backdropNote);
    body.appendChild(backdropRow);
    const imageControls = mk("div");
    const file = mk("input");
    file.type = "file";
    file.accept = "image/png,image/jpeg,image/webp,image/gif";
    file.dataset.backdropFile = "";
    file.setAttribute("aria-label", "Backdrop image");
    const clear = btn(null, "Remove image");
    clear.dataset.backdropClear = "";
    imageNote = mk("small", "pnote");
    imageNote.dataset.note = "backdrop-image";
    imageNote.setAttribute("role", "status");
    imageNote.hidden = true;
    function note(message) { imageNote.textContent = message; imageNote.hidden = !message; }
    file.addEventListener("change", async () => {
      const selected = file.files[0];
      if (!selected) return;
      try {
        const result = await window.opBackdrop.setImage(selected);
        note(result.saved ? "" : "Image is shown, but was not saved in this browser");
      } catch (e) { note(e.message); }
      file.value = "";
    });
    clear.addEventListener("click", async () => {
      try { await window.opBackdrop.clearImage(); note(""); }
      catch (e) { note("Could not remove the saved image"); }
    });
    imageControls.append(file, clear, imageNote);
    imageRow = row("Image", imageControls);
    body.appendChild(imageRow);
    body.appendChild(row("Glass", seg("glass", "Glass", [["on", "On"], ["off", "Off"]])));
    ["tint", "blur"].forEach(name => {
      const input = mk("input");
      input.type = "range";
      input.dataset.prefRange = name;
      input.min = opPrefs.RANGES[name].min;
      input.max = opPrefs.RANGES[name].max;
      input.step = name === "tint" ? "0.01" : "1";
      const label = name === "tint" ? "Tint" : "Blur";
      input.setAttribute("aria-label", label);
      input.addEventListener("input", () => opPrefs.set(name, Number(input.value)));
      body.appendChild(row(label, input));
    });

    body.appendChild(mk("h3", null, "Reading"));
    const sizes = seg("size", "Text size", SIZES.map(s => [s[0], "A"]));
    sizes.classList.add("sizes");
    sizes.querySelectorAll("button").forEach((b, i) => b.setAttribute("aria-label", SIZES[i][1]));
    body.appendChild(row("Text size", sizes));
    const fonts = seg("font", "Font", FONTS);
    const fontRow = row("Font", fonts, "Chat text; code keeps the mono face");
    fontNote = mk("small", "pnote", "Terminal style uses the mono face");
    fontNote.dataset.note = "font";
    fontNote.hidden = true;
    fontRow.firstChild.appendChild(fontNote);
    body.appendChild(fontRow);
    const pv = mk("div", "preview");
    pv.append("The worker found two stale rows in ", mk("code", null, "docs/LAB.md"), " and fixed them.");
    previewNote = mk("small", "pnote");
    pv.appendChild(previewNote);
    body.appendChild(pv);
    body.appendChild(row("Width", seg("width", "Reading width", [["narrow", "Narrow"], ["full", "Full"]]), "Narrow keeps a reply short"));

    body.appendChild(mk("h3", null, "Layout"));
    body.appendChild(row("Density", seg("density", "Density", [["comfortable", "Comfortable"], ["compact", "Compact"]])));
    body.appendChild(row("Motion", seg("motion", "Motion", [["system", "Follow system"], ["reduce", "Reduce"]]), "Reduce stops the pulse, the spin and the zoom"));

    body.appendChild(mk("h3", null, "Rows that start open"));
    const chips = mk("div", "chips");
    FOLD_ROWS.forEach(k => { const c = btn("chipbtn", k); c.dataset.fold = k; c.setAttribute("aria-pressed", "false"); chips.appendChild(c); });
    body.appendChild(chips);

    body.addEventListener("click", ev => {
      const c = ev.target.closest("[data-value]");
      if (c && c.parentElement.dataset.pref) { opPrefs.set(c.parentElement.dataset.pref, c.dataset.value); return; }
      const f = ev.target.closest("[data-fold]");
      if (f) foldToggle(f.dataset.fold);
    });

    const foot = mk("div", "pfrow");
    const r = btn("linkbtn", "Reset to defaults"); r.id = "prefsReset";
    r.addEventListener("click", reset);
    foot.append(r, mk("span", "sp"));
    if (!panelIsSheet()) foot.appendChild(mk("span", "pnote", "Saved in this browser only"));
    return {body, foot};
  }

  function open() {
    const {body, foot} = build();
    const h = panelOpen({id: "settingsPanel", title: "Settings", body, footer: foot, opener: gear});
    panel = h.el;
    sync();
  }

  gear.setAttribute("aria-controls", "settingsPanel");
  gear.setAttribute("aria-expanded", "false");
  gear.addEventListener("click", () => {
    if (panel && panel.isConnected && panel.dataset.state !== "closing") { panelCloseAll(); panel = null; return; }
    open();
  });
  document.addEventListener("op-prefs", sync);
})();
