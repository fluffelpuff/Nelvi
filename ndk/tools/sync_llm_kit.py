#!/usr/bin/env python3
"""Synchronize NDK-embedded LLM reference snapshots with public Nelvi 1.0.0 docs.

Only standard-library Python; no network, Docker, Node or running Nelvi OS.
'--check' enforces byte-for-byte parity without writing files.
"""
from __future__ import annotations

import argparse
import pathlib
import re
import sys

ROOT = pathlib.Path(__file__).resolve().parents[2]
TARGET = ROOT / 'ndk/internal/llmkit/content'
DOCUMENTS = (
    'README.md', 'WORKSPACE.md', 'TECHNICAL-SPECIFICATIONS.md', 'NAR.md', 'NEXA.md',
    'APP-API.md', 'ORGANIZATIONS.md', 'PERMISSIONS.md',
    'DEVELOPMENT.md', 'DESKTOP-UX.md', 'SECURITY.md',
)
SDK = ('nexa/nelvi.nxsh', 'nexa/nelvi-ui.nxsh', 'nexa/nelvi-lib.nxsh')
NDK_REFERENCES = ('NEXA_COMPONENTS.md', 'NEXA_API.md')
INTERNAL_VERSION = re.compile(r'\bRC\s*[-_.]?\s*\d+(?:[.-]\d+)*\b|1\.0\.0\s*[-.]\s*rc', re.I)


def sources():
    outputs = {}
    for filename in DOCUMENTS:
        outputs[f'docs/{filename}'] = (ROOT / 'docs/public' / filename).read_bytes()
    for filename in SDK:
        outputs[f'sdk/{filename}'] = (ROOT / 'src/sdk' / filename).read_bytes()
    for filename in NDK_REFERENCES:
        outputs[f'references/{filename}'] = (ROOT / 'ndk' / filename).read_bytes()
    parts = [
        '# Nelvi 1.0.0 — Full LLM Context\n',
        'Generated from canonical Nelvi 1.0.0 technical documentation. '\
        'Read `AI_INSTRUCTIONS.md` for binding rules; this combined file is a convenience copy, '\
        'not a separate API authority.\n',
    ]
    for filename in DOCUMENTS:
        parts.append(f'\n---\n\n<!-- SOURCE: docs/{filename} -->\n\n')
        parts.append(outputs[f'docs/{filename}'].decode('utf-8').rstrip() + '\n')
    for filename in NDK_REFERENCES:
        parts.append(f'\n---\n\n<!-- SOURCE: references/{filename} -->\n\n')
        parts.append(outputs[f'references/{filename}'].decode('utf-8').rstrip() + '\n')
    outputs['FULL_LLM_CONTEXT.md'] = '\n'.join(parts).encode('utf-8')
    return outputs


def check(check_only: bool):
    expected = sources()
    for rel, body in expected.items():
        if INTERNAL_VERSION.search(body.decode('utf-8')):
            raise ValueError('internal development identifier found in public source: ' + rel)
        path = TARGET / rel
        if check_only:
            if not path.is_file() or path.read_bytes() != body:
                raise ValueError('LLM kit reference drift: ' + str(path.relative_to(ROOT)))
        else:
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_bytes(body)
    existing = {str(p.relative_to(TARGET)) for base in ('docs', 'sdk', 'references')
                for p in (TARGET / base).rglob('*') if p.is_file()}
    extra = existing - set(expected)
    if extra:
        raise ValueError('unexpected LLM kit reference files: ' + ', '.join(sorted(extra)))
    for path in TARGET.rglob('*'):
        if not path.is_file() or '/dist/' in str(path):
            continue
        if INTERNAL_VERSION.search(path.read_text('utf-8')):
            raise ValueError('internal development version in bundled LLM kit: ' + str(path))
    print(f'OK Nelvi 1.0.0 LLM kit source parity: {len(DOCUMENTS)} public docs, '
          f'{len(SDK)} SDK declarations, {len(NDK_REFERENCES)} English NDK references, full generated context, no internal release names')


def main():
    parser = argparse.ArgumentParser()
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument('--write', action='store_true')
    mode.add_argument('--check', action='store_true')
    args = parser.parse_args()
    try:
        check(args.check)
    except (ValueError, OSError) as error:
        sys.exit(f'FAIL Nelvi LLM kit contract: {error}')


if __name__ == '__main__':
    main()
