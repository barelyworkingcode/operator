"use strict";
(() => {
  const go = document.getElementById("go"), lead = document.getElementById("lead"), msg = document.getElementById("msg");
  const say = (t, cls) => { msg.textContent = t; msg.className = cls || ""; };
  const enc = b => btoa(String.fromCharCode(...new Uint8Array(b))).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
  const dec = s => Uint8Array.from(atob(s.replace(/-/g, "+").replace(/_/g, "/")), c => c.charCodeAt(0));
  const post = async (path, body) => {
    const r = await fetch(location.pathname + path, {method: "POST", body: body && JSON.stringify(body)});
    const j = await r.json();
    if (!r.ok) throw new Error(j.error || "the node refused (" + r.status + ")");
    return j;
  };
  if (!window.isSecureContext || !window.PublicKeyCredential) {
    go.hidden = true;
    lead.textContent = "A passkey needs https, or http://localhost. Open the link at the address op gave you.";
    return;
  }
  go.onclick = async () => {
    go.disabled = true;
    say("Waiting for your device...");
    try {
      const o = await post("/options");
      const c = await navigator.credentials.create({publicKey: {
        challenge: dec(o.challenge), rp: {id: o.rpId, name: "operator"},
        user: {id: dec(o.user.id), name: o.user.name, displayName: o.user.displayName},
        pubKeyCredParams: o.algs.map(alg => ({type: "public-key", alg})),
        authenticatorSelection: {residentKey: "preferred", userVerification: "preferred"},
        attestation: "none",
      }});
      const r = c.response;
      await post("/finish", {
        id: c.id, clientDataJSON: enc(r.clientDataJSON), authenticatorData: enc(r.getAuthenticatorData()),
        publicKey: enc(r.getPublicKey()), algorithm: r.getPublicKeyAlgorithm(),
      });
      go.hidden = true;
      say("Done. This device can now sign in at " + location.origin + ". You can close this tab.", "ok");
    } catch (e) {
      say("Failed: " + e.message + ". Run op owner passkey again.", "bad");
    }
  };
  go.dataset.ready = "1";
})();
