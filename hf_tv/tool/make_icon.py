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

def shelf(name, sizes):
    base = f"{out}/App Icon & Top Shelf Image.brandassets/{name}.imageset"
    images = []
    for scale, size in sizes:
        fn = f"shelf{'' if scale == 1 else f'@{scale}x'}.png"
        img = Image.new('RGBA', size, BG + (255,))
        img.alpha_composite(lettering(size, 0.5))
        os.makedirs(base, exist_ok=True)
        img.convert('RGB').save(f"{base}/{fn}")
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
