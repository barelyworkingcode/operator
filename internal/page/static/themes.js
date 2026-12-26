"use strict";
// ---------- theme packs: the installed list, the chosen pack's tokens and fonts ----------
// A pack is data the server has already checked (themes.go): allowlisted tokens and font files. The chosen pack is
// written as one rule on <html data-pack>; High contrast ignores it. The choice itself is the `pack` pref.
(function () {
  const prefs = window.opPrefs;
  if (!prefs) return;
  let rows = [];
  let style = null;
  const revs = Object.create(null); // id -> count of re-imports, so a replaced pack's frame and fonts load afresh
  const fonts = new Map(); // font url -> FontFace added to document.fonts

  function current() {
    const id = prefs.get().pack;
    return rows.find(r => r.id === id) || null;
  }

  function render() {
    const pack = current();
    if (!style) {
      style = document.createElement("style");
      style.id = "op-pack";
      document.head.appendChild(style);
    }
    style.textContent = pack ? ':root[data-pack="' + pack.id + '"]:not([data-theme="contrast"]){' +
      Object.keys(pack.tokens).map(k => k + ":" + pack.tokens[k] + ";").join("") + "}" : "";
    const wanted = new Set(pack ? pack.fonts.map(f => f.url) : []);
    fonts.forEach((face, url) => {
      if (!wanted.has(url)) { document.fonts.delete(face); fonts.delete(url); }
    });
    (pack ? pack.fonts : []).forEach(f => {
      if (fonts.has(f.url)) return;
      const face = new FontFace(f.family, "url(" + f.url + ")");
      fonts.set(f.url, face);
      document.fonts.add(face);
      face.load().catch(() => {});
    });
  }

  async function fetchList() {
    try {
      const res = await fetch("/themes/");
      if (res.ok) {
        rows = ((await res.json()).themes || []).map(r => {
          const bust = u => revs[r.id] ? u + "?v=" + revs[r.id] : u;
          return Object.assign({}, r, {
          backdrop: r.backdrop ? bust(r.backdrop) : undefined,
          fonts: r.fonts.map(f => ({family: f.family, url: bust(f.url)}))
          });
        });
      }
    } catch (e) { /* offline: the built-in look stays */ }
    render();
    document.dispatchEvent(new Event("op-prefs"));
  }

  async function failure(res) {
    let text = "theme pack request failed (" + res.status + ")";
    try { text = (await res.json()).error || text; } catch (e) { /* not JSON */ }
    return new Error(text);
  }

  window.opThemes = {
    list() { return rows; },
    current,
    async install(file) {
      const res = await fetch("/themes/", {method: "POST", body: file});
      if (!res.ok) throw await failure(res);
      const row = (await res.json()).theme;
      if (rows.some(r => r.id === row.id)) revs[row.id] = (revs[row.id] || 0) + 1;
      await fetchList();
      return row;
    },
    async remove(id) {
      const res = await fetch("/themes/" + encodeURIComponent(id), {method: "DELETE"});
      if (!res.ok) throw await failure(res);
      if (prefs.get().pack === id) prefs.set("pack", "");
      await fetchList();
    }
  };

  document.addEventListener("op-prefs", render);
  fetchList();
})();
