"""Raven's Rest pixel art: shaded, outlined sprites, GIF animations and the baked hall (no Pillow).

Run: python3 -I tools/art.py mod/ravens-rest/art
"""
import math, random, struct, sys, zlib
from pathlib import Path

OUT = Path(sys.argv[1])
OUT.mkdir(parents=True, exist_ok=True)

# Each material is a ramp: outline, shadow, base, light.
RAMP = {
    'skin': ['5a2e22', 'c98a64', 'f0be94', 'ffdcb8'],
    'violet': ['1e1238', '3e2a78', '5b43b0', '8a72dc'],
    'gold': ['4a2e08', 'a8741c', 'e0aa3c', 'ffe08a'],
    'silver': ['3a3a48', '9a9cb0', 'd4d6e4', 'ffffff'],
    'wood': ['2a170b', '5e3a1c', '8a5a2e', 'b8844a'],
    'darkwood': ['1a0e07', '3a2412', '583820', '7a5030'],
    'green': ['0f2412', '2c5a2a', '4a8a3c', '7cbc5a'],
    'moss': ['142014', '304a28', '4e6e3a', '74945a'],
    'leather': ['24140a', '5a3418', '84522a', 'ae7840'],
    'red': ['300c0c', '7a2020', 'b83a30', 'e8665a'],
    'cream': ['4a3a28', 'c8b490', 'eadcbc', 'fff6e0'],
    'brown': ['2a1a10', '6a4428', '946238', 'bc8a54'],
    'hair': ['1a1210', '3a2a20', '5a4030', '7a5a44'],
    'white': ['3a3a48', 'b8bccc', 'e8ecf4', 'ffffff'],
    'teal': ['0a2826', '1e6a64', '2f9a90', '6cd0c4'],
    'orange': ['3a1a06', '9a4a14', 'd87428', 'f6a85a'],
    'blue': ['0e1a3a', '28468a', '3e6ac4', '78a2ec'],
    'raven': ['06060c', '15141f', '25243a', '4a4a72'],
    'beak': ['1a1a1a', '4a4a4a', '6e6e6e', '9a9a9a'],
    'stone': ['1e1a18', '4a4440', '6e665e', '948a7e'],
    'glow': ['7a3a00', 'e88a1a', 'ffc040', 'fff4b0'],
    'fire': ['6a1a04', 'd8501a', 'ff9a2a', 'ffe27a'],
    'glass': ['0a1430', '1e3a6a', '3a64a0', '8ab8e8'],
    'paper': ['5a4628', 'd8c49a', 'f2e4c0', 'fffaea'],
    'ink': ['000000', '1a1410', '2a2018', '3a2e22'],
    '_hole': ['140a06', '140a06', '140a06', '140a06'],
}
EYE = '1a1210'


class Canvas:
    def __init__(self, w, h):
        self.w, self.h = w, h
        self.mat = [[None] * w for _ in range(h)]
        self.fix = [[None] * w for _ in range(h)]  # explicit colors drawn over shading

    def put(self, x, y, m):
        x, y = int(x), int(y)
        if 0 <= x < self.w and 0 <= y < self.h:
            self.mat[y][x] = m
            self.fix[y][x] = None

    def dot(self, x, y, hexcol):
        x, y = int(x), int(y)
        if 0 <= x < self.w and 0 <= y < self.h:
            self.fix[y][x] = hexcol
            if self.mat[y][x] is None:
                self.mat[y][x] = '_fix'

    def rect(self, x0, y0, x1, y1, m):
        for y in range(y0, y1 + 1):
            for x in range(x0, x1 + 1):
                self.put(x, y, m)

    def ellipse(self, cx, cy, rx, ry, m):
        for y in range(int(cy - ry - 1), int(cy + ry + 2)):
            for x in range(int(cx - rx - 1), int(cx + rx + 2)):
                if ((x + .5 - cx) / rx) ** 2 + ((y + .5 - cy) / ry) ** 2 <= 1:
                    self.put(x, y, m)

    def poly(self, pts, m):
        ys = [p[1] for p in pts]
        for y in range(int(min(ys)), int(max(ys)) + 1):
            yc = y + .5
            xs = []
            for i in range(len(pts)):
                (x0, y0), (x1, y1) = pts[i], pts[(i + 1) % len(pts)]
                if (y0 <= yc < y1) or (y1 <= yc < y0):
                    xs.append(x0 + (yc - y0) * (x1 - x0) / (y1 - y0))
            xs.sort()
            for a, b in zip(xs[::2], xs[1::2]):
                for x in range(int(round(a)), int(round(b))):
                    self.put(x, y, m)

    def line(self, x0, y0, x1, y1, m, w=1):
        n = int(max(abs(x1 - x0), abs(y1 - y0))) + 1
        for i in range(n + 1):
            t = i / n
            x, y = x0 + (x1 - x0) * t, y0 + (y1 - y0) * t
            for dx in range(w):
                self.put(x + dx, y, m)

    def render(self, outline=True, light=(-1, -1)):
        """Shade each material from top-left light, then add a selective outline."""
        w, h = self.w, self.h
        px = [[None] * w for _ in range(h)]
        lx, ly = light
        for y in range(h):
            for x in range(w):
                m = self.mat[y][x]
                if m is None:
                    continue
                if self.fix[y][x]:
                    px[y][x] = self.fix[y][x]
                    continue
                r = RAMP[m]
                same = lambda dx, dy: 0 <= x + dx < w and 0 <= y + dy < h and self.mat[y + dy][x + dx] == m
                lit = not same(lx, 0) or not same(0, ly)
                dark = not same(-lx, 0) or not same(0, -ly) or not same(-lx * 2, 0)
                tone = 2
                if dark and not lit:
                    tone = 1
                elif lit and not dark:
                    tone = 3
                px[y][x] = r[tone]
        if outline:
            out = [row[:] for row in px]
            for y in range(h):
                for x in range(w):
                    if px[y][x] is not None:
                        continue
                    for dx, dy in ((1, 0), (-1, 0), (0, 1), (0, -1)):
                        nx, ny = x + dx, y + dy
                        if 0 <= nx < w and 0 <= ny < h and px[ny][nx] is not None:
                            m = self.mat[ny][nx]
                            out[y][x] = RAMP[m][0] if m in RAMP else '120c08'
                            break
            px = out
        return px


