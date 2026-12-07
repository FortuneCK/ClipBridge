"""Draws the ClipBridge icon and writes:
  pc/rsrc_windows_amd64.syso  - Windows resource object (exe icon), linked by `go build`
  pc/icon.png                 - used by the PC window
  tools/clipbridge.ico        - plain .ico for reference
Run: python3 tools/make_icon.py   (needs Pillow)
"""
import io
import os
import struct

from PIL import Image, ImageDraw

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
GREEN = (46, 107, 79, 255)
WHITE = (255, 255, 255, 255)


def draw(size=1024):
    s = size / 1024
    im = Image.new("RGBA", (size, size), (0, 0, 0, 0))
    d = ImageDraw.Draw(im)
    d.rounded_rectangle([0, 0, size - 1, size - 1], radius=int(230 * s), fill=GREEN)
    # clipboard board
    d.rounded_rectangle([int(262 * s), int(230 * s), int(762 * s), int(870 * s)],
                        radius=int(70 * s), fill=WHITE)
    # clip on top
    d.rounded_rectangle([int(392 * s), int(160 * s), int(632 * s), int(300 * s)],
                        radius=int(46 * s), fill=WHITE, outline=GREEN, width=int(28 * s))
    # two arrows: up (left) and down (right)
    def arrow(cx, up):
        w, top, bot = 58 * s, 400 * s, 770 * s
        head = 120 * s
        if up:
            d.rectangle([cx - w / 2, top + head * 0.8, cx + w / 2, bot], fill=GREEN)
            d.polygon([(cx - head, top + head), (cx + head, top + head), (cx, top)], fill=GREEN)
        else:
            d.rectangle([cx - w / 2, top, cx + w / 2, bot - head * 0.8], fill=GREEN)
            d.polygon([(cx - head, bot - head), (cx + head, bot - head), (cx, bot)], fill=GREEN)
    arrow(412 * s, True)
    arrow(612 * s, False)
    return im


