#!/usr/bin/env python3
"""Take a screenshot at an exact viewport via Chrome DevTools Protocol.

Chrome's headless --window-size has a minimum width (500px), so a phone
picture has to emulate instead: set the device metrics, load the page,
capture. Standard library only.

	chrome --headless=new --remote-debugging-port=9333 about:blank &
	python3 hack/phone-shots/cdp.py 9333 390 844 http://127.0.0.1:7899/#/agents out.png ["<js before the shot>"]
"""
import base64
import json
import os
import socket
import struct
import sys
import time
import urllib.request


def ws_connect(port, path):
    s = socket.create_connection(("127.0.0.1", port), timeout=30)
    key = base64.b64encode(os.urandom(16)).decode()
    req = (f"GET {path} HTTP/1.1\r\nHost: 127.0.0.1:{port}\r\nUpgrade: websocket\r\n"
           f"Connection: Upgrade\r\nSec-WebSocket-Key: {key}\r\nSec-WebSocket-Version: 13\r\n\r\n")
    s.sendall(req.encode())
    buf = b""
    while b"\r\n\r\n" not in buf:
        buf += s.recv(4096)
    return s


def ws_send(s, obj):
    data = json.dumps(obj).encode()
    mask = os.urandom(4)
    header = b"\x81"
    n = len(data)
    if n < 126:
        header += bytes([0x80 | n])
    elif n < 65536:
        header += bytes([0x80 | 126]) + struct.pack(">H", n)
    else:
        header += bytes([0x80 | 127]) + struct.pack(">Q", n)
    s.sendall(header + mask + bytes(b ^ mask[i % 4] for i, b in enumerate(data)))


def ws_recv(s):
    def rd(n):
        b = b""
        while len(b) < n:
            c = s.recv(n - len(b))
            if not c:
                raise EOFError
            b += c
        return b

    b0, b1 = rd(2)
    n = b1 & 0x7F
    if n == 126:
        n = struct.unpack(">H", rd(2))[0]
    elif n == 127:
        n = struct.unpack(">Q", rd(8))[0]
    payload = rd(n)
    while b0 & 0x80 == 0:  # fragmented
        b0, b1 = rd(2)
        m = b1 & 0x7F
        if m == 126:
            m = struct.unpack(">H", rd(2))[0]
        payload += rd(m)
    return json.loads(payload)


def main():
    port, width, height, url, out = sys.argv[1], int(sys.argv[2]), int(sys.argv[3]), sys.argv[4], sys.argv[5]
    port = int(port)
    # Chrome wants a PUT to open a tab; a GET answers 405.
    req = urllib.request.Request(f"http://127.0.0.1:{port}/json/new?about:blank", method="PUT")
    with urllib.request.urlopen(req, timeout=10) as r:
        tab = json.load(r)
    s = ws_connect(port, tab["webSocketDebuggerUrl"].split(str(port))[1])
    mid = 0

    def cmd(method, **params):
        nonlocal mid
        mid += 1
        ws_send(s, {"id": mid, "method": method, "params": params})
        while True:
            msg = ws_recv(s)
            if msg.get("id") == mid:
                if "error" in msg:
                    raise RuntimeError(msg["error"])
                return msg.get("result", {})

    cmd("Page.enable")
    cmd("Emulation.setDeviceMetricsOverride", width=width, height=height,
        deviceScaleFactor=1, mobile=True)
    cmd("Page.navigate", url=url)
    time.sleep(3.5)  # the app polls; give the canned answers time to land
    if len(sys.argv) > 6:  # optional JS, run before the picture is taken
        cmd("Runtime.evaluate", expression=sys.argv[6])
        time.sleep(0.5)
    shot = cmd("Page.captureScreenshot", format="png")
    with open(out, "wb") as f:
        f.write(base64.b64decode(shot["data"]))
    print(out)


if __name__ == "__main__":
    main()
