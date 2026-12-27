#!/usr/bin/env python3
"""アイコン(res/katago-gaas.ico)を作る。形勢の推移を表す折れ線グラフの絵。標準ライブラリだけで動く。"""
import struct, sys, zlib

# 折れ線の頂点(左上が原点、1 辺を 1 とした座標)。最後の点が現在の局面(赤い点)。
POINTS = [(0.11, 0.76), (0.21, 0.79), (0.31, 0.76), (0.37, 0.76), (0.42, 0.54), (0.53, 0.53),
          (0.61, 0.49), (0.68, 0.42), (0.74, 0.35), (0.79, 0.15), (0.86, 0.44)]
BASE_Y = 0.65  # 横の基準線

def seg_d2(px, py, ax, ay, bx, by):
    """点から線分までの距離の 2 乗。"""
    vx, vy = bx - ax, by - ay
    t = ((px - ax) * vx + (py - ay) * vy) / (vx * vx + vy * vy)
    t = 0.0 if t < 0 else 1.0 if t > 1 else t
    dx, dy = px - (ax + t * vx), py - (ay + t * vy)
    return dx * dx + dy * dy

def render(n, ss=4):
    """n×n の RGBA 画像を返す(ss 倍で描いて縮める)。"""
    N = n * ss
    paper, edge = (255, 255, 255), (196, 198, 204)
    ink, base, red = (34, 34, 38), (150, 150, 154), (196, 62, 44)
    r_corner = 0.18 * N
    ew = max(1.0 * ss, 0.02 * N)               # ふちの線の太さ
    lw = max(1.5 * ss, 0.042 * N)              # 折れ線の太さ(小さい絵でもつぶれないように下限を置く)
    bw = max(1.0 * ss, 0.022 * N)              # 基準線の太さ
    dot = max(lw * 0.75, 0.034 * N) if n >= 32 else 0.0   # 頂点の丸(小さい絵では描かない)
    end = max(2.2 * ss, 0.085 * N)             # 最後の点の半径
    pts = [(x * N, y * N) for x, y in POINTS]
    ex, ey = pts[-1]
    acc = [[[0, 0, 0, 0] for _ in range(n)] for _ in range(n)]
    for y in range(N):
        for x in range(N):
            cx, cy = x + 0.5, y + 0.5
            # 角の丸い四角(白い紙に薄いふち)。sd は外周からの符号付き距離(内側が負)。
            qx, qy = abs(cx - N / 2) - (N / 2 - r_corner), abs(cy - N / 2) - (N / 2 - r_corner)
            sd = (max(qx, 0) ** 2 + max(qy, 0) ** 2) ** 0.5 + min(max(qx, qy), 0) - r_corner
            if sd > 0:
                continue
            col = edge if sd > -ew else paper
            if abs(cy - BASE_Y * N) <= bw / 2 and 0.08 * N <= cx <= 0.92 * N:
                col = base
            d2 = min(seg_d2(cx, cy, ax, ay, bx, by) for (ax, ay), (bx, by) in zip(pts, pts[1:]))
            if d2 <= (lw / 2) ** 2:
                col = ink
            elif dot and any((cx - px) ** 2 + (cy - py) ** 2 <= dot * dot for px, py in pts[:-1]):
                col = ink
            if (cx - ex) ** 2 + (cy - ey) ** 2 <= end * end:
                col = red
            a = acc[y // ss][x // ss]
            a[0] += col[0]; a[1] += col[1]; a[2] += col[2]; a[3] += 1
    full = ss * ss
    out = [[(0, 0, 0, 0)] * n for _ in range(n)]
    for y in range(n):
        for x in range(n):
            r, g, b, c = acc[y][x]
            if c:
                out[y][x] = (r // c, g // c, b // c, 255 * c // full)
    return out

def png(pix):
    n = len(pix)
    raw = b"".join(b"\x00" + b"".join(struct.pack("4B", *p) for p in row) for row in pix)
    def chunk(t, d):
        return struct.pack(">I", len(d)) + t + d + struct.pack(">I", zlib.crc32(t + d) & 0xFFFFFFFF)
    return b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", n, n, 8, 6, 0, 0, 0)) + chunk(b"IDAT", zlib.compress(raw, 9)) + chunk(b"IEND", b"")

def main(path):
    sizes = [16, 24, 32, 48, 64, 256]
    images = [png(render(s)) for s in sizes]
    head = struct.pack("<HHH", 0, 1, len(sizes))
    off = 6 + 16 * len(sizes)
    entries = b""
    for s, im in zip(sizes, images):
        entries += struct.pack("<BBBBHHII", s % 256, s % 256, 0, 0, 1, 32, len(im), off)
        off += len(im)
    open(path, "wb").write(head + entries + b"".join(images))

if __name__ == "__main__":
    main(sys.argv[1] if len(sys.argv) > 1 else "res/katago-gaas.ico")