def png(path, px):
    h, w = len(px), len(px[0])
    raw = bytearray()
    for row in px:
        raw.append(0)
        for c in row:
            if c is None:
                raw += b'\x00\x00\x00\x00'
            elif len(c) == 8:
                raw += bytes.fromhex(c)
            else:
                raw += bytes.fromhex(c) + b'\xff'

    def chunk(t, d):
        c = struct.pack('>I', len(d)) + t + d
        return c + struct.pack('>I', zlib.crc32(t + d) & 0xffffffff)
    data = b'\x89PNG\r\n\x1a\n' + chunk(b'IHDR', struct.pack('>IIBBBBB', w, h, 8, 6, 0, 0, 0))
    data += chunk(b'IDAT', zlib.compress(bytes(raw), 9)) + chunk(b'IEND', b'')
    path.write_bytes(data)


def sheet(frames):
    h = len(frames[0])
    return [sum((f[y] for f in frames), []) for y in range(h)]


ART = {}


def save(name, frames):
    ART[name] = frames


# ---------- characters: 32 x 40, feet on row 38 ----------

def head(c, cx, cy, bob):
    c.ellipse(cx, cy + bob, 5.2, 5, 'skin')


def eyes(c, cx, cy, bob, blink=False):
    for ex in (cx - 2.5, cx + 1.5):
        if blink:
            c.dot(ex, cy + 1 + bob, '8a5a44')
        else:
            c.dot(ex, cy + bob, EYE)
            c.dot(ex, cy + 1 + bob, EYE)
    c.dot(cx - 4, cy + 2 + bob, 'f0a090')
    c.dot(cx + 3, cy + 2 + bob, 'f0a090')


def robe(c, top, bot, wt, wb, m, bob, cx=16):
    c.poly([(cx - wt / 2, top + bob), (cx + wt / 2, top + bob), (cx + wb / 2, bot), (cx - wb / 2, bot)], m)


def mage(bob, glow):
    c = Canvas(32, 40)
    c.line(25, 9 + bob, 25, 38, 'wood')
    robe(c, 20, 38, 11, 19, 'violet', bob)
    c.rect(7, 36, 24, 37, 'gold')
    c.rect(15, 23 + bob, 16, 35, 'gold')
    c.ellipse(9.5, 26 + bob, 2.6, 4.2, 'violet')
    c.ellipse(22.5, 25 + bob, 2.6, 4, 'violet')
    c.ellipse(9.5, 30 + bob, 1.6, 1.4, 'skin')
    c.ellipse(24, 27 + bob, 1.8, 1.5, 'skin')
    head(c, 16, 15, bob)
    c.rect(10, 15 + bob, 11, 19 + bob, 'silver')
    c.rect(20, 15 + bob, 21, 19 + bob, 'silver')
    c.ellipse(16, 21 + bob, 3.5, 2.2, 'silver')
    eyes(c, 16, 15, bob)
    c.ellipse(16, 11 + bob, 10, 2.2, 'violet')
    c.poly([(10, 11 + bob), (22, 11 + bob), (19, 4 + bob), (24, 0 + bob), (15, 3 + bob)], 'violet')
    c.rect(11, 10 + bob, 21, 10 + bob, 'gold')
    c.dot(17, 7 + bob, 'ffe08a')
    c.ellipse(25.5, 7 + bob, 2.6, 2.6, 'glow')
    if glow:
        c.dot(25, 6 + bob, 'ffffff')
    return c.render()


