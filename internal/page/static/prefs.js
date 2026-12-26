/* The page's look settings. Loads first in <head>, before the stylesheet, so the saved choices are on <html> before the first paint.
   Storage holds only the non-default values. A value the page cannot use reads as its default. */
(function () {
  "use strict";
  var KEY = "op-page-prefs";
  var DEFAULTS = {theme: "system", accent: "teal", size: "default", font: "system", density: "comfortable", motion: "system", width: "narrow", style: "chat", backdrop: "pack", pack: "", glass: "on", tint: 0.62, blur: 30};
  var CHOICES = {
    theme: ["system", "light", "dark", "contrast"],
    accent: ["teal", "blue", "violet", "green", "amber", "rose"],
    size: ["small", "default", "large", "xlarge"],
    font: ["system", "rounded", "serif"],
    density: ["comfortable", "compact"],
    motion: ["system", "reduce"],
    width: ["narrow", "full"],
    style: ["chat", "terminal"],
    backdrop: ["pack", "none", "custom"],
    glass: ["on", "off"]
  };
  var RANGES = {tint: {min: 0, max: 1.8}, blur: {min: 0, max: 40}};
  var FAMILY = /^[\p{L}\p{N} ._'-]{1,64}$/u;
  var PACK = /^[a-z0-9][a-z0-9-]{0,31}$/;
  var root = document.documentElement;
  if (window.opHost && (window.opHost.platform === "macos" || window.opHost.platform === "ios")) root.setAttribute("data-host", window.opHost.platform);
  var memory = null; // the page-life copy when localStorage throws

  function valid(name, value) {
    if (Object.prototype.hasOwnProperty.call(RANGES, name)) return typeof value === "number" && Number.isFinite(value) && value >= RANGES[name].min && value <= RANGES[name].max;
    if (typeof value !== "string") return false;
    if (name === "pack") return value === "" || PACK.test(value);
    if (!Object.prototype.hasOwnProperty.call(CHOICES, name)) return false;
    if (CHOICES[name].indexOf(value) >= 0) return true;
    return name === "font" && FAMILY.test(value);
  }

  // stored returns the valid, non-default entries.
  function stored() {
    var raw = memory, out = {};
    if (raw === null) {
      try { raw = JSON.parse(localStorage.getItem(KEY) || "null"); } catch (e) { raw = null; }
    }
    if (!raw || typeof raw !== "object" || Array.isArray(raw)) return out;
    Object.keys(DEFAULTS).forEach(function (name) {
      var v = raw[name];
      if (valid(name, v) && v !== DEFAULTS[name]) out[name] = v;
    });
    return out;
  }

  function get() {
    var s = stored(), out = {};
    Object.keys(DEFAULTS).forEach(function (name) { out[name] = s[name] !== undefined ? s[name] : DEFAULTS[name]; });
    return out;
  }

  // attrValue is the value of a preference's <html> attribute; "" leaves the attribute off.
  function attrValue(name, value) {
    if (value === DEFAULTS[name]) return "";
    if (name === "font" && CHOICES.font.indexOf(value) < 0) return "custom";
    return value;
  }

  // The installed page's status bar takes the page background. These equal --bg of each palette in page.css.
  var BG = {light: "#eef0f2", dark: "#0f1316", contrast: "#000000"};
  var dark = window.matchMedia ? window.matchMedia("(prefers-color-scheme: dark)") : null;
  function syncDark(theme) {
    var isDark = theme === "dark" || (theme === "system" && !!(dark && dark.matches));
    if (isDark) root.setAttribute("data-dark", ""); else root.removeAttribute("data-dark");
    var m = document.querySelector('meta[name="theme-color"]');
    if (!m) { m = document.createElement("meta"); m.name = "theme-color"; document.head.appendChild(m); }
    m.setAttribute("content", theme === "system" ? (isDark ? BG.dark : BG.light) : (BG[theme] || BG.light));
  }

  function apply(prefs) {
    syncDark(prefs.theme);
    Object.keys(DEFAULTS).forEach(function (name) {
      if (Object.prototype.hasOwnProperty.call(RANGES, name)) {
        var prop = "--glass-" + name;
        if (prefs[name] === DEFAULTS[name]) root.style.removeProperty(prop);
        else root.style.setProperty(prop, prefs[name] + (name === "blur" ? "px" : ""));
        return;
      }
      var v = attrValue(name, prefs[name]);
      if (v) root.setAttribute("data-" + name, v); else root.removeAttribute("data-" + name);
    });
    if (attrValue("font", prefs.font) === "custom") root.style.setProperty("--read-custom", '"' + prefs.font + '", var(--sans)');
    else root.style.removeProperty("--read-custom");
  }

  function write(s) {
    try {
      if (Object.keys(s).length) localStorage.setItem(KEY, JSON.stringify(s)); else localStorage.removeItem(KEY);
      memory = null;
    } catch (e) { memory = s; /* the choice still applies for this page's life */ }
  }

  function announce() {
    document.dispatchEvent(new CustomEvent("op-prefs", {detail: {prefs: get()}}));
  }

  function set(name, value) {
    if (!valid(name, value)) return false;
    var s = stored();
    if (value === DEFAULTS[name]) delete s[name]; else s[name] = value;
    write(s);
    apply(get());
    announce();
    return true;
  }

  function reset() {
    try { localStorage.removeItem(KEY); memory = null; } catch (e) { memory = {}; }
    apply(get());
    announce();
  }

  function reduceMotion() {
    if (root.getAttribute("data-motion") === "reduce") return true;
    return !!(window.matchMedia && window.matchMedia("(prefers-reduced-motion: reduce)").matches);
  }

  if (dark && dark.addEventListener) dark.addEventListener("change", function () { syncDark(get().theme); });

  window.opPrefs = {KEY: KEY, DEFAULTS: DEFAULTS, CHOICES: CHOICES, RANGES: RANGES, get: get, set: set, reset: reset, reduceMotion: reduceMotion};
  apply(get());
})();
