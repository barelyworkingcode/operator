"use strict";
(() => {
  const box = document.getElementById("signin"), go = document.getElementById("go");
  const lead = document.getElementById("lead"), msg = document.getElementById("msg");
  const enc = b => btoa(String.fromCharCode(...new Uint8Array(b))).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  const dec = s => Uint8Array.from(atob(s.replace(/-/g, "+").replace(/_/g, "/")), c => c.charCodeAt(0));
  const post = async (path, body) => {
    const r = await fetch(path, {method: "POST", body: body && JSON.stringify(body)});
    const j = await r.json();
    if (!r.ok) throw new Error(j.error || "the node refused (" + r.status + ")");
    return j;
  };
  box.hidden = false;
  if (!window.isSecureContext || !window.PublicKeyCredential) {
    go.hidden = true;
    lead.textContent = "A passkey needs https, or http://localhost:" + location.port + ". Open one of those, or use the key link.";
    return;
  }
  lead.textContent = "Or tap the button, then use your passkey.";
  go.onclick = async () => {
    go.disabled = true;
    msg.className = "";
    msg.textContent = "Waiting for your device...";
    try {
      const o = await post("/signin/options");
      const a = await navigator.credentials.get({publicKey: {
        challenge: dec(o.challenge), rpId: o.rpId, userVerification: "preferred",
        allowCredentials: o.allowCredentials.map(c => ({type: c.type, id: dec(c.id)})),
      }});
      await post("/signin/finish", {
        id: a.id, clientDataJSON: enc(a.response.clientDataJSON), authenticatorData: enc(a.response.authenticatorData),
        signature: enc(a.response.signature), algorithm: -7,
      });
      location.reload();
    } catch (e) {
      msg.className = "bad";
      msg.textContent = "Failed: " + e.message;
      go.disabled = false;
    }
  };
  go.dataset.ready = "1";
})();
