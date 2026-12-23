#!/usr/bin/env python3
"""Offline deterministic VSIX packaging, no marketplace account / npm / vsce required."""
import argparse
import json
import pathlib
import zipfile
import xml.etree.ElementTree as ET

ROOT = pathlib.Path(__file__).resolve().parents[2]
EXT = ROOT / 'ndk/vscode/extension'
FILES = ('package.json', 'README.md', 'README.de.md', 'README.zh-CN.md', 'extension.js')


def payload():
    manifest=json.loads((EXT/'package.json').read_text())
    for p in FILES:
        if not (EXT/p).is_file():
            raise ValueError(f'missing extension file {p}')
    if manifest['version'] != '1.0.15' or manifest['main'] != './extension.js':
        raise ValueError('unexpected extension version or entry point')
    namespace='http://schemas.microsoft.com/developer/vsx-schema/2011'
    pkg=ET.Element('PackageManifest', {'Version':'2.0.0', 'xmlns':namespace})
    meta=ET.SubElement(pkg,'Metadata')
    ET.SubElement(meta,'Identity', {'Id':manifest['name'], 'Version':manifest['version'], 'Publisher':manifest['publisher'], 'Language':'en-US'})
    ET.SubElement(meta,'DisplayName').text=manifest['displayName']
    ET.SubElement(meta,'Description', {'{http://www.w3.org/XML/1998/namespace}space':'preserve'}).text=manifest['description']
    ET.SubElement(meta,'Categories').text='Other'
    installation=ET.SubElement(pkg,'Installation')
    ET.SubElement(installation,'InstallationTarget', {'Id':'Microsoft.VisualStudio.Code', 'Version':'[1.85.0,)'})
    ET.SubElement(pkg,'Dependencies')
    assets=ET.SubElement(pkg,'Assets')
    ET.SubElement(assets,'Asset', {'Type':'Microsoft.VisualStudio.Code.Manifest','Path':'extension/package.json','Addressable':'true'})
    ET.SubElement(assets,'Asset', {'Type':'Microsoft.VisualStudio.Services.Content.Details','Path':'extension/README.md','Addressable':'true'})
    content_types=b'''<?xml version="1.0" encoding="utf-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="json" ContentType="application/json"/><Default Extension="js" ContentType="application/javascript"/><Default Extension="md" ContentType="text/markdown"/><Default Extension="xml" ContentType="text/xml"/><Default Extension="vsixmanifest" ContentType="text/xml"/></Types>'''
    return {'[Content_Types].xml': content_types,
            'extension.vsixmanifest': ET.tostring(pkg, encoding='utf-8', xml_declaration=True),
            **{'extension/'+p: (EXT/p).read_bytes() for p in FILES}}


def build(out):
    out.parent.mkdir(parents=True, exist_ok=True)
    with zipfile.ZipFile(out,'w',compression=zipfile.ZIP_DEFLATED,compresslevel=9) as z:
        for name,content in sorted(payload().items()):
            zi=zipfile.ZipInfo(name,(2020,1,1,0,0,0))
            zi.compress_type=zipfile.ZIP_DEFLATED
            zi.external_attr=0o100644<<16
            z.writestr(zi,content)
    with zipfile.ZipFile(out) as z:
        if z.testzip() is not None or not z.read('extension/package.json'):
            raise ValueError('VSIX integrity verification failed')
    print('VSIX created',out)

if __name__ == '__main__':
    p=argparse.ArgumentParser()
    p.add_argument('--output',type=pathlib.Path,default=ROOT/'dist/ndk/Nelvi-NDK-1.0.15.vsix')
    args=p.parse_args()
    build(args.output)
