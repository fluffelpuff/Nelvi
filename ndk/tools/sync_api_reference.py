#!/usr/bin/env python3
"""Generate the English Nexa references and the offline compatibility contract.

Sources: src/sdk/nexa/*.nxsh, the function map of the Workspace and the Core
method registry. '--check' compares without writing.
"""
import argparse
import json
import pathlib
import re
import sys

ROOT = pathlib.Path(__file__).resolve().parents[2]
SDK = ROOT / 'src/sdk/nexa'
FUNCTION_MAP = ROOT / 'src/frontend/src/app/apps/nexa/nelvi-nexa-api.generated.ts'
REGISTRY = ROOT / 'src/backend/internal/server/method_registry.go'


def core_methods():
    source = REGISTRY.read_text('utf-8')
    start = source.index('definitions := []coreMethodDefinition{')
    methods = {}
    for name, body in re.findall(r'\{Name:\s*"([^"]+)"([^\n]*)\},', source[start:source.index('\n\t}', start)]):
        permissions = re.search(r'Permissions:\s*\[\]string\{([^}]*)\}', body)
        methods[name] = {
            'appCallable': bool(re.search(r'\bAppCallable:\s*true\b', body)),
            'dynamic': bool(re.search(r'\bDynamic:\s*true\b', body)),
            'permissions': re.findall(r'"([^"]+)"', permissions.group(1)) if permissions else [],
        }
    return methods


def functions():
    """Host functions that call the Core, by name without the `nelvi::` prefix."""
    methods = core_methods()
    result = {}
    for name, method in re.findall(r"^  'nelvi::(\w+)': \{ method: '([^']+)'", FUNCTION_MAP.read_text('utf-8'), re.M):
        if method not in methods:
            raise ValueError(f'nelvi::{name} maps to the unknown Core method {method}')
        # The same call, answering an error instead of stopping the program.
        for variant in (name, 'Try' + name):
            result[variant] = {'method': method, **methods[method]}
    if len(result) < 100:
        raise ValueError('function map parsing incomplete')
    return result


