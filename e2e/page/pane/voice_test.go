// feature: B27
// cli: service add, service ls, service test

package pane

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"barelyworkingcode/operator/e2e/fx"
	"barelyworkingcode/operator/e2e/page"
)

// micScript stands in for the microphone headless WebKit lacks: getUserMedia answers an oscillator stream. The page, op and the service
// are real; only the audio device is replaced.
const micScript = `
(() => {
  const md = navigator.mediaDevices || (navigator.mediaDevices = {});
  Object.defineProperty(window.MediaDevices ? MediaDevices.prototype : md, "getUserMedia", { configurable: true, writable: true, value: async () => {
    const ctx = new window.AudioContext();
    const osc = ctx.createOscillator();
    const dst = ctx.createMediaStreamDestination();
    osc.connect(dst); osc.start();
    return dst.stream;
  } });
})();`

// speakerScript stands in for the speaker: headless WebKit has no audio device and a loaded element can stall the page, so the element never loads and play() answers
// at once. It records what the page gives its audio element (never in the DOM); the first source the page sets after the tap is the service result.
const speakerScript = `
(() => {
  window.__audioSrc = [];
  const blobs = new Map(), mk = URL.createObjectURL.bind(URL);
  URL.createObjectURL = (b) => { const u = mk(b); blobs.set(u, b); return u; };
  HTMLMediaElement.prototype.play = function () { return Promise.resolve(); };
  HTMLMediaElement.prototype.pause = function () {};
  const take = (el, v, silent) => {
    v = String(v);
    window.__audioSrc.push(v);
    el.__src = v;
    if (!silent && v.startsWith("blob:")) {
      blobs.get(v).arrayBuffer().then((b) => { window.__audioHead = new TextDecoder().decode(b.slice(0, 4)) + ":" + b.byteLength; });
    }
  };
  Object.defineProperty(HTMLMediaElement.prototype, "src", {
    configurable: true,
    get() { return this.__src || ""; },
    set(v) { take(this, v); },
  });
  window.Audio = function (src) { const a = document.createElement("audio"); if (src !== undefined) take(a, src, true); return a; };
})();`

func tinyWAV() []byte {
	var b bytes.Buffer
	data := make([]byte, 3200)
	b.WriteString("RIFF")
	binary.Write(&b, binary.LittleEndian, uint32(36+len(data)))
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(1), uint32(16000), uint32(32000), uint16(2), uint16(16)} {
		binary.Write(&b, binary.LittleEndian, v)
	}
	b.WriteString("data")
	binary.Write(&b, binary.LittleEndian, uint32(len(data)))
	b.Write(data)
	return b.Bytes()
}

// offer registers the fake provider for iface running script (sh), removes it when the test ends, and confirms it is listed.
func offer(t *testing.T, n *fx.Node, iface, in, out, script string) {
	t.Helper()
	n.MustOp(t, "service", "add", iface, "--in", in, "--out", out, "--concurrency", "4", "--cmd", "/bin/sh", "--arg", "-c", "--arg", script)
	t.Cleanup(func() { n.Op(t, "service", "rm", iface) })
	if ls := n.Op(t, "service", "ls"); !strings.Contains(ls.Stdout, iface) {
		t.Fatalf("service ls does not list %s: %s", iface, ls.Stdout)
	}
}

