import { NgTemplateOutlet } from '@angular/common';
import { ChangeDetectionStrategy, Component, computed, inject, input, output, signal } from '@angular/core';
import { NelviLocaleService } from '../../core/nelvi-locale.service';
import { composeNodeTree } from './nelvi-nexa-compose';
import { composeSafeImage, composeTokens } from './nelvi-compose-visual-policy';

/** One element of the page as the editor shows it. `index` is its position in the program's node list. */
interface ComposeVisualEntry {
  readonly index: number;
  readonly type: string;
  readonly text: string;
  readonly label: string;
  readonly alt: string;
  readonly src: string;
  readonly caption: string;
  readonly level: number;
  readonly columns: number;
  readonly grid: boolean;
  readonly container: boolean;
  /** Part of a linked building block: shown, not editable here. */
  readonly inert: boolean;
  /** Index behind the last element inside this one. */
  readonly end: number;
  readonly children: readonly ComposeVisualEntry[];
}

type Data = Record<string, unknown>;
const MAX_NODES = 384, MAX_DEPTH = 8, MAX_FRAGMENTS = 4;
const TEXT_TYPES: ReadonlySet<string> = new Set(['heading', 'text', 'button', 'link']);
const object = (value: unknown): Data => value && typeof value === 'object' && !Array.isArray(value) ? value as Data : {};
const list = (value: unknown): Data[] => Array.isArray(value) ? value.map(object) : [];
const text = (value: unknown, max = 4096): string => typeof value === 'string' ? value.slice(0, max) : '';
const parse = (json: string): unknown => { try { return JSON.parse(json); } catch { return null; } };
const hex = (value: unknown, fallback: string): string => typeof value === 'string' && /^#[0-9a-fA-F]{6}$/.test(value) ? value : fallback;
const integer = (value: unknown, fallback: number, min: number, max: number): number => typeof value === 'number' && Number.isInteger(value) && value >= min && value <= max ? value : fallback;
/** Nexa reserves the word `type`; the program's field is `type_`. */
const plain = (nodes: Data[]): Data[] => nodes.map(({ type_, ...node }) => ({ ...node, type: type_ }));

/**
 * The page surface of the Compose editor and its preview. It draws a private draft: links, forms, apps and
 * actions are shown and never run. Every change goes to the program as an event; the program owns the page.
 */
@Component({
  selector: 'nx-compose-visual', standalone: true, imports: [NgTemplateOutlet],
  templateUrl: './nelvi-compose-visual.component.html', styleUrl: './nelvi-compose-visual.component.scss',
  changeDetection: ChangeDetectionStrategy.OnPush,
})
export class NelviComposeVisualComponent {
  /** The program's page and building blocks as JSON text. */
  readonly document = input(''); readonly fragments = input('');
  readonly theme = input(''); readonly primary = input('');
  readonly device = input('desktop'); readonly selected = input(-1); readonly editable = input(false);
  readonly select = output<number>();
  readonly move = output<[number, number, string]>();
  readonly nudge = output<[number, string]>();
  readonly edit = output<[number, string]>();
  readonly image = output<number>();
  protected readonly editing = signal(-1);
  protected readonly dragging = signal<ComposeVisualEntry | null>(null);
  private draft = '';
  private readonly locale = inject(NelviLocaleService);
  protected readonly t = (key: string): string => this.locale.t(`composeCanvas.${key}`);

