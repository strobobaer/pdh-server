"""Erzeugt die mitgelieferten PDF-Schriften (internal/modules/protocol/fonts) aus den offiziellen Dateien.

Quelle: https://github.com/google/fonts, ofl/inter (Stand dbfdcd6c) und ofl/roboto (Stand 1c627bfa), Lizenz OFL 1.1.
  Inter[opsz,wght].ttf  sha256 29160a80ff49ddcab2c97711247e08b1fab27a484a329ce8b813d820dc559031
  Roboto[wdth,wght].ttf sha256 d7598e12c5dbef095ff8272cfc55da0250bd07fbdecbac8a530b9b277872a134
Aufruf: pip install fonttools; python -I scripts/schriften-pdf.py Inter.ttf Roboto.ttf internal/modules/protocol/fonts

Je Schrift entstehen normal (400) und fett (700), beschränkt auf Latein mit Erweiterungen, Griechisch, Kyrillisch und
übliche Zeichen; ohne Ligaturen, Unterschneidung und Bildschirm-Anpassung, weil der PDF-Teil sie nicht nutzt.
"""
import os
import sys

from fontTools import subset
from fontTools.ttLib import TTFont
from fontTools.varLib.instancer import instantiateVariableFont

RANGES = [(0x20, 0x7E), (0xA0, 0x24F), (0x2C6, 0x2DD), (0x370, 0x3FF), (0x400, 0x45F), (0x490, 0x491), (0x4B0, 0x4B1),
          (0x1E80, 0x1E85), (0x1E9E, 0x1E9E), (0x2010, 0x2026), (0x2030, 0x203A), (0x2070, 0x208E), (0x20A0, 0x20BF),
          (0x2116, 0x2116), (0x2122, 0x2126), (0x2153, 0x215E), (0x2190, 0x2199), (0x2202, 0x2265), (0x25A0, 0x25CF),
          (0x2713, 0x2717)]

for path, fam in ((sys.argv[1], "Inter"), (sys.argv[2], "Roboto")):
    for weight, style in ((400, "Regular"), (700, "Bold")):
        f = TTFont(path)
        axes = {a.axisTag: a.defaultValue for a in f["fvar"].axes}
        axes["wght"] = weight
        f = instantiateVariableFont(f, axes)
        o = subset.Options()
        o.hinting, o.notdef_outline, o.layout_features = False, True, []
        o.name_IDs = [0, 1, 2, 3, 4, 5, 6, 13, 14]
        o.drop_tables += ["GSUB", "GPOS", "GDEF", "STAT", "gasp", "MVAR", "HVAR", "avar", "meta", "DSIG"]
        s = subset.Subsetter(o)
        s.populate(unicodes=[c for a, b in RANGES for c in range(a, b + 1)])
        s.subset(f)
        n = f["name"]
        for i, v in ((1, fam), (2, style), (4, fam + " " + style), (6, fam + "-" + style)):
            n.setName(v, i, 3, 1, 0x409)
        f["OS/2"].usWeightClass = weight
        f.recalcTimestamp = False
        out = os.path.join(sys.argv[3], "%s-%s.ttf" % (fam.lower(), style.lower()))
        f.save(out)
        cmap = f.getBestCmap()
        need = "äöüßẞğĞıİşŞçășțĂȘȚâîѓќѕџљњјЃЌЅЏЉЊЈжшч€°²→≤≥–„“•✓"
        print(out, os.path.getsize(out), len(cmap), "fehlt:", [c for c in need if ord(c) not in cmap])
