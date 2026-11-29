#!/usr/bin/env python3
# Builds the tvOS app icon and the top shelf images of hf_tv from the
# 75auto icon (75auto repository, assets/icon/icon-1024.png). tvOS wants a
# 16:10 icon in layers: the back layer is the background color of the
# 75auto icon, the front layer is its lettering, so the system can give it
# the parallax effect. Needs Pillow.
#
#   python3 tool/make_icon.py ~/dev/75auto/assets/icon/icon-1024.png HFTV/Assets.xcassets
import json, os, sys
from PIL import Image
src, out = sys.argv[1], sys.argv[2]
BG = (40, 45, 48)
im = Image.open(src).convert('RGBA')
# The lettering as white with alpha from its lightness over the background.
lbg = sum(BG) / 3
w, h = im.size
text = Image.new('RGBA', im.size, (255, 255, 255, 0))
px, tp = im.load(), text.load()
for y in range(h):
    for x in range(w):
        r, g, b, a = px[x, y]
        l = (r + g + b) / 3
        al = 0 if a < 255 else max(0.0, min(1.0, (l - lbg - 12) / (255 - lbg - 12)))
        tp[x, y] = (255, 255, 255, int(round(al * 255)))
text = text.crop(text.getbbox())
INFO = {"info": {"author": "xcode", "version": 1}}

def write(path, obj):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, 'w') as f:
        json.dump(obj, f, indent=2)
        f.write("\n")

