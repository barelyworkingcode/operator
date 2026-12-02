(function () {
  "use strict";
  const prefs = window.opPrefs;
  if (!prefs) return;
  const root = document.documentElement;
  const motion = window.matchMedia("(prefers-reduced-motion: reduce)");
  const scheme = window.matchMedia("(prefers-color-scheme: dark)");
  const glyphs = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZアイウエオカキクケコ";
  let image = null, element = null;
  let canvas = null, ctx = null, frame = null, columns = [], width = 0, height = 0, last = 0;

  function stop() {
    if (frame !== null) cancelAnimationFrame(frame);
    frame = null;
    last = 0;
  }

  function size() {
    width = window.innerWidth;
    height = window.innerHeight;
    const scale = Math.min(window.devicePixelRatio || 1, 2);
    canvas.width = Math.round(width * scale);
    canvas.height = Math.round(height * scale);
    canvas.style.width = width + "px";
    canvas.style.height = height + "px";
    ctx.setTransform(scale, 0, 0, scale, 0, 0);
    columns = Array.from({length: Math.ceil(width / 18)}, () => Math.random() * height);
  }

  function draw() {
    if (document.hidden) return;
    ctx.fillStyle = getComputedStyle(root).getPropertyValue("--bg").trim();
    ctx.fillRect(0, 0, width, height);
    ctx.font = "16px monospace";
    columns.forEach((y, i) => {
      for (let tail = 16; tail >= 0; tail--) {
        ctx.fillStyle = "rgba(40,210,100," + (1 - tail / 17) + ")";
        ctx.fillText(glyphs[Math.floor(Math.random() * glyphs.length)], i * 18, y - tail * 18);
      }
      columns[i] = y > height + 288 ? 0 : y + 18;
    });
  }

  function tick(now) {
    frame = null;
    if (document.hidden) { sync(); return; }
    if (!last || now - last >= 80) { draw(); last = now; }
    frame = requestAnimationFrame(tick);
  }

  function sync(redraw) {
    const p = prefs.get();
    const kind = p.backdrop;
    if (element && (element.dataset.kind !== kind || (kind === "custom" && !image))) {
      stop();
      element.remove();
      element = canvas = ctx = null;
    }
    if (kind === "none" || (kind === "custom" && !image)) return;
    let created = false;
    if (!element) {
      element = document.createElement(kind === "matrix" ? "canvas" : "div");
      element.id = "backdrop";
      element.dataset.kind = kind;
      element.setAttribute("aria-hidden", "true");
      document.body.insertBefore(element, document.body.firstChild);
      if (kind === "matrix") {
        canvas = element;
        ctx = canvas.getContext("2d");
        size();
      }
      created = true;
    }
    if (kind === "custom") element.style.backgroundImage = 'url("' + image + '")';
    const state = p.theme === "contrast" ? "off" : document.hidden || prefs.reduceMotion() ? "paused" : "running";
    const previous = element.dataset.state;
    element.dataset.state = state;
    element.hidden = state === "off";
    if (kind !== "matrix") return;
    if (state !== "running") {
      stop();
      if (state === "paused" && !document.hidden && (created || previous !== state || redraw)) draw();
    } else if (frame === null) {
      draw();
      frame = requestAnimationFrame(tick);
    }
  }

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

  document.addEventListener("op-prefs", () => sync(true));
  document.addEventListener("visibilitychange", () => sync());
  motion.addEventListener("change", () => sync());
  scheme.addEventListener("change", () => sync(true));
  window.addEventListener("resize", () => {
    if (!canvas) return;
    size();
    sync(true);
  });
  sync();
})();