func logLines(t *testing.T, path string) []string {
	t.Helper()
	b, _ := os.ReadFile(path)
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

// TestVoiceMic: with stt/1 offered the mic button shows; a recording sent to the service returns text that lands in the compose box.
// stt/1 is node-wide, so both views share one registration and the service must see one submit per view.
// The phone view runs in the iOS app with its rail up and dictates through the rail.
func TestVoiceMic(t *testing.T) {
	op1 := fx.Load(t).Node(0)
	dir := t.TempDir()
	log := filepath.Join(dir, "stt.log")
	offer(t, op1, "stt/1", "audio/wav", "text/plain",
		`printf '%s\n' "$(head -c4 "$OP_INPUT")" >> `+log+`; echo "heard-by-fake" > "$OP_OUTPUT"`)
	wav := filepath.Join(dir, "clip.wav")
	if err := os.WriteFile(wav, tinyWAV(), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := op1.MustOp(t, "service", "test", "stt/1", wav); !strings.Contains(r.Stdout, "heard-by-fake") {
		t.Fatalf("service test: %s%s", r.Stdout, r.Stderr)
	}
	if n := len(logLines(t, log)); n != 1 {
		t.Fatalf("service saw %d submits from service test, want 1", n)
	}
	os.Remove(log)
	name := op1.Session(t)
	op1.WaitState(t, name, "idle")
	views := len(page.AllViews())
	t.Cleanup(func() {
		got := logLines(t, log)
		if len(got) != views {
			t.Errorf("service saw %d submits, want %d (one per view): %v", len(got), views, got)
		}
		for _, l := range got {
			if l != "RIFF" {
				t.Errorf("service input starts %q, want a RIFF wav", l)
			}
		}
	})
	page.Views(t, func(t *testing.T, v *page.View) {
		// openPaneWith reloads the tab after it saves the open pane, so the init script is in place for that load.
		tab, pane := v.OpenPaneWith(t, op1, name, func(t *testing.T) *page.Tab {
			tab := v.Open(t)
			tab.InitScript(t, micScript)
			if !v.IsTablet() {
				tab.IOSHost(t)
			}
			return tab
		})
		mic := pane + " form.compose .micbtn"
		ta := pane + ` textarea[name="message"]`
		tab.WaitSel(t, mic)
		// The phone runs in the iOS app with its rail up: the box hides its mic, the rail's mic dictates by op-host-compose,
		// and each composer post tells the rail the mic's state and whether the box holds text.
		tap := func() { tab.Tap(t, mic) }
		posted := func(want string) {}
		if !v.IsTablet() {
			tab.Eval(t, `(document.documentElement.setAttribute("data-rail", ""), true)`, new(bool))
			tab.Wait(t, `p => getComputedStyle(document.querySelector(p + " form.compose > .crow")).display === "none"`, pane)
			tap = func() {
				tab.Eval(t, `(document.dispatchEvent(new CustomEvent("op-host-compose", {detail: "dictate"})), true)`, new(bool))
			}
			posted = func(want string) {
				tab.Wait(t, `w => { const m=(window.__hostPosts || []).filter(m => m.type === "composer").at(-1);
					return !!m && JSON.stringify([m.visible, m.hasText, m.micAvailable, m.micState]) === w }`, want)
			}
		}
		posted(`[true,false,true,"idle"]`)
		tap()
		tab.Wait(t, `(s) => { const b=document.querySelector(s); return b && b.dataset.state==="recording" && Number(b.dataset.frames)>0 }`, mic)
		posted(`[true,false,true,"recording"]`)
		tap()
		tab.Wait(t, `(s) => document.querySelector(s).value.includes("heard-by-fake")`, ta)
		tab.Wait(t, `(s) => document.querySelector(s).dataset.state==="idle"`, mic)
		posted(`[true,true,true,"idle"]`)
	})
}

// TestVoiceSpeaker: with tts/1 offered a reply has a speaker; tapping it asks the service for the reply's text and gives the audio element a source.
func TestVoiceSpeaker(t *testing.T) {
	op1 := fx.Load(t).Node(0)
	dir := t.TempDir()
	log := filepath.Join(dir, "tts.log")
	wav := filepath.Join(dir, "out.wav")
	if err := os.WriteFile(wav, tinyWAV(), 0o644); err != nil {
		t.Fatal(err)
	}
	offer(t, op1, "tts/1", "text/plain", "audio/wav",
		`cat "$OP_INPUT" >> `+log+`; echo >> `+log+`; cp `+wav+` "$OP_OUTPUT"`)
	name := op1.Session(t, fx.Message("standin sh printf 'speak-this-reply'"))
	op1.MustOp(t, "wait", name, "--timeout", "30s")
	views := len(page.AllViews())
	t.Cleanup(func() {
		got := logLines(t, log)
		if len(got) != views {
			t.Errorf("service was asked %d times, want %d (one per view): %v", len(got), views, got)
		}
		for _, l := range got {
			if !strings.Contains(l, "speak-this-reply") {
				t.Errorf("service was asked for %q, want the reply's text", l)
			}
		}
	})
	page.Views(t, func(t *testing.T, v *page.View) {
		// openPaneWith reloads the tab after it saves the open pane, so the init script is in place for that load.
		tab, pane := v.OpenPaneWith(t, op1, name, func(t *testing.T) *page.Tab {
			tab := v.Open(t)
			tab.InitScript(t, speakerScript)
			return tab
		})
		spk := pane + " .speakbtn"
		tab.WaitSel(t, spk)
		tab.Tap(t, spk)
		tab.Wait(t, `() => !!window.__audioHead`, "x")
		var head string
		tab.Eval(t, `window.__audioHead`, &head)
		if want := "RIFF:" + strconv.Itoa(len(tinyWAV())); head != want {
			t.Fatalf("audio element source holds %q, want the fake's wav %q", head, want)
		}
	})
}

// TestVoiceHost: under a host that offers voice, the rail's mic dictates through the host (start, live text in the box, stop, cancel)
// and a reply's speaker reads aloud through the host. The test plays the host: it dispatches the op-host-stt and op-host-tts events.
func TestVoiceHost(t *testing.T) {
	op1 := fx.Load(t).Node(0)
	name := op1.Session(t, fx.Message("speak-this-reply"))
	op1.MustOp(t, "wait", name, "--timeout", "30s")
	page.Views(t, func(t *testing.T, v *page.View) {
		if v.IsTablet() { // The host voice path is the iOS app's, which runs the phone layout.
			return
		}
		tab, pane := v.OpenPaneWith(t, op1, name, func(t *testing.T) *page.Tab {
			tab := v.Open(t)
			tab.IOSHost(t, true)
			return tab
		})
		mic, spk := pane+" form.compose .micbtn", pane+" .speakbtn"
		ta := pane + ` textarea[name="message"]`
		tab.WaitSel(t, mic)
		tab.Eval(t, `(document.documentElement.setAttribute("data-rail", ""), true)`, new(bool))
		fire := func(kind, detail string) {
			tab.Eval(t, `(document.dispatchEvent(new CustomEvent(`+page.JS(kind)+`, {detail: `+detail+`})), true)`, new(bool))
		}
		dictate := func() { fire("op-host-compose", `"dictate"`) }
		state := func(want string) {
			tab.Wait(t, `(a) => document.querySelector(a[0]).dataset.state === a[1]`, []any{mic, want})
		}
		value := func(want string) {
			tab.Wait(t, `(a) => document.querySelector(a[0]).value === a[1]`, []any{ta, want})
		}
		// commands waits until the voice commands posted so far are exactly want.
		commands := func(want string) {
			tab.Wait(t, `w => JSON.stringify((window.__hostPosts || []).filter(m => m.type === "voice").map(m => m.command)) === w`, want)
		}

		// 1: the mic is offered without a service, and dictate starts the host's dictation.
		tab.Wait(t, `() => { const m=(window.__hostPosts || []).filter(m => m.type === "composer").at(-1); return !!m && m.micAvailable === true }`, true)
		box := func(s string) {
			tab.Eval(t, `(() => { const e = document.querySelector(`+page.JS(ta)+`); e.value = `+page.JS(s)+`; e.setSelectionRange(e.value.length, e.value.length); return true })()`, new(bool))
		}
		box("Note: ")
		dictate()
		commands(`["sttStart"]`)
		state("recording")

		// 2: live text replaces its own range as it grows.
		fire("op-host-stt", `{state: "recording", text: "hello wor"}`)
		value("Note: hello wor")
		fire("op-host-stt", `{state: "recording", text: "hello world"}`)
		value("Note: hello world")

		// 3: stop asks the host to finish; its final text lands and the mic is idle.
		dictate()
		commands(`["sttStart","sttStop"]`)
		state("working")
		fire("op-host-stt", `{state: "done", text: "Hello world."}`)
		value("Note: Hello world.")
		state("idle")

		// 4: tapping while working cancels and removes the live text.
		box("Note: ")
		dictate()
		fire("op-host-stt", `{state: "recording", text: "xyz"}`)
		value("Note: xyz")
		dictate()
		state("working")
		dictate()
		commands(`["sttStart","sttStop","sttStart","sttStop","sttCancel"]`)
		value("Note: ")
		state("idle")

		// Text not ending in a space gets one before the dictation.
		box("Note:")
		dictate()
		fire("op-host-stt", `{state: "done", text: "ok"}`)
		value("Note: ok")

		// 5: the speaker reads the reply through the host until the host reports idle.
		tab.WaitSel(t, spk)
		tab.Tap(t, spk)
		tab.Wait(t, `() => (window.__hostPosts || []).some(m => m.type === "voice" && m.command === "ttsSpeak" && m.text === "echo: speak-this-reply")`, true)
		tab.Wait(t, `s => document.querySelector(s).dataset.state === "playing"`, spk)
		fire("op-host-tts", `{state: "idle"}`)
		tab.Wait(t, `s => document.querySelector(s).dataset.state === "idle"`, spk)

		// Leaving the pane while dictating cancels the host's dictation.
		dictate()
		tab.Wait(t, `() => (window.__hostPosts || []).filter(m => m.type === "voice").at(-1).command === "sttStart"`, true)
		tab.Tap(t, `#crumbs .back`)
		tab.Wait(t, `() => (window.__hostPosts || []).filter(m => m.type === "voice").at(-1).command === "sttCancel"`, true)
	})
}
