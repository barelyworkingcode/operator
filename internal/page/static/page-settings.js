"use strict";
// ---------- settings: the gear and the panel it opens ----------
// A drill-down drawer: home (preview, Mode, grouped rows) and one page per group. Display choices go through window.opPrefs (prefs.js). Only the start-open rows write storage here, in op-page-fold.
(function () {
  const gear = document.getElementById("gearBtn");
  if (!gear) return;
  if (!window.opPrefs || typeof panelOpen !== "function") { gear.remove(); return; }

  const ACCENTS = {teal: "#2d5f73", blue: "#2f5fc0", violet: "#5f44b8", green: "#23784c", amber: "#9a5b00", rose: "#b0205a"};
  const THEMES = [["system", "System"], ["light", "Light"], ["dark", "Dark"], ["contrast", "High contrast"]];
  const PAGES = [["home"], ["packs"], ["style"], ["surface"], ["reading"], ["fold"]];
  const PAGE_TITLES = {home: "Settings", packs: "Theme Pack", style: "Style & Accent", surface: "Surface & Glass", reading: "Reading & Layout", fold: "Auto-expand Rows"};
  const SIZES = [["small", "Small", "S"], ["default", "Default", "M"], ["large", "Large", "L"], ["xlarge", "Extra large", "XL"]];
  const FONTS = [["system", "System"], ["rounded", "Rounded"], ["serif", "Serif"]];
  const FOLD_ROWS = [
    ["inbound", "Inbound messages", "Messages from the chief, other sessions or a monitor"],
    ["summary", "Turn summaries", "The summary that continues a long conversation"],
    ["reminder", "Reminders", "System reminders added to a turn"],
    ["echo", "Command echoes", "Shell commands and their output echoed into the chat"]];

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

  let panel = null, previewCard = null, previewNote = null, accentNote = null, backdropNote = null, fontNote = null, imageRow = null, imageNote = null;
  let packGroup = null, packRemove = null, packNote = null, packBackdropNote = null, packAccentNote = null;

  // syncPacks rebuilds the Theme Pack cards when the installed list changes.
  function syncPacks() {
    const rows = opThemes.list(), key = JSON.stringify(rows.map(r => [r.id, r.name, r.description, r.backdrop, r.base, r.tokens["--bg"]]));
    if (packGroup.dataset.key === key && packGroup.firstChild) return;
    packGroup.dataset.key = key;
    packGroup.replaceChildren();
    [{id: "", name: "None", description: "The built-in look", tag: "Default"}].concat(rows).forEach(r => {
      const b = choice(packGroup, r.id, null);
      b.classList.add("pcard");
      const thumb = mk("span", "pthumb");
      thumb.dataset.packThumb = "";
      thumb.style.background = r.id === "" ? "var(--sunk)" : (r.tokens["--bg"] || (r.base === "light" ? "#eef0f2" : "#0f1316"));
      if (r.backdrop) thumb.dataset.src = r.backdrop;
      const name = mk("span", "pname", r.name), desc = mk("small", "pnote", r.description || (r.backdrop ? "Colours with its own backdrop" : "Colours and fonts"));
      const tag = mk("span", "ptag", r.tag || (r.backdrop ? "Backdrop" : "Palette"));
      name.dataset.packName = ""; desc.dataset.packDesc = ""; tag.dataset.packTag = "";
      b.append(thumb, name, desc, tag);
    });
    syncThumbs();
  }

  // syncThumbs frames each backdrop pack's own backdrop.html, paused, while the Theme Pack page is shown and nowhere else.
  function syncThumbs() {
    packGroup.querySelectorAll("[data-pack-thumb]").forEach(t => {
      const shown = panel && panel.dataset.page === "packs" && t.dataset.src;
      if (!shown) { t.replaceChildren(); return; }
      if (t.firstChild) return;
      const f = document.createElement("iframe"), row = opThemes.list().find(r => r.backdrop === t.dataset.src);
      f.setAttribute("sandbox", "allow-scripts");
      f.setAttribute("tabindex", "-1");
      f.setAttribute("aria-hidden", "true");
      f.addEventListener("load", () => {
        const a = row && row.tokens["--accent"];
        f.contentWindow.postMessage({op: "theme", dark: !row || row.base === "dark", accent: /^#[0-9a-f]{6}$/i.test(a || "") ? a : ACCENTS.teal, state: "paused"}, "*");
      });
      f.src = t.dataset.src;
      t.appendChild(f);
    });
  }
  window.addEventListener("message", ev => {
    if (!packGroup || !ev.data || ev.data.op !== "ready") return;
    const f = Array.from(packGroup.querySelectorAll("[data-pack-thumb] iframe")).find(x => x.contentWindow === ev.source);
    if (f) f.dataset.ready = "";
  });

  // foldExpand is the stored list of kinds that start open, with "all" written out in full.
  function foldExpand() {
    const v = lsGet(FOLD_KEY), a = v && Array.isArray(v.expand) ? v.expand : [];
    return a.includes("all") ? FOLD_KINDS.concat(a.filter(k => k !== "all" && !FOLD_KINDS.includes(k))) : a;
  }
  function foldToggle(kind) {
    const a = foldExpand(), i = a.indexOf(kind);
    if (i >= 0) a.splice(i, 1); else a.push(kind);
    lsSet(FOLD_KEY, {expand: a});
    sync();
    publish("fold");
  }

  function sync() {
    if (!panel) return;
    const p = opPrefs.get(), chosen = opThemes.current(), hasPack = !!(chosen && chosen.backdrop);
    syncPacks();
    // Backdrop "pack" means the chosen pack's backdrop; without one it reads as None.
    const eff = p.backdrop === "pack" && !hasPack ? "none" : p.backdrop;
    const backdrops = panel.querySelector('[data-pref="backdrop"]');
    let packBtn = backdrops.querySelector('[data-value="pack"]');
    if (hasPack && !packBtn) {
      packBtn = choice(backdrops, "pack", null); packBtn.classList.add("ttile");
      packBtn.append(mk("span", "sw2 bd-pack"), mk("span", "pn"));
      backdrops.prepend(packBtn);
    }
    if (!hasPack && packBtn) packBtn.remove();
    if (hasPack) packBtn.querySelector(".pn").textContent = "Pack (" + chosen.name + ")";
    panel.querySelectorAll("[data-pref]").forEach(g => {
      const now = g.dataset.pref === "backdrop" ? eff : p[g.dataset.pref];
      g.querySelectorAll("[data-value]").forEach(b => b.setAttribute("aria-pressed", String(b.dataset.value === now)));
    });
    const open = foldStart();
    panel.querySelectorAll("[data-fold]").forEach(c => c.setAttribute("aria-pressed", String(open.has(c.dataset.fold))));
    const cap = s => s.charAt(0).toUpperCase() + s.slice(1);
    const openRows = FOLD_ROWS.filter(r => open.has(r[0])).length;
    const sizeName = (SIZES.find(s => s[0] === p.size) || SIZES[1])[1], fontName = (FONTS.find(f => f[0] === p.font) || [0, p.font])[1];
    const kind = eff === "pack" ? "Pack" : eff === "custom" ? "Image" : "No backdrop";
    const values = {packs: chosen ? chosen.name : "None", style: cap(p.style) + " · " + cap(p.accent),
      surface: "Glass " + p.glass + " · " + kind, reading: sizeName + " · " + fontName, fold: openRows + " of " + FOLD_ROWS.length + " open"};
    panel.querySelectorAll("[data-nav-value]").forEach(v => {
      const id = v.closest("[data-nav]").dataset.nav;
      Array.from(v.childNodes).filter(n => n.nodeType === 3).forEach(n => n.remove());
      v.append(values[id]);
    });
    fontNote.hidden = p.style !== "terminal";
    const custom = FONTS.every(f => f[0] !== p.font);
    previewNote.textContent = custom ? "Chat text uses " + p.font : "";
    previewNote.hidden = !custom;
    // High contrast keeps its own yellow accent; the saved accent stays in storage and returns with another theme.
    const locked = p.theme === "contrast", accents = panel.querySelector('[data-pref="accent"]');
    accents.setAttribute("aria-disabled", String(locked));
    accents.querySelectorAll("button").forEach(b => { b.disabled = locked; b.setAttribute("aria-disabled", String(locked)); });
    accentNote.hidden = !locked;
    packRemove.hidden = !chosen;
    if (chosen) packRemove.textContent = "Remove " + chosen.name;
    const packAccent = !!(chosen && chosen.tokens["--accent"]) && !locked;
    packAccentNote.textContent = chosen ? chosen.name + " sets the accent" : "";
    packAccentNote.hidden = !packAccent;
    const packDraws = eff === "pack" && !locked;
    [["backdrop", locked], ["glass", locked]].forEach(([name, off]) => {
      const g = panel.querySelector('[data-pref="' + name + '"]');
      g.setAttribute("aria-disabled", String(off));
      g.querySelectorAll("button").forEach(b => { b.disabled = off; b.setAttribute("aria-disabled", String(off)); });
    });
    packBackdropNote.hidden = !packDraws;
    panel.querySelectorAll("[data-pref-range]").forEach(input => {
      const name = input.dataset.prefRange, r = opPrefs.RANGES[name];
      input.value = p[name];
      input.disabled = locked || p.glass === "off" || (name === "blur" && eff === "none");
      input.setAttribute("aria-disabled", String(input.disabled));
      input.closest(".prow").hidden = p.glass === "off";
      panel.querySelector('[data-range-value="' + name + '"]').textContent = Math.round((p[name] - r.min) / (r.max - r.min) * 100) + "%";
    });
    const blur = panel.querySelector('[data-pref-range="blur"]');
    const blurLabel = eff === "none" ? "Blur (no backdrop to blur)" : "Blur";
    blur.setAttribute("aria-label", blurLabel);
    blur.closest(".prow").querySelector(".pl").textContent = blurLabel;
    backdropNote.hidden = !locked;
    imageRow.hidden = eff !== "custom";
    imageRow.querySelectorAll("input, button").forEach(control => { control.disabled = locked; });
    imageNote.setAttribute("aria-disabled", String(locked));
  }

  function reset() {
    opPrefs.reset();
    lsSet(FOLD_KEY, null);
    sync();
    publish("fold");
  }

  function build() {
    const body = mk("div", "sbody");
    const pages = {};
    PAGES.forEach(([id]) => { const d = mk("div", "spage"); d.dataset.pageId = id; d.hidden = id !== "home"; pages[id] = d; });
    previewCard = mk("div", "pvcard");
    previewCard.dataset.previewCard = "";
    const pane = mk("div", "pvpane"), pv = mk("div", "preview");
    pv.append("The worker found two stale rows in ", mk("code", null, "docs/LAB.md"), " and fixed them.");
    previewNote = mk("small", "pnote");
    pane.append(pv, previewNote);
    const pvbar = mk("div", "pvbar");
    pvbar.append(mk("span", "pvdot"), mk("span", "pvlab", "Accent"));
    previewCard.append(pane, pvbar);
    body.append(previewCard);
    PAGES.forEach(([id]) => body.appendChild(pages[id]));

    const home = pages.home;
    home.appendChild(mk("h3", null, "Mode"));
    const modes = seg("theme", "Theme", THEMES);
    modes.classList.add("mode");
    home.appendChild(modes);
    function nav(into, id) {
      const b = btn("prow rowbtn", null); b.dataset.nav = id;
      const l = mk("span", "pl", PAGE_TITLES[id]);
      const v = mk("small", "pnote"); v.dataset.navValue = "";
      if (id === "style") v.prepend(mk("span", "navdot"));
      l.appendChild(v);
      const go = mk("span", "go", "›"); go.setAttribute("aria-hidden", "true");
      b.append(l, go);
      into.appendChild(b);
    }
    home.appendChild(mk("h3", null, "Appearance"));
    ["packs", "style", "surface"].forEach(id => nav(home, id));
    home.appendChild(mk("h3", null, "Reading & Behavior"));
    ["reading", "fold"].forEach(id => nav(home, id));
    home.appendChild(mk("h3", null, "General"));
    function link(id, label, note, act) {
      const b = btn("prow rowbtn", null); b.id = id;
      const l = mk("span", "pl", label); if (note) l.appendChild(mk("small", "pnote", note));
      const go = mk("span", "go", "›"); go.setAttribute("aria-hidden", "true");
      b.append(l, go);
      b.addEventListener("click", () => { panelCloseAll(); act(); });
      home.appendChild(b);
    }
    if (window.opHost && window.opHost.platform === "ios" && window.webkit && webkit.messageHandlers.opHost)
      link("hostSettings", "iOS App Settings", null, () => webkit.messageHandlers.opHost.postMessage({type: "openSettings"}));
    if (panelIsSheet()) link("stepKeysRow", "Step keys", "Previous, next, up to the list", keysPanel);
    if (typeof openHelp === "function") link("helpRow", "Help", "Gestures, keys, indicators", openHelp);

    const packs = pages.packs;
    packGroup = group("pack", "Theme pack", "pgrid");
    const packControls = mk("div");
    const packFile = mk("input");
    packFile.type = "file";
    packFile.accept = ".optheme,application/zip";
    packFile.dataset.themeFile = "";
    packFile.setAttribute("aria-label", "Import theme pack");
    packFile.hidden = true;
    const packImport = btn("pimport", "+ Import .optheme pack…");
    packImport.dataset.themeImport = "";
    packImport.addEventListener("click", () => packFile.click());
    packRemove = btn(null, "Remove");
    packRemove.dataset.themeRemove = "";
    packNote = mk("small", "pnote");
    packNote.dataset.note = "theme-pack";
    packNote.setAttribute("role", "status");
    packNote.hidden = true;
    function packMessage(message) { packNote.textContent = message; packNote.hidden = !message; }
    packFile.addEventListener("change", async () => {
      const selected = packFile.files[0];
      if (!selected) return;
      try { await opThemes.install(selected); packMessage(""); }
      catch (e) { packMessage(e.message); }
      packFile.value = "";
    });
    packRemove.addEventListener("click", async () => {
      const chosen = opThemes.current();
      if (!chosen) return;
      try { await opThemes.remove(chosen.id); packMessage(""); }
      catch (e) { packMessage(e.message); }
    });
    packControls.append(packGroup, packImport, packFile, packRemove, packNote);
    packs.appendChild(row("Theme pack", packControls));

    const style = pages.style;
    const styles = group("style", "Style", "theme-tiles");
    [["chat", "Chat", "Aa", "Proportional text with role tints"], ["terminal", "Terminal", ">_", "Mono text, square corners and role gutters"]].forEach(s => {
      const b = choice(styles, s[0], null); b.classList.add("ttile", "tdesc");
      b.append(mk("span", "sw2 sty-" + s[0], s[2]), mk("span", "tn", s[1]), mk("small", "pnote", s[3]));
    });
    style.appendChild(styles);
    const acc = group("accent", "Accent", "swatches");
    Object.keys(ACCENTS).forEach(n => {
      const b = choice(acc, n, null); b.classList.add("sw"); b.style.setProperty("--c", ACCENTS[n]); b.setAttribute("aria-label", "Accent " + n); b.title = n;
    });
    const accentRow = row("Accent", acc, "Brand, buttons, links, focus");
    accentNote = mk("small", "pnote", "Contrast keeps its yellow accent");
    accentNote.dataset.note = "accent";
    accentNote.hidden = true;
    accentRow.firstChild.appendChild(accentNote);
    packAccentNote = mk("small", "pnote");
    packAccentNote.dataset.note = "pack-accent";
    packAccentNote.hidden = true;
    accentRow.firstChild.appendChild(packAccentNote);
    style.appendChild(accentRow);

    const surface = pages.surface;
    const backdrops = group("backdrop", "Backdrop", "theme-tiles");
    [["none", "None"], ["custom", "Image"]].forEach(v => {
      const b = choice(backdrops, v[0], null); b.classList.add("ttile");
      const sw = mk("span", "sw2 bd-" + v[0]); sw.dataset.preview = "";
      b.append(sw, mk("span", null, v[1]));
    });
    const backdropRow = row("Backdrop", backdrops);
    backdropNote = mk("small", "pnote", "High contrast keeps panes opaque and hides the backdrop");
    backdropNote.dataset.note = "backdrop";
    backdropRow.firstChild.appendChild(backdropNote);
    packBackdropNote = mk("small", "pnote", "The theme pack draws the backdrop");
    packBackdropNote.dataset.note = "pack-backdrop";
    packBackdropNote.hidden = true;
    backdropRow.firstChild.appendChild(packBackdropNote);
    surface.appendChild(backdropRow);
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
    surface.appendChild(imageRow);
    surface.appendChild(row("Glass", seg("glass", "Glass", [["on", "On"], ["off", "Off"]])));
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
      const wrap = mk("span", "rng"), val = mk("small", "pnote");
      val.dataset.rangeValue = name;
      wrap.append(input, val);
      surface.appendChild(row(label, wrap));
    });

    const reading = pages.reading;
    const sizes = seg("size", "Text size", SIZES.map(s => [s[0], s[2]]));
    sizes.classList.add("sizes");
    sizes.querySelectorAll("button").forEach((b, i) => b.setAttribute("aria-label", SIZES[i][1]));
    reading.appendChild(row("Text size", sizes));
    const fonts = seg("font", "Font", FONTS);
    const fontRow = row("Font", fonts, "Chat text; code keeps the mono face");
    fontNote = mk("small", "pnote", "Terminal style uses the mono face");
    fontNote.dataset.note = "font";
    fontNote.hidden = true;
    fontRow.firstChild.appendChild(fontNote);
    reading.appendChild(fontRow);
    reading.appendChild(row("Line width", seg("width", "Reading width", [["narrow", "Narrow"], ["full", "Full"]]), "Narrow keeps a reply short"));
    reading.appendChild(row("Density", seg("density", "Density", [["comfortable", "Comfortable"], ["compact", "Compact"]])));
    reading.appendChild(row("Motion", seg("motion", "Motion", [["system", "Follow system"], ["reduce", "Reduce"]]), "Reduce stops the pulse, the spin and the zoom"));

    FOLD_ROWS.forEach(([kind, label, note]) => {
      const b = btn("prow rowbtn foldrow", null); b.dataset.fold = kind; b.setAttribute("aria-pressed", "false");
      const l = mk("span", "pl", label); l.appendChild(mk("small", "pnote", note));
      b.append(l, mk("span", "tog"));
      pages.fold.appendChild(b);
    });

    body.addEventListener("click", ev => {
      const n = ev.target.closest("[data-nav]");
      if (n) { showPage(n.dataset.nav); return; }
      const c = ev.target.closest("[data-value]");
      if (c && c.parentElement.dataset.pref === "pack") {
        const chosen = opThemes.list().find(r => r.id === c.dataset.value);
        opPrefs.set("pack", c.dataset.value);
        if (chosen) opPrefs.set("theme", chosen.base);
        if (chosen && chosen.backdrop) opPrefs.set("backdrop", "pack");
        return;
      }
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

  // showPage shows one page of the drawer; the header names it and carries the way back.
  function showPage(id) {
    panel.dataset.page = id;
    panel.querySelectorAll("[data-page-id]").forEach(d => { d.hidden = d.dataset.pageId !== id; });
    previewCard.hidden = id === "fold";
    panel.querySelector(".ph h2").textContent = PAGE_TITLES[id];
    panel.querySelector('.ph [data-nav="home"]').hidden = id === "home";
    panel.querySelector(".pb").scrollTop = 0;
    syncThumbs();
  }

  function open() {
    const {body, foot} = build();
    const h = panelOpen({id: "settingsPanel", title: "Settings", body, footer: foot, opener: gear});
    panel = h.el;
    const back = btn("linkbtn back", "‹ Settings");
    back.dataset.nav = "home";
    back.addEventListener("click", () => showPage("home"));
    panel.querySelector(".ph").prepend(back);
    showPage("home");
    sync();
  }

  gear.setAttribute("aria-controls", "settingsPanel");
  gear.setAttribute("aria-expanded", "false");
  gear.addEventListener("click", () => {
    if (panel && panel.isConnected && panel.dataset.state !== "closing") { panelCloseAll(); panel = null; return; }
    open();
  });
  document.addEventListener("op-prefs", sync);
  document.addEventListener("op-host-compose", ev => { if (ev.detail === "settings") gear.click(); });
})();
