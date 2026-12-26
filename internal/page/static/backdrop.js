(function () {
  "use strict";
  const prefs = window.opPrefs;
  if (!prefs) return;
  const root = document.documentElement;
  const motion = window.matchMedia("(prefers-reduced-motion: reduce)");
  const scheme = window.matchMedia("(prefers-color-scheme: dark)");
  let image = null, element = null;
  const probe = document.createElement("canvas");
  probe.width = probe.height = 1;
  const swatch = probe.getContext("2d", {willReadFrequently: true});

  // accent is the page's accent as #rrggbb, whatever form the theme wrote it in.
  function accent() {
    if (!swatch) return "#000000";
    const hex = n => Number(n).toString(16).padStart(2, "0");
    swatch.fillStyle = "#000000";
    swatch.fillStyle = getComputedStyle(root).getPropertyValue("--accent").trim();
    const v = swatch.fillStyle, rgb = /^rgba?\((\d+),\s*(\d+),\s*(\d+)/.exec(v);
    if (rgb) return "#" + rgb.slice(1, 4).map(hex).join("");
    if (/^#[0-9a-f]{6}$/.test(v)) return v;
    // a colour the canvas keeps in its own space (oklch, color(display-p3 ...)): read the pixel it paints
    swatch.clearRect(0, 0, 1, 1);
    swatch.fillRect(0, 0, 1, 1);
    const d = swatch.getImageData(0, 0, 1, 1).data;
    return "#" + [d[0], d[1], d[2]].map(hex).join("");
  }

  function post() {
    if (!element || element.dataset.kind !== "pack" || !element.contentWindow) return;
    element.contentWindow.postMessage({op: "theme", dark: root.hasAttribute("data-dark"), accent: accent(), state: element.dataset.state}, "*");
  }

  function sync() {
    const p = prefs.get();
    const pack = window.opThemes ? window.opThemes.current() : null;
    const source = pack && pack.backdrop ? pack.backdrop : "";
    const kind = p.backdrop === "pack" ? (source ? "pack" : "none") : p.backdrop;
    if (element && (element.dataset.kind !== kind || (kind === "custom" && !image) || (kind === "pack" && element.getAttribute("src") !== source))) {
      element.remove();
      element = null;
    }
    if (kind === "pack") root.setAttribute("data-pack-backdrop", ""); else root.removeAttribute("data-pack-backdrop");
    if (kind === "none" || (kind === "custom" && !image)) return;
    if (!element) {
      element = document.createElement(kind === "pack" ? "iframe" : "div");
      element.id = "backdrop";
      element.dataset.kind = kind;
      element.setAttribute("aria-hidden", "true");
      if (kind === "pack") {
        element.setAttribute("sandbox", "allow-scripts");
        element.setAttribute("tabindex", "-1");
        element.addEventListener("load", post);
        element.setAttribute("src", source);
      }
      document.body.insertBefore(element, document.body.firstChild);
    }
    if (kind === "custom") element.style.backgroundImage = 'url("' + image + '")';
    const state = p.theme === "contrast" ? "off" : document.hidden || prefs.reduceMotion() ? "paused" : "running";
    element.dataset.state = state;
    element.hidden = state === "off";
    post();
  }

  window.addEventListener("message", ev => {
    if (element && element.dataset.kind === "pack" && ev.source === element.contentWindow && ev.data && ev.data.op === "ready") element.dataset.ready = "";
  });

  function changed() { document.dispatchEvent(new Event("op-prefs")); }

  function stored(mode, value) {
    return new Promise((resolve, reject) => {
      let request;
      try { request = window.indexedDB.open("op-page", 1); } catch (e) { reject(e); return; }
      request.onupgradeneeded = () => {
        if (!request.result.objectStoreNames.contains("backdrop")) request.result.createObjectStore("backdrop");
      };
      request.onerror = () => reject(request.error);
      request.onblocked = () => reject(new Error("Image storage is blocked"));
      request.onsuccess = () => {
        const db = request.result;
        let tx, operation;
        try {
          tx = db.transaction("backdrop", mode === "get" ? "readonly" : "readwrite");
          const store = tx.objectStore("backdrop");
          operation = mode === "get" ? store.get("image") : mode === "put" ? store.put(value, "image") : store.delete("image");
        } catch (e) { db.close(); reject(e); return; }
        tx.oncomplete = () => { db.close(); resolve(operation.result); };
        tx.onabort = tx.onerror = () => { db.close(); reject(tx.error); };
      };
    });
  }

  function decode(file) {
    return new Promise((resolve, reject) => {
      const reader = new FileReader();
      reader.onerror = () => reject(new Error("Could not read image"));
      reader.onload = () => {
        const picture = new Image();
        picture.onerror = () => reject(new Error("Could not decode image"));
        picture.onload = () => {
          try {
            const scale = Math.min(1, 1920 / Math.max(picture.naturalWidth, picture.naturalHeight));
            const output = document.createElement("canvas");
            output.width = Math.max(1, Math.round(picture.naturalWidth * scale));
            output.height = Math.max(1, Math.round(picture.naturalHeight * scale));
            output.getContext("2d").drawImage(picture, 0, 0, output.width, output.height);
            resolve(output.toDataURL("image/jpeg", 0.85));
          } catch (e) { reject(new Error("Could not decode image")); }
        };
        picture.src = reader.result;
      };
      reader.readAsDataURL(file);
    });
  }

  let revision = 0;
  window.opBackdrop = {
    async setImage(file) {
      if (!file || !["image/png", "image/jpeg", "image/webp", "image/gif"].includes(file.type)) throw new Error("Choose a PNG, JPEG, WebP or GIF image");
      if (file.size > 10 * 1024 * 1024) throw new Error("Image must be 10 MB or smaller");
      const value = await decode(file);
      revision++;
      let saved = true;
      try { await stored("put", value); } catch (e) { saved = false; }
      image = value;
      changed();
      return {saved};
    },
    async clearImage() {
      revision++;
      try { await stored("delete"); }
      finally { image = null; changed(); }
    },
    hasImage() { return image !== null; }
  };
  const initialRevision = revision;
  stored("get").then(value => {
    if (revision !== initialRevision) return;
    if (typeof value === "string" && value.startsWith("data:image/jpeg")) image = value;
    changed();
  }).catch(() => {});

  document.addEventListener("op-prefs", sync);
  document.addEventListener("visibilitychange", sync);
  motion.addEventListener("change", sync);
  scheme.addEventListener("change", sync);
  sync();
})();
