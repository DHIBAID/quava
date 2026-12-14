"""Builds every Quava icon from one geometry: the Q-duck on a 256-unit tile.

Dark theme: yellow duck on the warm dark tile. Light theme: dark duck on the
yellow tile, its orange beak outlined so it separates from the yellow.
The one-colour version cuts a gap around the beak instead.

Run from the repository root (needs rsvg-convert):
    python3 docs/media/make_icons.py .
"""
import os, subprocess, sys

ROOT = sys.argv[1]
YELLOW, ORANGE, DARK = '#FFD84D', '#F4A259', '#1F1E19'

# Geometry, in a 256x256 tile.
RING_CX, RING_CY, RING_R, RING_W = 116, 128, 62, 30
EYE_CX, EYE_CY, EYE_R = 128, 110, 13
BEAK = (160, 138, 224, 168)            # x0, y0, x1, y1; fully rounded ends
TILE_RX = 56

def pill(x0, y0, x1, y1, grow=0, ccw=False):
    x0, y0, x1, y1 = x0 - grow, y0 - grow, x1 + grow, y1 + grow
    r = (y1 - y0) / 2
    if not ccw:
        return (f'M{x0 + r},{y0} H{x1 - r} A{r},{r} 0 0 1 {x1 - r},{y1} '
                f'H{x0 + r} A{r},{r} 0 0 1 {x0 + r},{y0} Z')
    return (f'M{x0 + r},{y0} A{r},{r} 0 0 0 {x0 + r},{y1} H{x1 - r} '
            f'A{r},{r} 0 0 0 {x1 - r},{y0} H{x0 + r} Z')

def circle(cx, cy, r):
    return f'M{cx - r},{cy} A{r},{r} 0 1 0 {cx + r},{cy} A{r},{r} 0 1 0 {cx - r},{cy} Z'

RING = circle(RING_CX, RING_CY, RING_R)
EYE = circle(EYE_CX, EYE_CY, EYE_R)

# ---- SVG ------------------------------------------------------------------

def svg_duck(ring, beak, outline=None, gap=False, tile=None, tile_shape='square'):
    parts = []
    if tile:
        parts.append(f'<rect width="256" height="256" rx="{TILE_RX if tile_shape == "square" else 128}" fill="{tile}"/>')
    if gap:
        # One colour: a cut-out around the beak keeps it apart from the ring.
        parts.append('<defs><mask id="gap" maskUnits="userSpaceOnUse" x="0" y="0" width="256" height="256"><rect width="256" height="256" fill="#fff"/>'
                     f'<path d="{pill(*BEAK, grow=7)}" fill="#000"/></mask></defs>')
        parts.append(f'<g mask="url(#gap)"><path d="{RING}" fill="none" stroke="{ring}" stroke-width="{RING_W}"/>'
                     f'<path d="{EYE}" fill="{ring}"/></g>')
    else:
        parts.append(f'<path d="{RING}" fill="none" stroke="{ring}" stroke-width="{RING_W}"/>')
        parts.append(f'<path d="{EYE}" fill="{ring}"/>')
    if outline:
        parts.append(f'<path d="{pill(*BEAK, grow=5)}" fill="{outline}"/>')
    parts.append(f'<path d="{pill(*BEAK)}" fill="{beak}"/>')
    return '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 256 256">' + ''.join(parts) + '</svg>\n'

DARK_SVG = svg_duck(YELLOW, ORANGE, tile=DARK)
LIGHT_SVG = svg_duck(DARK, ORANGE, outline=DARK, tile=YELLOW)
MONO_SVG = svg_duck('#000', '#000', gap=True)

def write(path, text):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    open(path, 'w').write(text)

def render(svg_text, out, size):
    os.makedirs(os.path.dirname(out), exist_ok=True)
    subprocess.run(['rsvg-convert', '-w', str(size), '-h', str(size), '-o', out],
                   input=svg_text.encode(), check=True)

write(f'{ROOT}/docs/media/icon-dark.svg', DARK_SVG)
write(f'{ROOT}/docs/media/icon-light.svg', LIGHT_SVG)
write(f'{ROOT}/docs/media/icon-mono.svg', MONO_SVG)

# ---- Linux: one icon, the dark-theme one (GNOME and KDE don't switch by theme).
# The SVG is what the desktop shows at every size; the PNG is the fallback.

write(f'{ROOT}/linux/res/io.quava.Desktop.svg', DARK_SVG)
render(DARK_SVG, f'{ROOT}/linux/res/icon.png', 192)

# ---- Android ---------------------------------------------------------------
RES = f'{ROOT}/android/app/src/main/res'

# Adaptive icons draw on a 108dp canvas and show at most the middle 72dp;
# everything important must sit inside the central 66dp circle.
S = 0.285
CX, CY = 132, 128   # centre of the duck's bounding box
TX, TY = 54 - CX * S, 54 - CY * S

