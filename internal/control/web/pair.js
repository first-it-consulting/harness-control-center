// The pairing page: a code, a name, and the device token that follows.
// The token lives in this origin's localStorage and rides in the
// session header; nothing here is a cookie.

const form = document.getElementById("pair-form");
const codeInput = document.getElementById("pair-code");
const nameInput = document.getElementById("pair-name");
const msg = document.getElementById("pair-msg");
const go = document.getElementById("pair-go");

form.addEventListener("submit", async (ev) => {
  ev.preventDefault();
  go.disabled = true;
  msg.textContent = "Pairing...";
  try {
    const resp = await fetch("/api/pair", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        code: codeInput.value.trim().toUpperCase(),
        name: nameInput.value.trim(),
      }),
    });
    const data = await resp.json().catch(() => ({}));
    if (!resp.ok) {
      msg.textContent = data.error || "pairing failed; ask for a new code";
      go.disabled = false;
      return;
    }
    localStorage.setItem("hcc-device-token", data.token);
    msg.textContent = "Paired. Opening...";
    location.assign("/");
  } catch {
    msg.textContent = "could not reach the Control Center";
    go.disabled = false;
  }
});
codeInput.focus();