# English is the primary documentation language; German and Simplified Chinese
# are generated from the same declarations with translated text.
TEXT = {
    'en': {
        'api_title': '# Nelvi NDK — Nexa host functions',
        'api_intro': 'Functions and events that Nelvi gives a Nexa program. The declarations, including all structs, are in `sdk/nexa/nelvi.nxsh`; '
                     'every project created with `ndk create` contains them. The Nexa language itself is documented by Nexa.',
        'core_title': '## Core functions',
        'core_intro': 'Each function calls one Core API method. The Core authenticates and authorizes every call; the permissions below must be declared in `app.json` and granted to the user. '
                      'A call without `Try` stops the handler with an error; `nelvi::Try…` returns the error as second value.',
        'core_head': '| Function | Core method | Permissions |',
        'dynamic': ' (plus a check of the addressed resource)',
        'not_callable': 'not callable from applications',
        'shell_title': '## Window and Shell functions',
        'shell_intro': 'These functions act on the window of the program and need no Core permission unless the file functions are used (`nelvi.files.use`).',
        'events_title': '## Events',
        'events_intro': 'Receive an event with the tag `<hostEvent name="Name" on:raised={handler} />`, using the name without `nelvi::`.',
        'comp_title': '# Nelvi NDK — Nexa components',
        'comp_intro': 'Tags that Nelvi draws for a Nexa program (`sdk/nexa/nelvi-ui.nxsh`). They are the only visual elements of an application; '
                      'HTML, style sheets and DOM access are not available. A tag must name all its properties.',
        'comp_lists': 'Lists of values are passed as text with one entry per line. `<field>` accepts `bind:value`, `<checkbox>` accepts `bind:checked`.',
        'comp_head': '| Tag | Properties | Slots | Events |',
    },
    'de': {
        'api_title': '# Nelvi NDK — Nexa-Host-Funktionen',
        'api_intro': 'Funktionen und Ereignisse, die Nelvi einem Nexa-Programm bereitstellt. Die Deklarationen einschließlich aller Strukturen stehen in `sdk/nexa/nelvi.nxsh`; '
                     'jedes mit `ndk create` angelegte Projekt enthält sie. Die Sprache Nexa selbst dokumentiert Nexa.',
        'core_title': '## Core-Funktionen',
        'core_intro': 'Jede Funktion ruft eine Methode der Core-API auf. Der Core authentifiziert und autorisiert jeden Aufruf; die unten genannten Berechtigungen müssen in `app.json` deklariert und dem Benutzer gewährt sein. '
                      'Ein Aufruf ohne `Try` beendet den Handler mit einem Fehler; `nelvi::Try…` liefert den Fehler als zweiten Wert.',
        'core_head': '| Funktion | Core-Methode | Berechtigungen |',
        'dynamic': ' (zusätzlich Prüfung der angesprochenen Ressource)',
        'not_callable': 'nicht aus Anwendungen aufrufbar',
        'shell_title': '## Fenster- und Shell-Funktionen',
        'shell_intro': 'Diese Funktionen wirken auf das Fenster des Programms und benötigen keine Core-Berechtigung, außer die Dateifunktionen werden verwendet (`nelvi.files.use`).',
        'events_title': '## Ereignisse',
        'events_intro': 'Ein Ereignis wird mit dem Tag `<hostEvent name="Name" on:raised={handler} />` empfangen, wobei der Name ohne `nelvi::` angegeben wird.',
        'comp_title': '# Nelvi NDK — Nexa-Komponenten',
        'comp_intro': 'Tags, die Nelvi für ein Nexa-Programm zeichnet (`sdk/nexa/nelvi-ui.nxsh`). Sie sind die einzigen sichtbaren Elemente einer Anwendung; '
                      'HTML, Stylesheets und DOM-Zugriff stehen nicht zur Verfügung. Ein Tag muss alle seine Eigenschaften angeben.',
        'comp_lists': 'Wertelisten werden als Text mit einem Eintrag pro Zeile übergeben. `<field>` akzeptiert `bind:value`, `<checkbox>` akzeptiert `bind:checked`.',
        'comp_head': '| Tag | Eigenschaften | Slots | Ereignisse |',
    },
    'zh-CN': {
        'api_title': '# Nelvi NDK — Nexa 宿主函数',
        'api_intro': 'Nelvi 为 Nexa 程序提供的函数和事件。包括所有结构体在内的声明位于 `sdk/nexa/nelvi.nxsh` 中；'
                     '每个用 `ndk create` 创建的项目都包含这些声明。Nexa 语言本身由 Nexa 提供文档。',
        'core_title': '## Core 函数',
        'core_intro': '每个函数调用一个 Core API 方法。Core 会对每次调用进行身份认证和授权；下列权限必须在 `app.json` 中声明并授予用户。'
                      '不带 `Try` 的调用会以错误终止处理程序；`nelvi::Try…` 则将错误作为第二个返回值。',
        'core_head': '| 函数 | Core 方法 | 权限 |',
        'dynamic': '（另外检查所访问的资源）',
        'not_callable': '不能从应用中调用',
        'shell_title': '## 窗口与 Shell 函数',
        'shell_intro': '这些函数作用于程序的窗口，除非使用文件函数（`nelvi.files.use`），否则不需要任何 Core 权限。',
        'events_title': '## 事件',
        'events_intro': '使用标签 `<hostEvent name="Name" on:raised={handler} />` 接收事件，名称不带 `nelvi::`。',
        'comp_title': '# Nelvi NDK — Nexa 组件',
        'comp_intro': 'Nelvi 为 Nexa 程序绘制的标签（`sdk/nexa/nelvi-ui.nxsh`）。它们是应用唯一的可视元素；'
                      '不提供 HTML、样式表和 DOM 访问。标签必须写明其全部属性。',
        'comp_lists': '值列表以文本形式传递，每行一个条目。`<field>` 接受 `bind:value`，`<checkbox>` 接受 `bind:checked`。',
        'comp_head': '| 标签 | 属性 | 插槽 | 事件 |',
    },
}
SUFFIX = {'en': '', 'de': '.de', 'zh-CN': '.zh-CN'}