def ranger(bob, _):
    c = Canvas(32, 40)
    c.line(6, 8 + bob, 13, 33, 'wood')
    c.line(5, 9 + bob, 12, 34, 'wood')
    c.rect(20, 14 + bob, 23, 24 + bob, 'leather')
    for x in (20, 22):
        c.dot(x + .5, 12 + bob, 'e8ecf4')
        c.dot(x + .5, 13 + bob, '7a2020')
    robe(c, 19, 34, 12, 16, 'moss', bob)
    c.rect(9, 30, 22, 31, 'leather')
    c.rect(11, 34, 14, 38, 'leather')
    c.rect(18, 34, 21, 38, 'leather')
    c.ellipse(9.5, 25 + bob, 2.4, 4, 'moss')
    c.ellipse(22.5, 25 + bob, 2.4, 4, 'moss')
    c.ellipse(9.5, 29 + bob, 1.5, 1.4, 'skin')
    c.ellipse(22.5, 29 + bob, 1.5, 1.4, 'skin')
    c.ellipse(16, 14 + bob, 7.2, 7.4, 'green')
    c.poly([(9, 16 + bob), (23, 16 + bob), (21, 22 + bob), (11, 22 + bob)], 'green')
    c.ellipse(16, 16 + bob, 4.4, 4.2, 'skin')
    c.rect(12, 12 + bob, 20, 13 + bob, 'hair')
    eyes(c, 16, 16, bob)
    c.dot(16, 21 + bob, 'e0aa3c')
    return c.render()


def bard(bob, strum):
    c = Canvas(32, 40)
    robe(c, 20, 33, 12, 15, 'red', bob)
    for y in range(22, 33, 3):
        c.rect(12, y + bob, 19, y + bob, 'gold')
    c.rect(11, 33, 14, 38, 'brown')
    c.rect(18, 33, 21, 38, 'brown')
    c.ellipse(9.5, 25 + bob, 2.4, 3.8, 'red')
    c.ellipse(22.5, 25 + bob, 2.4, 3.8, 'red')
    c.ellipse(15, 28 + bob, 4.6, 3.6, 'wood')
    c.ellipse(15, 28 + bob, 1.2, 1.2, 'darkwood')
    c.line(18, 27 + bob, 26, 20 + bob, 'darkwood', 1)
    c.ellipse(10, 28 + bob + (1 if strum else 0), 1.5, 1.4, 'skin')
    c.ellipse(24.5, 22 + bob, 1.5, 1.4, 'skin')
    head(c, 16, 15, bob)
    c.rect(11, 12 + bob, 21, 13 + bob, 'hair')
    eyes(c, 16, 16, bob, blink=strum)
    c.ellipse(15, 10 + bob, 7.5, 2.8, 'red')
    c.poly([(19, 9 + bob), (27, 2 + bob), (29, 3 + bob), (21, 10 + bob)], 'white')
    c.dot(16, 22 + bob, 'ffe08a')
    return c.render()


def apprentice(bob, lamp):
    c = Canvas(32, 40)
    robe(c, 21, 35, 11, 14, 'brown', bob)
    c.poly([(13, 24 + bob), (19, 24 + bob), (20, 34), (12, 34)], 'cream')
    c.rect(12, 35, 14, 38, 'leather')
    c.rect(18, 35, 20, 38, 'leather')
    c.ellipse(10, 26 + bob, 2.2, 3.6, 'brown')
    c.ellipse(22, 26 + bob, 2.2, 3.6, 'brown')
    c.ellipse(10, 30 + bob, 1.4, 1.3, 'skin')
    c.ellipse(22.5, 30 + bob, 1.4, 1.3, 'skin')
    c.line(23, 30 + bob, 23, 32 + bob, 'darkwood')
    c.rect(21, 32 + bob, 25, 36 + bob, 'darkwood')
    c.rect(22, 33 + bob, 24, 35 + bob, 'glow' if lamp else 'gold')
    head(c, 16, 16, bob)
    c.ellipse(16, 12 + bob, 6, 3.2, 'hair')
    c.rect(10, 12 + bob, 11, 16 + bob, 'hair')
    c.rect(21, 12 + bob, 22, 15 + bob, 'hair')
    eyes(c, 16, 17, bob)
    return c.render()