def vd_group(paths, scale=S, tx=TX, ty=TY, clip=None):
    clip_xml = f'<clip-path android:pathData="{clip}"/>' if clip else ''
    return (f'<group android:scaleX="{scale}" android:scaleY="{scale}" '
            f'android:translateX="{tx:.2f}" android:translateY="{ty:.2f}">{clip_xml}{paths}</group>')

def vd(body, size_dp=108, viewport=108, tint=None):
    tint_attr = f' android:tint="{tint}"' if tint else ''
    return ('<?xml version="1.0" encoding="utf-8"?>\n'
            '<vector xmlns:android="http://schemas.android.com/apk/res/android"\n'
            f'    android:width="{size_dp}dp" android:height="{size_dp}dp"\n'
            f'    android:viewportWidth="{viewport}" android:viewportHeight="{viewport}"{tint_attr}>\n'
            f'    {body}\n</vector>\n')

def ring_path(color):
    return (f'<path android:pathData="{RING}" android:strokeColor="{color}" '
            f'android:strokeWidth="{RING_W}" android:fillColor="#00000000"/>')

def fill_path(d, color):
    return f'<path android:pathData="{d}" android:fillColor="{color}"/>'

def foreground(ring, beak, outline=None):
    body = ring_path(ring) + fill_path(EYE, ring)
    if outline:
        body += fill_path(pill(*BEAK, grow=5), outline)
    body += fill_path(pill(*BEAK), beak)
    return vd(vd_group(body))

# Clip that keeps everything except a gap around the beak: the canvas drawn
# clockwise with the widened beak counter-clockwise, so non-zero winding
# leaves a hole there.
GAP_CLIP = f'M-200,-200 H456 V456 H-200 Z {pill(*BEAK, grow=7, ccw=True)}'

def mono(color, scale=S, tx=TX, ty=TY, size_dp=108, viewport=108):
    inner = vd_group(ring_path(color) + fill_path(EYE, color), scale, tx, ty, clip=GAP_CLIP)
    beak = vd_group(fill_path(pill(*BEAK), color), scale, tx, ty)
    return vd(inner + beak, size_dp, viewport)

def background(color):
    return vd(f'<path android:pathData="M0,0h108v108h-108z" android:fillColor="{color}"/>')

# Light theme is the default; values-night style folders hold the dark theme.
write(f'{RES}/drawable/ic_launcher_background.xml', background(YELLOW))
write(f'{RES}/drawable/ic_launcher_foreground.xml', foreground(DARK, ORANGE, outline=DARK))
write(f'{RES}/drawable-night/ic_launcher_background.xml', background(DARK))
write(f'{RES}/drawable-night/ic_launcher_foreground.xml', foreground(YELLOW, ORANGE))
write(f'{RES}/drawable/ic_launcher_monochrome.xml', mono('#FF000000'))

ADAPTIVE = ('<?xml version="1.0" encoding="utf-8"?>\n'
            '<adaptive-icon xmlns:android="http://schemas.android.com/apk/res/android">\n'
            '    <background android:drawable="@drawable/ic_launcher_background"/>\n'
            '    <foreground android:drawable="@drawable/ic_launcher_foreground"/>\n'
            '    <monochrome android:drawable="@drawable/ic_launcher_monochrome"/>\n'
            '</adaptive-icon>\n')
write(f'{RES}/mipmap-anydpi-v26/ic_launcher.xml', ADAPTIVE)
write(f'{RES}/mipmap-anydpi-v26/ic_launcher_round.xml', ADAPTIVE)

# Status-bar icon for Quava's own notifications: white on transparent, 24dp.
NS = 20 / 196   # the duck is about 196 units wide; fit it in 20 of 24dp
write(f'{RES}/drawable/ic_stat_quava.xml',
      mono('#FFFFFFFF', NS, 12 - CX * NS, 12 - CY * NS, size_dp=24, viewport=24))

# Android 7.x has no adaptive icons: plain PNGs, light theme.
ROUND_LIGHT = svg_duck(DARK, ORANGE, outline=DARK, tile=YELLOW, tile_shape='round')
for folder, px in [('mdpi', 48), ('hdpi', 72), ('xhdpi', 96), ('xxhdpi', 144), ('xxxhdpi', 192)]:
    for ext in ('png', 'webp'):
        for name in ('ic_launcher', 'ic_launcher_round'):
            p = f'{RES}/mipmap-{folder}/{name}.{ext}'
            if os.path.exists(p) and ext == 'webp':
                os.remove(p)
    render(LIGHT_SVG, f'{RES}/mipmap-{folder}/ic_launcher.png', px)
    render(ROUND_LIGHT, f'{RES}/mipmap-{folder}/ic_launcher_round.png', px)
print('done')
