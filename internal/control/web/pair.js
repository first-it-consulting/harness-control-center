// The pairing page: a code, a name, and the device token that follows.
// The token lives in this origin's localStorage and rides in the
// session header; nothing here is a cookie.

const form = document.getElementById("pair-form");
const codeInput = document.getElementById("pair-code");
const nameInput = document.getElementById("pair-name");
const msg = document.getElementById("pair-msg");
const go = document.getElementById("pair-go");

// The QR's URL carries the code (?code=XXXX); a phone that scanned it
// should not have to type what it already holds. The code is eight
// characters of the pairing alphabet (no O, 0, I or 1 - the same set
// the server draws from); anything else stays out of the field, and
// the person types the code as before.
const PAIR_CODE = /^[ABCDEFGHJKLMNPQRSTUVWXYZ23456789]{8}$/;
const fromQR = (new URLSearchParams(location.search)).get("code") || "";
if (PAIR_CODE.test(fromQR)) {
  codeInput.value = fromQR;
  // The code is filled: the next thing a person types is the name.
  nameInput.focus();
} else {
  codeInput.focus();
}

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