def traveler(col):
    def draw(bob, _):
        c = Canvas(32, 40)
        c.line(25, 6 + bob, 25, 38, 'wood')
        c.ellipse(9, 22 + bob, 4, 5, 'leather')
        robe(c, 18, 38, 14, 20, col, bob)
        c.rect(15, 20 + bob, 16, 37, col)
        c.ellipse(16, 14 + bob, 7, 7.4, col)
        c.ellipse(16, 16 + bob, 4.2, 4, 'skin')
        c.rect(12, 12 + bob, 20, 13 + bob, col)
        eyes(c, 16, 16, bob)
        c.ellipse(24, 27 + bob, 1.6, 1.5, 'skin')
        c.ellipse(25.5, 5 + bob, 1.8, 1.8, 'glow')
        return c.render()
    return draw


def two(fn):
    return [fn(0, False), fn(1, True)]


for name, fn in {'mage': mage, 'ranger': ranger, 'bard': bard, 'apprentice': apprentice,
                 'traveler-teal': traveler('teal'), 'traveler-orange': traveler('orange'), 'traveler-blue': traveler('blue')}.items():
    save(name, two(fn))


# ---------- Huginn the raven: 40 x 40, 4 frames ----------

def raven(frame):
    c = Canvas(40, 40)
    c.rect(8, 34, 31, 37, 'darkwood')
    c.rect(18, 30, 21, 33, 'darkwood')
    tilt = 1 if frame == 2 else 0
    c.poly([(10, 28), (28, 18), (34, 31), (22, 32)], 'raven')
    c.poly([(6, 31), (14, 27), (16, 31)], 'raven')
    c.ellipse(24, 23, 7, 6, 'raven')
    c.ellipse(28 - tilt, 13, 5, 5, 'raven')
    c.poly([(32 - tilt, 12), (38 - tilt, 14), (32 - tilt, 16)], 'beak')
    c.poly([(14, 24), (26, 20), (24, 28)], 'raven')
    c.line(22, 32, 22, 34, 'beak')
    c.line(26, 32, 26, 34, 'beak')
    px = c.render()
    ex, ey = 29 - tilt, 11
    if frame == 1:
        px[ey + 1][ex] = '4a4a72'
        px[ey + 1][ex + 1] = '4a4a72'
    else:
        px[ey][ex] = 'f2c14e'
        px[ey][ex + 1] = 'f2c14e'
        px[ey + 1][ex] = 'f2c14e'
        px[ey + 1][ex + 1] = '1a1210'
    return px


save('raven', [raven(i) for i in (0, 1, 0, 2)])


# ---------- status bubbles: 20 x 20 ----------

def bubble(kind, frame):
    c = Canvas(20, 20)
    c.ellipse(10, 8.5, 8.5, 7.5, 'white')
    c.poly([(6, 14), (10, 14), (5, 19)], 'white')
    px = c.render()
    ink = {'needs': 'd8741a', 'work': '3a8a3a', 'idle': '5a6a8a', 'done': '2f6ac4', 'error': 'c0302a'}[kind]

    def p(x, y, col=ink):
        px[y][x] = col
    if kind == 'needs':
        for y in range(3 + (frame % 2), 10 + (frame % 2)):
            p(9, y); p(10, y)
        p(9, 12); p(10, 12); p(9, 13); p(10, 13)
    elif kind == 'work':
        for i in range(3):
            on = i <= frame % 3
            for dx in (0, 1):
                for dy in (0, 1):
                    p(5 + i * 4 + dx, 8 + dy, ink if on else 'b8bccc')
    elif kind == 'idle':
        off = frame % 2
        for x in range(5, 10):
            p(x, 4 + off)
            p(x, 9 + off)
        for i in range(4):
            p(8 - i, 5 + i + off)
        for x in range(11, 15):
            p(x, 8 - off)
            p(x, 12 - off)
        for i in range(3):
            p(13 - i, 9 + i - off)
    elif kind == 'done':
        for x, y in ((5, 8), (6, 9), (7, 10), (8, 11), (9, 10), (10, 9), (11, 8), (12, 7), (13, 6), (14, 5)):
            p(x, y); p(x, y + 1)
    elif kind == 'error':
        for i in range(8):
            p(6 + i, 4 + i); p(7 + i, 4 + i)
            p(13 - i, 4 + i); p(14 - i, 4 + i)
    return px


for kind, n in (('needs', 2), ('work', 3), ('idle', 2), ('done', 1), ('error', 1)):
    save(f'bubble-{kind}', [bubble(kind, i) for i in range(n)])


# ---------- scene pieces ----------
rnd = random.Random(7)


