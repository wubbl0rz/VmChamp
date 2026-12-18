# fake RFB 3.8 server on a unix socket: a 64x48 grey screen; ServerCutText "clip-N" every 0.5 s
import socket, struct, sys, os, threading, time
path = sys.argv[1]
try: os.unlink(path)
except FileNotFoundError: pass
s = socket.socket(socket.AF_UNIX); s.bind(path); s.listen(1)
c, _ = s.accept()
W, H = 64, 48
def rd(n):
    b = b''
    while len(b) < n:
        x = c.recv(n - len(b))
        if not x: sys.exit(0)
        b += x
    return b
lock = threading.Lock()
def send(b):
    with lock: c.sendall(b)
send(b'RFB 003.008\n'); rd(12)
send(b'\x01\x01'); rd(1); send(struct.pack('>I', 0))
rd(1)
name = b'fake'
send(struct.pack('>HHBBBBHHHBBB3xI', W, H, 32, 24, 0, 1, 255, 255, 255, 16, 8, 0, len(name)) + name)
def cut():
    n = 0
    while True:
        time.sleep(0.5); n += 1
        t = ('clip-%d' % n).encode()
        send(struct.pack('>B3xI', 3, len(t)) + t)
threading.Thread(target=cut, daemon=True).start()
while True:
    t = rd(1)[0]
    if t == 0: rd(19)
    elif t == 2:
        _, k = struct.unpack('>BH', rd(3)); rd(4 * k)
    elif t == 3:
        rd(9)
        send(struct.pack('>BxHHHHHi', 0, 1, 0, 0, W, H, 0) + b'\x80' * (W * H * 4))
    elif t == 4: rd(7)
    elif t == 5: rd(5)
    elif t == 6:
        rd(3); (l,) = struct.unpack('>I', rd(4)); rd(l)
    elif t == 255: rd(11)  # qemu extended key event
    else:
        print('unknown msg', t, file=sys.stderr); sys.exit(1)