  protected readonly palette = computed(() => {
    const theme = object(parse(this.theme()));
    const tokens = composeTokens(theme['tokens']);
    return {
      accent: hex(theme['accent'], '#645ec1'), background: hex(theme['background'], '#ffffff'), text: hex(theme['text'], '#1b2430'),
      font: theme['font'] === 'serif' ? 'Georgia,"Times New Roman",serif' : theme['font'] === 'mono' ? 'ui-monospace,Menlo,Consolas,monospace' : 'system-ui,-apple-system,BlinkMacSystemFont,sans-serif',
      surface: hex(theme['surface'], '#f5f6f9'), corners: tokens.cornerStyle, spacing: tokens.sectionGap, collapse: tokens.gridCollapse,
    };
  });
  protected readonly button = computed(() => {
    const button = object(parse(this.primary()));
    return {
      background: hex(button['background'], '#2459b5'), foreground: hex(button['foreground'], '#ffffff'),
      radius: integer(button['radius'], 10, 0, 48), paddingX: integer(button['paddingX'], 22, 4, 64), paddingY: integer(button['paddingY'], 10, 4, 32),
      weight: integer(button['fontWeight'], 650, 400, 800),
    };
  });
  protected readonly entries = computed(() => {
    const page = object(parse(this.document()));
    const values = new Map(list(page['state_']).map(value => [value['key'], text(value['value'], 240)]));
    const blocks = new Map(list(parse(this.fragments())).map(block => [block['id'], composeNodeTree(plain(list(block['nodes'])))]));
    let count = 0, position = 0;
    const walk = (nodes: Data[], depth: number, inert: boolean, linked: number): ComposeVisualEntry[] => {
      const result: ComposeVisualEntry[] = [];
      for (const node of nodes) {
        const index = inert ? -1 : position++;
        if (depth >= MAX_DEPTH + MAX_FRAGMENTS || ++count > MAX_NODES) break;
        const type = text(node['type'], 48);
        const block = type === 'fragment' && linked < MAX_FRAGMENTS ? blocks.get(node['fragment']) : undefined;
        const children = block ? walk(block, depth + 1, true, linked + 1) : walk(list(node['children']), depth + 1, inert, linked);
        const columns = integer(node['columns'], 1, 1, 3);
        const collapse = text(node['collapse']) || this.palette().collapse;
        result.push({
          index, type, children, columns, inert, end: position,
          text: text(node['text']) || text(object(node['submissionForm'])['title'], 120) || text(object(node['publicCollection'])['title'], 120) || (values.get(node['stateKey']) ?? ''),
          label: text(node['label'], 120) || text(node['fragment'], 60), alt: text(node['alt'], 240), src: composeSafeImage(node['src']), caption: text(node['caption'], 240),
          level: integer(node['level'], 2, 1, 3),
          grid: columns > 1 && this.device() !== 'mobile' && !(this.device() === 'tablet' && collapse === 'tablet'),
          container: type === 'section' || type === 'container' || type === 'card' || type === 'form' || type === 'layout',
        });
      }
      return result;
    };
    return walk(composeNodeTree(plain(list(page['nodes']))), 0, false, 0);
  });

  protected canEditText(item: ComposeVisualEntry): boolean { return TEXT_TYPES.has(item.type); }
  protected canMoveInto(item: ComposeVisualEntry): boolean { return item.type === 'section' || item.type === 'container' || item.type === 'card' || (item.type === 'layout' && item.columns === 1); }
  protected choose(item: ComposeVisualEntry, event: Event): void {
    if (!this.editable() || item.inert) return;
    event.stopPropagation();
    this.select.emit(item.index);
  }
  protected keydown(event: KeyboardEvent, item: ComposeVisualEntry): void {
    if (!this.editable() || item.inert) return;
    if (event.key === 'Enter' || event.key === ' ') { event.preventDefault(); this.choose(item, event); }
    else if (event.altKey && (event.key === 'ArrowUp' || event.key === 'ArrowDown')) { event.preventDefault(); event.stopPropagation(); this.nudge.emit([item.index, event.key === 'ArrowUp' ? 'up' : 'down']); }
  }
  protected startEdit(item: ComposeVisualEntry, event: Event): void {
    event.stopPropagation();
    this.draft = item.type === 'heading' || item.type === 'text' ? item.text : item.label;
    this.editing.set(item.index);
  }
  protected readonly initialDraft = (): string => this.draft;
  protected setDraft(event: Event): void { this.draft = (event.target as HTMLTextAreaElement).value; }
  protected commit(item: ComposeVisualEntry, event: Event): void {
    event.preventDefault(); event.stopPropagation();
    this.editing.set(-1);
    this.edit.emit([item.index, this.draft]);
  }
  protected cancel(event: Event): void { event.stopPropagation(); this.editing.set(-1); }
  protected shift(item: ComposeVisualEntry, direction: 'up' | 'down', event: Event): void { event.stopPropagation(); this.nudge.emit([item.index, direction]); }
  protected chooseImage(item: ComposeVisualEntry, event: Event): void { event.stopPropagation(); this.image.emit(item.index); }

  protected startDrag(item: ComposeVisualEntry, event: DragEvent): void {
    if (!this.editable() || item.inert) return;
    event.stopPropagation();
    this.dragging.set(item);
    if (event.dataTransfer) { event.dataTransfer.effectAllowed = 'move'; event.dataTransfer.setData('text/plain', item.type); }
  }
  /** An element cannot be dropped on itself or into something it contains. */
  private accepts(item: ComposeVisualEntry): boolean {
    const source = this.dragging();
    return !!source && !item.inert && (item.index < source.index || item.index >= source.end);
  }
  protected allowDrop(item: ComposeVisualEntry, event: DragEvent): void {
    if (!this.accepts(item)) return;
    event.preventDefault(); event.stopPropagation();
    if (event.dataTransfer) event.dataTransfer.dropEffect = 'move';
  }
  protected drop(item: ComposeVisualEntry, placement: 'before' | 'inside', event: DragEvent): void {
    const source = this.dragging();
    if (!source || !this.accepts(item)) return;
    event.preventDefault(); event.stopPropagation();
    this.dragging.set(null);
    this.move.emit([source.index, item.index, placement]);
  }
}