def language_bar(base, lang):
    labels = [('en', 'English'), ('de', 'Deutsch'), ('zh-CN', '简体中文')]
    return ' · '.join(f'**{label}**' if code == lang else f'[{label}]({base}{SUFFIX[code]}.md)' for code, label in labels)


def api_reference(calls, lang):
    t = TEXT[lang]
    source = (SDK / 'nelvi.nxsh').read_text('utf-8')
    declared = re.findall(r'^\tfunction nelvi::(\w+)(\([^\n]*)$', source, re.M)
    events = re.findall(r'^\tevent (nelvi::\w+\([^\n]*\))$', source, re.M)
    names = {name for name, _ in declared}
    core = [(name, signature) for name, signature in declared if name in calls and not (name.startswith('Try') and name[3:] in names)]
    shell = [(name, signature) for name, signature in declared if name not in calls]
    lines = [
        language_bar('NEXA_API', lang), '',
        t['api_title'], '',
        '<!-- Generated by ndk/tools/sync_api_reference.py -->', '',
        t['api_intro'], '',
        t['core_title'], '',
        t['core_intro'], '',
        t['core_head'], '| --- | --- | --- |',
    ]
    for name, signature in core:
        call = calls[name]
        rights = ', '.join(f'`{p}`' for p in call['permissions']) or '—'
        if call['dynamic']:
            rights += t['dynamic']
        if not call['appCallable']:
            rights = t['not_callable']
        lines.append(f'| `{name}{signature}` | `{call["method"]}` | {rights} |')
    lines += ['', t['shell_title'], '', t['shell_intro'], '']
    lines += [f'- `{name}{signature}`' for name, signature in shell]
    lines += ['', t['events_title'], '', t['events_intro'], '']
    lines += [f'- `{event}`' for event in events]
    return '\n'.join(lines) + '\n'


def component_reference(lang):
    t = TEXT[lang]
    source = (SDK / 'nelvi-ui.nxsh').read_text('utf-8')
    lines = [language_bar('NEXA_COMPONENTS', lang), '', t['comp_title'], '', '<!-- Generated by ndk/tools/sync_api_reference.py -->', '',
             t['comp_intro'], '', t['comp_lists'], '',
             t['comp_head'], '| --- | --- | --- | --- |']
    found = re.findall(r'^\tcomponent (\w+)\(([^)]*)\) \{(\}|.*?^\t\})', source, re.M | re.S)
    if len(found) != len(re.findall(r'^\tcomponent ', source, re.M)):
        raise ValueError('component declarations not fully parsed')
    for name, properties, body in found:
        cells = [[p.strip() for p in properties.split(',') if p.strip()], re.findall(r'slot (\w+);', body), re.findall(r'event (\w+\([^)]*\));', body)]
        lines.append(f'| `<{name}>` | ' + ' | '.join(', '.join(f'`{c}`' for c in cell) or '—' for cell in cells) + ' |')
    return '\n'.join(lines) + '\n'


def main():
    parser = argparse.ArgumentParser()
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument('--write', action='store_true')
    mode.add_argument('--check', action='store_true')
    args = parser.parse_args()
    calls = functions()
    outputs = {
        **{f'ndk/NEXA_API{SUFFIX[lang]}.md': api_reference(calls, lang) for lang in TEXT},
        **{f'ndk/NEXA_COMPONENTS{SUFFIX[lang]}.md': component_reference(lang) for lang in TEXT},
        'ndk/internal/compatibility/contracts/functions.json': json.dumps(dict(sorted(calls.items())), indent=1) + '\n',
    }
    for relative, content in outputs.items():
        path = ROOT / relative
        if args.write:
            path.write_text(content, 'utf-8')
        elif not path.is_file() or path.read_text('utf-8') != content:
            sys.exit(f'FAIL {relative} is stale (run python3 ndk/tools/sync_api_reference.py --write)')
    print(f'OK NDK Nexa references and compatibility contract: {len(calls)} Core functions')


if __name__ == '__main__':
    main()