def lettering(size, frac):
    W, H = size
    th = int(H * frac)
    tw = int(text.width * th / text.height)
    canvas = Image.new('RGBA', size, (0, 0, 0, 0))
    canvas.alpha_composite(text.resize((tw, th), Image.LANCZOS), ((W - tw) // 2, (H - th) // 2))
    return canvas

def stack(name, sizes):
    base = f"{out}/App Icon & Top Shelf Image.brandassets/{name}.imagestack"
    write(f"{base}/Contents.json", {**INFO, "layers": [{"filename": "Front.imagestacklayer"}, {"filename": "Back.imagestacklayer"}]})
    for layer in ("Front", "Back"):
        lp = f"{base}/{layer}.imagestacklayer"
        write(f"{lp}/Contents.json", INFO)
        images = []
        for scale, size in sizes:
            fn = f"{layer.lower()}{'' if scale == 1 else f'@{scale}x'}.png"
            img = lettering(size, 0.66) if layer == "Front" else Image.new('RGB', size, BG)
            os.makedirs(f"{lp}/Content.imageset", exist_ok=True)
            img.save(f"{lp}/Content.imageset/{fn}")
            images.append({"filename": fn, "idiom": "tv", "scale": f"{scale}x"})
        write(f"{lp}/Content.imageset/Contents.json", {"images": images, **INFO})

# The top shelf banner: a polar plot of the own station as on an
# azimuthal map (great circles from the center are straight lines), with
# range rings, bearing spokes, the beam cone, and paths to DX stations, in
# the colors of the hf_tv theme. The 75auto lettering stands on the right.
# The design keeps to the middle 1920 points, so the wide image only adds
# background at the sides.
PAGE = (0x0A, 0x0C, 0x10)
LINE = (0x2A, 0x31, 0x42)
FAINT = (0x5B, 0x65, 0x79)
ACCENT = (0x5F, 0xB2, 0xC9)
TXT = (0xDE, 0xE3, 0xEC)
BANDS = [(0x00, 0x80, 0x00), (0xFF, 0xA5, 0x00), (0xFF, 0x00, 0x00), (0x80, 0x80, 0x00), (0x03, 0xB1, 0xB1)]

def banner(size, scale):
    import math
    from PIL import ImageDraw
    ss = 2  # supersampling
    W, H = size[0] * ss, size[1] * ss
    u = scale * ss  # pixels per point
    img = Image.new('RGBA', (W, H), PAGE + (255,))
    ox = (W - 1920 * u) / 2
    cx, cy = ox + 610 * u, H / 2
    layer = Image.new('RGBA', (W, H), (0, 0, 0, 0))
    d = ImageDraw.Draw(layer)
    def pt(az, r):
        a = math.radians(az)
        return cx + r * math.sin(a), cy - r * math.cos(a)
    step = 120 * u
    for k in range(1, 9):
        r = step * k
        d.ellipse((cx - r, cy - r, cx + r, cy + r), outline=LINE + (255 if k % 2 == 0 else 150,), width=max(1, int(1.5 * u)))
    for az in range(0, 360, 30):
        d.line((cx, cy) + pt(az, step * 8), fill=LINE + (150,), width=max(1, int(1.2 * u)))
    # The beam cone, light as on the path map.
    beam, half, reach = 48, 16, step * 4.6
    cone = [(cx, cy)] + [pt(beam - half + i * 2 * half / 40, reach) for i in range(41)]
    d.polygon(cone, fill=ACCENT + (31,))
    d.line(cone + [cone[0]], fill=ACCENT + (90,), width=max(1, int(1.5 * u)), joint='curve')
    # Paths to DX stations: the main path in the accent color, the others
    # faint in band colors.
    others = [(112, 2.9), (205, 2.2), (300, 1.6), (338, 2.6), (162, 2.6)]
    for (az, rr), c in zip(others, BANDS):
        x, y = pt(az, step * rr)
        d.line((cx, cy, x, y), fill=c + (110,), width=max(1, int(2 * u)))
        r = 6 * u
        d.ellipse((x - r, y - r, x + r, y + r), fill=c + (200,))
    x, y = pt(beam + 4, step * 3.8)
    d.line((cx, cy, x, y), fill=ACCENT + (255,), width=int(4 * u))
    r = 10 * u
    d.ellipse((x - r - 3 * u, y - r - 3 * u, x + r + 3 * u, y + r + 3 * u), fill=PAGE + (255,))
    d.ellipse((x - r, y - r, x + r, y + r), fill=ACCENT + (255,))
    r = 8 * u
    d.ellipse((cx - r, cy - r, cx + r, cy + r), fill=TXT + (255,))
    img.alpha_composite(layer)
    # Fade the plot out toward the lettering and the sides.
    fade = Image.new('L', (W, H), 0)
    fp = fade.load()
    col = []
    for x in range(W):
        pts = (x - ox) / u
        a = max(0.0, min(1.0, (pts - 980) / 260)) + max(0.0, min(1.0, (120 - pts) / 360))
        col.append(int(min(1.0, a) * 255))
    for x in range(W):
        if col[x]:
            for y in range(H):
                fp[x, y] = col[x]
    img.paste(Image.new('RGBA', (W, H), PAGE + (255,)), (0, 0), fade)
    th = int(330 * u)
    tw = int(text.width * th / text.height)
    img.alpha_composite(text.resize((tw, th), Image.LANCZOS), (int(ox + 1410 * u - tw / 2), int((H - th) / 2)))
    return img.resize(size, Image.LANCZOS).convert('RGB')

def shelf(name, sizes):
    base = f"{out}/App Icon & Top Shelf Image.brandassets/{name}.imageset"
    images = []
    for scale, size in sizes:
        fn = f"shelf{'' if scale == 1 else f'@{scale}x'}.png"
        os.makedirs(base, exist_ok=True)
        banner(size, scale).save(f"{base}/{fn}")
        images.append({"filename": fn, "idiom": "tv", "scale": f"{scale}x"})
    write(f"{base}/Contents.json", {"images": images, **INFO})

write(f"{out}/Contents.json", INFO)
stack("App Icon", [(1, (400, 240)), (2, (800, 480))])
stack("App Icon - App Store", [(1, (1280, 768))])
shelf("Top Shelf Image", [(1, (1920, 720)), (2, (3840, 1440))])
shelf("Top Shelf Image Wide", [(1, (2320, 720)), (2, (4640, 1440))])
write(f"{out}/App Icon & Top Shelf Image.brandassets/Contents.json", {"assets": [
    {"filename": "App Icon - App Store.imagestack", "idiom": "tv", "role": "primary-app-icon", "size": "1280x768"},
    {"filename": "App Icon.imagestack", "idiom": "tv", "role": "primary-app-icon", "size": "400x240"},
    {"filename": "Top Shelf Image Wide.imageset", "idiom": "tv", "role": "top-shelf-image-wide", "size": "2320x720"},
    {"filename": "Top Shelf Image.imageset", "idiom": "tv", "role": "top-shelf-image", "size": "1920x720"},
], **INFO})