def floor_tile():
    w, h = 64, 32
    px = [[None] * w for _ in range(h)]
    r = RAMP['wood']
    for y in range(h):
        plank = y // 8
        for x in range(w):
            seam_x = (plank * 23) % 64
            if y % 8 == 7:
                px[y][x] = r[0]
            elif x == seam_x:
                px[y][x] = r[0]
            else:
                base = r[2] if (plank % 2 == 0) else '7e5028'
                n = rnd.random()
                px[y][x] = r[1] if (n < .03 or (x * 7 + plank * 13 + y * 31) % 41 == 0) else base
                if y % 8 == 0:
                    px[y][x] = r[3] if n > .3 else base
        for k in range(2):
            nx = (seam_x := (plank * 23) % 64)
    for plank in range(4):
        sx = (plank * 23) % 64
        for d in (2, 61):
            px[plank * 8 + 3][(sx + d) % 64] = '2a1a10'
    return px


def wall_tile():
    w, h = 64, 96
    px = [[None] * w for _ in range(h)]
    for y in range(h):
        for x in range(w):
            if y < 60:
                n = rnd.random()
                px[y][x] = 'b49c7a' if n < .93 else 'a89070'
                if x < 6 or (y < 6):
                    px[y][x] = RAMP['darkwood'][2] if x not in (0, 5) and y not in (0, 5) else RAMP['darkwood'][0]
                    if x in (1,) or y in (1,):
                        px[y][x] = RAMP['darkwood'][3]
            else:
                row = (y - 60) // 9
                off = 0 if row % 2 == 0 else 16
                yy = (y - 60) % 9
                xx = (x + off) % 32
                if yy == 8 or xx == 31:
                    px[y][x] = '2a2420'
                else:
                    n = rnd.random()
                    s = RAMP['stone']
                    px[y][x] = s[3] if yy == 0 or xx == 0 else (s[1] if yy >= 6 or n < .03 else s[2])
    for x in range(w):
        px[59][x] = RAMP['darkwood'][0]
        px[58][x] = RAMP['darkwood'][2]
        px[57][x] = RAMP['darkwood'][3]
    return px


ART['floor'] = [floor_tile()]
ART['wall'] = [wall_tile()]


