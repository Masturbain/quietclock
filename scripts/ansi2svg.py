#!/usr/bin/env python3
"""Turn 256-color terminal output into a standalone SVG screenshot.

Box drawing, block and braille characters are drawn as shapes so the image
looks the same whatever fonts the viewer has.
"""
import re
import sys
import unicodedata
from html import escape

CW, CH, PAD = 9, 19, 16
BG, FG = "#0f1117", "#d0d0d0"
BASE = ["#000000", "#cd3131", "#0dbc79", "#e5e510", "#2472c8", "#bc3fbc", "#11a8cd", "#e5e5e5",
        "#666666", "#f14c4c", "#23d18b", "#f5f543", "#3b8eea", "#d670d6", "#29b8db", "#ffffff"]


def color(n):
    if n < 16:
        return BASE[n]
    if n < 232:
        n -= 16
        step = [0, 95, 135, 175, 215, 255]
        return "#%02x%02x%02x" % (step[n // 36], step[n // 6 % 6], step[n % 6])
    v = 8 + (n - 232) * 10
    return "#%02x%02x%02x" % (v, v, v)


def parse(text):
    """Yield rows of (char, fg, bg, bold, underline) cells."""
    for line in text.split("\n"):
        fg, bg, bold, under, row = None, None, False, False, []
        for part in re.split(r"(\x1b\[[0-9;]*m)", line):
            m = re.fullmatch(r"\x1b\[([0-9;]*)m", part)
            if not m:
                for ch in part:
                    row.append((ch, fg, bg, bold, under))
                    if unicodedata.east_asian_width(ch) in "WF":
                        row.append(("", fg, bg, bold, under))
                continue
            codes = [int(c or 0) for c in m.group(1).split(";")]
            i = 0
            while i < len(codes):
                c = codes[i]
                if c == 0:
                    fg, bg, bold, under = None, None, False, False
                elif c == 1:
                    bold = True
                elif c == 4:
                    under = True
                elif c in (38, 48) and codes[i + 1] == 5:
                    if c == 38:
                        fg = color(codes[i + 2])
                    else:
                        bg = color(codes[i + 2])
                    i += 2
                elif 30 <= c <= 37:
                    fg = BASE[c - 30]
                elif 90 <= c <= 97:
                    fg = BASE[c - 82]
                elif 40 <= c <= 47:
                    bg = BASE[c - 40]
                elif 100 <= c <= 107:
                    bg = BASE[c - 92]
                i += 1
        yield row


def shape(ch, x, y, fill):
    """Return SVG for characters drawn as geometry, or None."""
    cx, cy, o = x + CW / 2, y + CH / 2, ord(ch)
    rect = lambda rx, ry, w, h, op=1: f'<rect x="{rx:g}" y="{ry:g}" width="{w:g}" height="{h:g}" fill="{fill}" opacity="{op}"/>'
    path = lambda d, w=1: f'<path d="{d}" stroke="{fill}" stroke-width="{w}" fill="none"/>'
    if 0x2800 <= o <= 0x28FF:
        bits = [(0, 0), (0, 1), (0, 2), (1, 0), (1, 1), (1, 2), (0, 3), (1, 3)]
        return "".join(f'<circle cx="{x + 2.4 + c * 4.3:g}" cy="{y + 2.6 + r * 4.6:g}" r="1.7" fill="{fill}"/>'
                       for i, (c, r) in enumerate(bits) if (o - 0x2800) >> i & 1)
    if ch == "─":
        return path(f"M{x} {cy}h{CW}")
    if ch == "│":
        return path(f"M{cx} {y}v{CH}")
    if ch == "┊":
        return f'<path d="M{cx} {y}v{CH}" stroke="{fill}" stroke-width="1" stroke-dasharray="2.4 2.35" fill="none"/>'
    corners = {"╭": (CW, cy, cx, CH), "╮": (0, cy, cx, CH), "╰": (CW, cy, cx, 0), "╯": (0, cy, cx, 0)}
    if ch in corners:
        hx, _, _, vy = corners[ch]
        ex, ey = x + hx, cy
        sx, sy = cx, y + vy
        return path(f"M{ex} {ey}Q{cx} {cy} {sx} {sy}")
    if ch == "━":
        return rect(x, cy - 1.5, CW, 3)
    if ch == "█":
        return rect(x, y + 4, CW, CH - 8)
    if ch in "▒░":
        return rect(x, y + 4, CW, CH - 8, 0.6 if ch == "▒" else 0.35)
    return None


def render(text):
    rows = list(parse(text.rstrip("\n")))
    w = max(len(r) for r in rows) * CW + PAD * 2
    h = len(rows) * CH + PAD * 2
    out = [f'<svg xmlns="http://www.w3.org/2000/svg" width="{w}" height="{h}" viewBox="0 0 {w} {h}" '
           'font-family="ui-monospace,SFMono-Regular,Menlo,Consolas,DejaVu Sans Mono,monospace" font-size="14">',
           f'<rect width="{w}" height="{h}" rx="10" fill="{BG}"/>']
    for r, row in enumerate(rows):
        y = PAD + r * CH
        for c, (ch, fg, bg, bold, under) in enumerate(row):
            x = PAD + c * CW
            if bg:
                out.append(f'<rect x="{x}" y="{y}" width="{CW + 0.5}" height="{CH}" fill="{bg}"/>')
            fill = fg or FG
            if under:
                out.append(f'<rect x="{x}" y="{y + CH - 2}" width="{CW}" height="1" fill="{fill}"/>')
            if ch in (" ", ""):
                continue
            drawn = shape(ch, x, y, fill)
            if drawn is None:
                weight = ' font-weight="bold"' if bold else ""
                drawn = f'<text x="{x + CW / 2:g}" y="{y + 14}" fill="{fill}" text-anchor="middle"{weight}>{escape(ch)}</text>'
            out.append(drawn)
    out.append("</svg>\n")
    return "\n".join(out)


if __name__ == "__main__":
    sys.stdout.write(render(open(sys.argv[1], encoding="utf-8").read()))
