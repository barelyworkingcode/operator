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
	r := n.Op(t, "service", "add", iface, "--in", in, "--out", out, "--concurrency", "4", "--cmd", "/bin/sh", "--arg", "-c", "--arg", script)
	if r.Exit != 0 {
		t.Fatalf("service add %s: exit %d: %s%s", iface, r.Exit, r.Stdout, r.Stderr)
	}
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
	if r := op1.Op(t, "service", "test", "stt/1", wav); r.Exit != 0 || !strings.Contains(r.Stdout, "heard-by-fake") {
		t.Fatalf("service test: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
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
		tab, pane := openPaneWith(t, v, op1, name, func(t *testing.T) *page.Tab {
			tab := v.Open(t)
			tab.InitScript(t, micScript)
			return tab
		})
		mic := pane + " form.compose .micbtn"
		ta := pane + ` textarea[name="message"]`
		tab.WaitSel(t, mic)
		tab.Tap(t, mic)
		tab.Wait(t, `(s) => { const b=document.querySelector(s); return b && b.dataset.state==="recording" && Number(b.dataset.frames)>0 }`, mic)
		tab.Tap(t, mic)
		tab.Wait(t, `(s) => document.querySelector(s).value.includes("heard-by-fake")`, ta)
		tab.Wait(t, `(s) => document.querySelector(s).dataset.state==="idle"`, mic)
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
	if r := op1.Op(t, "wait", name, "--timeout", "30s"); r.Exit != 0 {
		t.Fatalf("wait: exit %d: %s%s", r.Exit, r.Stdout, r.Stderr)
	}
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
		tab, pane := openPaneWith(t, v, op1, name, func(t *testing.T) *page.Tab {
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