def hearth(frame):
    c = Canvas(72, 64)
    c.rect(0, 6, 71, 63, 'stone')
    c.rect(0, 0, 71, 7, 'darkwood')
    c.rect(16, 36, 55, 63, '_hole')
    c.ellipse(36, 36, 20, 18, '_hole')
    px = c.render(outline=False)
    s = RAMP['stone']
    for y in range(8, 64):
        for x in range(72):
            if c.mat[y][x] == 'stone':
                bx = (x + (0 if (y // 7) % 2 else 9)) % 18
                if y % 7 == 0 or bx == 0:
                    px[y][x] = '2a2420'
                elif y % 7 == 1 or bx == 1:
                    px[y][x] = s[3]
    for y in range(64):
        for x in range(72):
            if c.mat[y][x] == '_hole':
                px[y][x] = '140a06' if y < 52 else '2a1a10'
    f = Canvas(72, 64)
    rng = random.Random(frame * 13 + 1)
    for i in range(7):
        cx = 22 + i * 4.5 + rng.uniform(-1, 1)
        hgt = 10 + rng.uniform(0, 12) * (1 - abs(i - 3) / 4)
        f.poly([(cx - 4, 58), (cx + 4, 58), (cx + rng.uniform(-2, 2), 58 - hgt - 6)], 'fire')
    f.ellipse(36, 56, 10, 4, 'fire')
    fp = f.render(outline=False, light=(0, 1))
    for y in range(64):
        for x in range(72):
            if fp[y][x] and c.mat[y][x] == '_hole':
                px[y][x] = fp[y][x]
    for x in range(20, 52):
        for y in (58, 59, 60):
            if c.mat[y][x] == '_hole' and (x + y + frame) % 5 == 0:
                px[y][x] = RAMP['darkwood'][2]
    return px


save('hearth', [hearth(i) for i in range(4)])


def window():
    c = Canvas(36, 52)
    c.rect(0, 14, 35, 51, 'darkwood')
    c.ellipse(18, 16, 18, 16, 'darkwood')
    c.rect(4, 16, 31, 47, 'glass')
    c.ellipse(18, 17, 14, 13, 'glass')
    px = c.render(outline=False, light=(1, -1))
    for y in range(52):
        for x in range(36):
            if c.mat[y][x] == 'glass':
                px[y][x] = '1c2e5a' if (x + y) % 9 else '2c4478'
                if x in (17, 18) or y in (30,):
                    px[y][x] = RAMP['darkwood'][1]
    for (x, y) in ((24, 10), (25, 10), (24, 11), (25, 11), (23, 10), (26, 11)):
        px[y][x] = 'f4eccc'
    for (x, y) in ((9, 14), (28, 22), (11, 38), (26, 42)):
        px[y][x] = 'c8d4f0'
    return px


ART['window'] = [window()]


def barrel():
    c = Canvas(24, 28)
    c.ellipse(12, 14, 11, 13, 'wood')
    c.rect(1, 7, 22, 8, 'silver')
    c.rect(1, 19, 22, 20, 'silver')
    c.ellipse(12, 3, 8, 2, 'darkwood')
    return c.render()


ART['barrel'] = [barrel()]


def banner():
    c = Canvas(24, 48)
    c.rect(0, 0, 23, 2, 'gold')
    c.poly([(2, 3), (21, 3), (21, 44), (12, 38), (2, 44)], 'red')
    px = c.render()
    for (x, y) in [(10, 14), (11, 14), (12, 14), (9, 15), (10, 15), (11, 15), (12, 15), (13, 15), (14, 16), (15, 16),
                   (8, 16), (9, 16), (10, 16), (11, 16), (12, 16), (13, 16), (7, 17), (8, 17), (11, 17), (12, 17), (13, 17),
                   (11, 18), (12, 18), (11, 19), (12, 19), (10, 20), (13, 20), (14, 13), (15, 13), (16, 14)]:
        px[y][x] = 'f2c14e'
    return px


ART['banner'] = [banner()]


def table():
    c = Canvas(64, 34)
    c.rect(10, 14, 13, 33, 'darkwood')
    c.rect(50, 14, 53, 33, 'darkwood')
    c.rect(30, 16, 33, 31, 'darkwood')
    c.ellipse(32, 12, 31, 10, 'wood')
    c.rect(2, 12, 61, 16, 'darkwood')
    c.ellipse(32, 11, 30, 9, 'wood')
    px = c.render()
    for y in range(34):
        for x in range(64):
            if c.mat[y][x] == 'wood' and y < 20 and y % 4 == 1 and (x * 3 + y) % 11 < 6:
                px[y][x] = RAMP['wood'][1]
    return px


ART['table'] = [table()]


def candle(frame):
    c = Canvas(10, 18)
    c.rect(3, 9, 6, 15, 'cream')
    c.ellipse(5, 16, 4.5, 1.5, 'gold')
    sway = (0, 1, 0, -1)[frame]
    c.poly([(3, 9), (7, 9), (5 + sway, 2 + (frame % 2))], 'fire')
    return c.render(light=(0, 1))


save('candle', [candle(i) for i in range(4)])


def mug():
    c = Canvas(14, 14)
    c.rect(2, 4, 9, 13, 'wood')
    c.rect(2, 6, 9, 6, 'silver')
    c.rect(2, 11, 9, 11, 'silver')
    c.ellipse(11, 8, 2.5, 3, 'wood')
    c.ellipse(5.5, 3, 4, 2, 'cream')
    return c.render()


ART['mug'] = [mug()]


def letter(frame):
    c = Canvas(28, 22)
    c.rect(4, 7, 23, 19, 'paper')
    c.poly([(4, 7), (23, 7), (13.5, 14)], 'paper')
    px = c.render()
    flap = frame % 2
    for x in range(4, 24):
        y = 7 + int(abs(x - 13.5) * -0.7 + 7) if flap else 7
    px[13][13] = 'b83a30'; px[13][14] = 'b83a30'; px[14][13] = 'b83a30'; px[14][14] = 'e8665a'
    return px


ART['letter'] = [letter(0)]


def seal():
    c = Canvas(20, 20)
    c.ellipse(10, 10, 9, 9, 'red')
    c.ellipse(10, 10, 5.5, 5.5, 'red')
    px = c.render()
    for (x, y) in [(8, 7), (9, 7), (10, 7), (11, 8), (8, 8), (7, 9), (8, 9), (9, 9), (10, 9), (11, 9), (12, 9),
                   (9, 10), (10, 10), (10, 11), (9, 12), (11, 12), (12, 8)]:
        px[y][x] = '7a2020'
    return px


ART['seal'] = [seal()]


def cask(fill_col):
    c = Canvas(28, 24)
    c.ellipse(14, 12, 12, 10, 'wood')
    c.rect(5, 2, 6, 21, 'silver')
    c.rect(21, 2, 22, 21, 'silver')
    c.ellipse(14, 12, 4, 4, 'darkwood')
    c.rect(13, 16, 15, 22, 'silver')
    return c.render()


ART['cask'] = [cask('gold')]


# ---------- export: integer-scaled PNG stills and GIF animations ----------

def scale(px, k):
    return [[c for c in row for _ in range(k)] for row in px for _ in range(k)]


def lzw(indices, bits):
    """GIF LZW: codes packed little-endian, width growing up to 12 bits, a clear when the table fills."""
    clear, end = 1 << bits, (1 << bits) + 1
    out, acc, n = bytearray(), 0, 0

    def emit(code, width):
        nonlocal acc, n
        acc |= code << n
        n += width
        while n >= 8:
            out.append(acc & 255)
            acc >>= 8
            n -= 8
    table = {(i,): i for i in range(clear)}
    width, nxt = bits + 1, end + 1
    emit(clear, width)
    w = (indices[0],)
    for i in indices[1:]:
        wi = w + (i,)
        if wi in table:
            w = wi
            continue
        emit(table[w], width)
        if nxt < 4096:
            table[wi] = nxt
            nxt += 1
            if nxt > (1 << width) and width < 12:
                width += 1
        else:
            emit(clear, width)
            table = {(j,): j for j in range(clear)}
            width, nxt = bits + 1, end + 1
        w = (i,)
    emit(table[w], width)
    emit(end, width)
    if n:
        out.append(acc & 255)
    return bytes(out)


def gif(path, frames, ms):
    colors = sorted({c for f in frames for row in f for c in row if c})
    assert len(colors) < 256, path
    pal = [None] + colors
    bits = max(2, (len(pal) - 1).bit_length())
    index = {c: i for i, c in enumerate(pal)}
    h, w = len(frames[0]), len(frames[0][0])
    table = b''.join(bytes.fromhex(c[:6]) if c else b'\0\0\0' for c in pal) + b'\0\0\0' * ((1 << bits) - len(pal))
    data = b'GIF89a' + struct.pack('<HHBBB', w, h, 0xF0 | (bits - 1), 0, 0) + table
    data += b'\x21\xff\x0bNETSCAPE2.0\x03\x01\x00\x00\x00'
    for f in frames:
        idx = [index[c] for row in f for c in row]
        data += b'\x21\xf9\x04' + struct.pack('<BHBB', 0x09, max(2, ms // 10), 0, 0)
        data += b'\x2c' + struct.pack('<HHHHB', 0, 0, w, h, 0)
        body = lzw(idx, bits)
        data += bytes([bits]) + b''.join(bytes([len(body[i:i + 255])]) + body[i:i + 255] for i in range(0, len(body), 255)) + b'\0'
    path.write_bytes(data + b'\x3b')


K = 4  # File pixels per sprite pixel: a sprite pixel is drawn 2 logical px wide, crisp on 2x screens.
for name in ('mage', 'ranger', 'bard', 'apprentice', 'traveler-teal', 'traveler-orange', 'traveler-blue'):
    frames = [scale(f, K) for f in ART[name]]
    gif(OUT / f'{name}.gif', frames, 900)
    gif(OUT / f'{name}-work.gif', frames, 320)
    png(OUT / f'{name}-still.png', frames[0])
for name, ms in (('bubble-needs', 450), ('bubble-work', 380), ('bubble-idle', 1200), ('raven', 1200),
                 ('hearth', 140), ('candle', 110)):
    gif(OUT / f'{name}.gif', [scale(f, K) for f in ART[name]], ms)
for name in ('bubble-done', 'bubble-error', 'table', 'letter', 'seal', 'cask', 'mug'):
    png(OUT / f'{name}.png', scale(ART[name][0], K))


# ---------- the hall: back wall out of focus, a floor in perspective, hearth and moonlight ----------
# Logical stage 1280 x 760 (the mod shows its middle when narrower), baked at 2 file px per logical px.

def mix(a, b, t):
    return tuple(a[i] + (b[i] - a[i]) * t for i in range(3))


def rgb(hexcol):
    return tuple(int(hexcol[i:i + 2], 16) for i in (0, 2, 4))


def bake_hall():
    W, H, S = 1280, 760, 2
    CX = W // 2
    FW, FH = W * S, H * S
    img = [[(13, 10, 8)] * FW for _ in range(FH)]

    # Back wall and its props in a low-res layer, then blurred and dimmed: the depth of field.
    BW, BH = W // 2, 150
    back = [[rgb('3a2c20')] * BW for _ in range(BH)]
    wall = ART['wall'][0]
    for y in range(54, BH):
        for x in range(BW):
            c = wall[(y - 54) % 96][x % 64]
            if c:
                back[y][x] = rgb(c)

    def stamp(px, ox, oy, dim):
        for y, row in enumerate(px):
            for x, c in enumerate(row):
                if c and 0 <= oy + y < BH and 0 <= ox + x < BW:
                    back[oy + y][ox + x] = tuple(v * dim for v in rgb(c))
    for ox in ((CX - 390) // 2, (CX + 318) // 2):
        stamp(ART['window'][0], ox, 30, 1.25)
    for ox in ((CX - 238) // 2, (CX + 190) // 2):
        stamp(ART['banner'][0], ox, 20, 1.0)
    stamp(ART['barrel'][0], 10, 113, 1.0)
    stamp(ART['barrel'][0], 30, 116, 1.0)

    def blur(px, r):
        h, w = len(px), len(px[0])
        for _ in range(2):
            px = [[tuple(sum(px[y][min(w - 1, max(0, x + d))][i] for d in range(-r, r + 1)) / (2 * r + 1) for i in range(3))
                   for x in range(w)] for y in range(h)]
            px = [[tuple(sum(px[min(h - 1, max(0, y + d))][x][i] for d in range(-r, r + 1)) / (2 * r + 1) for i in range(3))
                   for x in range(w)] for y in range(h)]
        return px
    back = blur(back, 1)
    k = 2 * S  # back layer px -> file px
    for y in range(min(FH, BH * k)):
        fy = y / k - .5
        y0 = max(0, min(BH - 1, int(math.floor(fy))))
        y1, ty = min(BH - 1, y0 + 1), min(1, max(0, fy - y0))
        for x in range(FW):
            fx = x / k - .5
            x0 = max(0, min(BW - 1, int(math.floor(fx))))
            x1, tx = min(BW - 1, x0 + 1), min(1, max(0, fx - x0))
            c = mix(mix(back[y0][x0], back[y0][x1], tx), mix(back[y1][x0], back[y1][x1], tx), ty)
            img[y][x] = tuple(v * .55 for v in c)

    # Floor: a pinhole view of the boards, the horizon above the wall's foot, nearest at the bottom.
    floor = ART['floor'][0]
    top, horizon, eye, focal = 288, 120, 410, 900
    for y in range(top * S, FH):
        acc_rows = []
        for dy in (.25, .75):
            sy = y / S + dy / S - horizon
            acc_rows.append((eye / sy, eye * focal / sy))
        for x in range(FW):
            acc = [0, 0, 0]
            for per, depth in acc_rows:
                for dx in (.25, .75):
                    u = ((x + dx) / S - CX) * per
                    c = rgb(floor[int(depth / 2) % 32][int(u / 2) % 64])
                    for i in range(3):
                        acc[i] += c[i] / 4
            near = (y / S - top) / (H - top)
            img[y][x] = tuple(acc[i] * (.34 + .34 * near) for i in range(3))
    for y in range(282 * S, 292 * S):
        a = .67 * (1 - (y / S - 282) / 10)
        img[y] = [tuple(v * (1 - a) for v in c) for c in img[y]]

    # Light: the hearth's warm glow and two moonbeams (screen blend), then a vignette.
    def screen(c, light, a):
        return tuple(255 - (255 - c[i]) * (1 - light[i] / 255 * a) for i in range(3))
    for y in range(FH):
        ly = y / S
        for x in range(FW):
            lx = x / S
            c = img[y][x]
            g = ((lx - CX) / 420) ** 2 + ((ly - 250) / 300) ** 2
            if g < .49:
                c = screen(c, (255, 140, 50), .5 * (1 - g / .49))
            for ang, x0 in ((160, CX - 390), (200, CX + 390)):
                t = math.tan(math.radians(ang - 180))
                off = (lx - x0) + ly * t
                if 0 < ly and -40 < off < 40:
                    c = screen(c, (120, 160, 255), .14 * (1 - abs(off) / 40) * max(0, 1 - ly / 520))
            vx, vy = (lx - CX) / CX, (ly - H * .55) / (H * .55)
            r = math.sqrt(vx * vx + vy * vy) / math.sqrt(2)
            if r > .5:
                c = tuple(v * (1 - .7 * min(1, (r - .5) / .5)) for v in c)
            img[y][x] = c
    png(OUT / 'hall.png', [['%02x%02x%02x' % tuple(max(0, min(255, round(v))) for v in c) for c in row] for row in img])


def bake_glow():
    """The hearth's flicker, drawn over the hall and pulsed by the mod: warm light fading out."""
    W, H = 420, 300
    rows = []
    for y in range(H):
        row = []
        for x in range(W):
            g = ((x - W / 2) / (W / 2)) ** 2 + ((y - H / 2) / (H / 2)) ** 2
            a = max(0, 1 - g) ** 2 * .22
            row.append('ff8c32%02x' % round(a * 255) if a > .004 else None)
        rows.append(row)
    png(OUT / 'glow.png', rows)


bake_glow()
bake_hall()