def bmp_icon_image(im):
    """RT_ICON payload in classic DIB form (BITMAPINFOHEADER + BGRA + AND mask)."""
    w, h = im.size
    px = im.convert("RGBA").load()
    header = struct.pack("<IiiHHIIiiII", 40, w, h * 2, 1, 32, 0, 0, 0, 0, 0, 0)
    rows = bytearray()
    for y in range(h - 1, -1, -1):
        for x in range(w):
            r, g, b, a = px[x, y]
            rows += bytes((b, g, r, a))
    mask_stride = ((w + 31) // 32) * 4
    mask = bytes(mask_stride * h)  # all zero: alpha channel decides
    return header + bytes(rows) + mask


def png_bytes(im):
    b = io.BytesIO()
    im.save(b, "PNG")
    return b.getvalue()


def build_images(big):
    out = []
    for sz in (16, 20, 24, 32, 40, 48, 64, 128, 256):
        im = big.resize((sz, sz), Image.LANCZOS)
        data = png_bytes(im) if sz == 256 else bmp_icon_image(im)
        out.append((sz, data))
    return out


def write_ico(images, path):
    hdr = struct.pack("<HHH", 0, 1, len(images))
    entries, blobs = b"", b""
    off = 6 + 16 * len(images)
    for sz, data in images:
        entries += struct.pack("<BBBBHHII", sz % 256, sz % 256, 0, 0, 1, 32, len(data), off + len(blobs))
        blobs += data
    with open(path, "wb") as f:
        f.write(hdr + entries + blobs)


def align(b, n=8):
    return b + bytes((-len(b)) % n)


def write_syso(images, path):
    """COFF object with one .rsrc section: RT_ICON 1..n and RT_GROUP_ICON 1."""
    RT_ICON, RT_GROUP_ICON, LANG = 3, 14, 0x0409
    group = struct.pack("<HHH", 0, 1, len(images))
    for i, (sz, data) in enumerate(images, 1):
        group += struct.pack("<BBBBHHIH", sz % 256, sz % 256, 0, 0, 1, 32, len(data), i)
    # resources: list of (type, id, data)
    res = [(RT_ICON, i, data) for i, (_, data) in enumerate(images, 1)] + [(RT_GROUP_ICON, 1, group)]
    types = sorted({t for t, _, _ in res})

    def dir_hdr(n):
        return struct.pack("<IIHHHH", 0, 0, 0, 0, 0, n)

    # layout sizes
    root_size = 16 + 8 * len(types)
    type_dirs_size = sum(16 + 8 * len([r for r in res if r[0] == t]) for t in types)
    lang_dirs_size = len(res) * (16 + 8)
    data_entries_off = root_size + type_dirs_size + lang_dirs_size
    data_off = data_entries_off + 16 * len(res)
    data_off += (-data_off) % 8

    blob = bytearray()
    # root
    blob += dir_hdr(len(types))
    off = root_size
    type_off = {}
    for t in types:
        type_off[t] = off
        off += 16 + 8 * len([r for r in res if r[0] == t])
    for t in types:
        blob += struct.pack("<II", t, 0x80000000 | type_off[t])
    # type dirs -> lang dirs
    ordered = []
    lang_off = root_size + type_dirs_size
    for t in types:
        items = sorted([r for r in res if r[0] == t], key=lambda r: r[1])
        blob += dir_hdr(len(items))
        for r in items:
            blob += struct.pack("<II", r[1], 0x80000000 | (lang_off + 24 * len(ordered)))
            ordered.append(r)
    # lang dirs -> data entries
    for i, r in enumerate(ordered):
        blob += dir_hdr(1)
        blob += struct.pack("<II", LANG, data_entries_off + 16 * i)
    # data entries (OffsetToData relocated to an RVA)
    relocs = []
    payload = bytearray()
    payload_offsets = []
    for r in ordered:
        payload_offsets.append(len(payload))
        payload += align(r[2])
    for i, r in enumerate(ordered):
        relocs.append(len(blob))
        blob += struct.pack("<IIII", data_off + payload_offsets[i], len(r[2]), 0, 0)
    blob += bytes(data_off - len(blob))
    blob += payload
    raw = bytes(blob)

    # COFF
    n_sections = 1
    hdr_size = 20 + 40 * n_sections
    raw_ptr = hdr_size
    reloc_ptr = raw_ptr + len(raw)
    sym_ptr = reloc_ptr + 10 * len(relocs)
    coff = struct.pack("<HHIIIHH", 0x8664, n_sections, 0, sym_ptr, 1, 0, 0)
    sect = struct.pack("<8sIIIIIIHHI", b".rsrc", 0, 0, len(raw), raw_ptr, reloc_ptr, 0,
                       len(relocs), 0, 0x40000040)
    rel = b"".join(struct.pack("<IIH", va, 0, 3) for va in relocs)  # IMAGE_REL_AMD64_ADDR32NB -> symbol 0
    sym = struct.pack("<8sIhHBB", b".rsrc", 0, 1, 0, 3, 0)
    strtab = struct.pack("<I", 4)
    with open(path, "wb") as f:
        f.write(coff + sect + raw + rel + sym + strtab)


def android_foreground():
    """White clipboard with see-through arrows on a transparent 108dp canvas."""
    big = draw()
    px = big.load()
    g = GREEN
    fg = Image.new("RGBA", big.size, (0, 0, 0, 0))
    fpx = fg.load()
    for y in range(big.size[1]):
        for x in range(big.size[0]):
            r, gg, b, a = px[x, y]
            if a and r > 200 and gg > 200 and b > 200:
                fpx[x, y] = (255, 255, 255, 255)
    box = fg.getbbox()
    fg = fg.crop(box)
    canvas = Image.new("RGBA", (432, 432), (0, 0, 0, 0))
    target = 232
    scale = target / max(fg.size)
    fg = fg.resize((round(fg.size[0] * scale), round(fg.size[1] * scale)), Image.LANCZOS)
    canvas.paste(fg, ((432 - fg.size[0]) // 2, (432 - fg.size[1]) // 2), fg)
    out = os.path.join(ROOT, "android", "app", "src", "main", "res", "drawable-nodpi")
    os.makedirs(out, exist_ok=True)
    canvas.save(os.path.join(out, "ic_launcher_fg.png"))


if __name__ == "__main__":
    # android_foreground()  # phone keeps the original plain clipboard icon
    big = draw()
    images = build_images(big)
    write_syso(images, os.path.join(ROOT, "pc", "rsrc_windows_amd64.syso"))
    write_ico(images, os.path.join(ROOT, "tools", "clipbridge.ico"))
    big.resize((256, 256), Image.LANCZOS).save(os.path.join(ROOT, "pc", "icon.png"))
    big.resize((512, 512), Image.LANCZOS).save(os.path.join(ROOT, "tools", "icon-512.png"))
    print("ok")
