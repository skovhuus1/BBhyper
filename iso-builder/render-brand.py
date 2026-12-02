#!/usr/bin/env python3
import sys
from pathlib import Path

from PIL import Image, ImageDraw, ImageFont


BACKGROUND = "#111927"
INK = "#f3f6fa"
MUTED = "#a9b8cb"
ACCENT = "#ff9a65"
FONTS = Path("/usr/share/fonts/truetype/dejavu")


def font(size, bold=False):
    family = "DejaVuSans-Bold.ttf" if bold else "DejaVuSans.ttf"
    return ImageFont.truetype(str(FONTS / family), size)


def wordmark(canvas, x, y, scale):
    draw = ImageDraw.Draw(canvas)
    mark = [(x + int(dx * scale), y + int(dy * scale))
            for dx, dy in [(7, 0), (50, 0), (42, 42), (0, 42)]]
    draw.polygon(mark, fill=ACCENT)
    for offset, width in [(12, 24), (25, 16)]:
        draw.rounded_rectangle(
            (x + 12 * scale, y + offset * scale,
             x + (12 + width) * scale, y + (offset + 5) * scale),
            radius=scale, fill=BACKGROUND,
        )
    draw.text((x + 64 * scale, y + 20 * scale), "BBHyper",
              fill=INK, font=font(round(38 * scale), bold=True), anchor="lm")


def background(width, height, version):
    canvas = Image.new("RGB", (width, height), BACKGROUND)
    draw = ImageDraw.Draw(canvas)
    draw.rectangle((0, 0, width - 1, 4), fill=ACCENT)
    draw.rectangle((0, int(height * .81), width - 1, height - 1), fill="#0c121d")
    margin = round(width * .102)
    wordmark(canvas, margin, round(height * .11), width / 640)
    draw.text((margin, round(height * .285)), f"Install or recover  ·  {version}",
              fill=MUTED, font=font(round(width * .027)))
    draw.line((margin, round(height * .37), width - margin, round(height * .37)),
              fill="#314056", width=1)
    return canvas


def save_assets(destination, version):
    destination.mkdir(parents=True, exist_ok=True)
    for filename, dimensions in [("bios.png", (640, 480)), ("uefi.png", (800, 600))]:
        background(*dimensions, version).save(destination / filename)

    logo = Image.new("RGBA", (420, 72))
    wordmark(logo, 2, 4, 1.5)
    logo.save(destination / "wordmark.png")


if __name__ == "__main__":
    save_assets(Path(sys.argv[1]), sys.argv[2])
