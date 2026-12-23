#!/usr/bin/env python3
"""Regenerate baseline vector-art compositions for responsive Nelvi wallpapers.

This is an AUTHORING tool (not run during production builds). It creates wider
or narrower artboards from the SVG scene geometry, while counter-scaling round
objects so that the moon, sun, stars and flowers keep their true proportions.
Review and tune scene elements individually after a regeneration. No remote
SVG references, browser scripting or raster copies are involved.
"""
from pathlib import Path
import xml.etree.ElementTree as ET

BASE = Path(__file__).resolve().parents[1] / 'frontend' / 'public' / 'wallpaper-collection'
NS = 'http://www.w3.org/2000/svg'
ET.register_namespace('', NS)
q = lambda tag: '{' + NS + '}' + tag
VIEW_W, VIEW_H = 3840, 2160
VARIANTS = {'ultrawide':5160, 'superwide':7680, 'landscape':2880, 'square':2160, 'portrait':1620, 'tall':1215}


def generate(src: Path, width: int, variant: str) -> bytes:
    root = ET.fromstring(src.read_bytes())
    ratio = width / VIEW_W
    root.set('width', str(width))
    root.set('height', str(VIEW_H))
    root.set('viewBox', f'0 0 {width} {VIEW_H}')
    root.set('preserveAspectRatio', 'xMidYMid slice')
    title = root.find(q('title'))
    if title is not None:
        title.text = (title.text or '') + ' (' + variant + ')'
    paint = [e for e in list(root) if e.tag not in (q('title'), q('desc'), q('defs'))]
    for element in paint:
        root.remove(element)
    group = ET.SubElement(root, q('g'), {'transform': f'scale({ratio:.12g} 1)'})
    group.extend(paint)
    for element in group.iter():
        if element.tag not in (q('circle'), q('ellipse')):
            continue
        try:
            cx = float(element.get('cx', ''))
        except ValueError:
            continue
        counter = f'translate({cx:.12g} 0) scale({1/ratio:.12g} 1) translate({-cx:.12g} 0)'
        previous = element.get('transform')
        element.set('transform', f'{previous} {counter}' if previous else counter)
    return b'<?xml version="1.0" encoding="UTF-8"?>\n' + ET.tostring(root, encoding='utf-8')


def main():
    count = 0
    originals = 0
    for source in sorted(BASE.glob('[0-9][0-9]-*.svg')):
        if '--' in source.stem:
            continue
        originals += 1
        for variant, width in VARIANTS.items():
            target = source.with_name(source.stem + '--' + variant + '.svg')
            target.write_bytes(generate(source, width, variant))
            count += 1
    print(f'Generated {count} compositions for {originals} curated wallpapers')

if __name__ == '__main__':
    main()
