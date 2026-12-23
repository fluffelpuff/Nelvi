import { ChangeDetectionStrategy, Component, ViewEncapsulation } from '@angular/core';

/**
 * Carries the styles of the Nelvi application look. The components of the tags are drawn outside
 * its view, so it loads the sheets once and without view encapsulation.
 *
 * Between the element of a tag and the element of the tag around it are `nexa-slot > nexa-node > nx-…`;
 * child and sibling selectors in the sheets name these elements.
 */
@Component({
  selector: 'nelvi-nexa-styles',
  standalone: true,
  encapsulation: ViewEncapsulation.None,
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: '',
  // The elements of the tags themselves take no part in the layout.
  styles: ['nelvi-nexa-window, nexa-view, nx-form, nx-wallpaper-picker, nx-photo-search, nx-photo-card, nx-page, nx-property-list, nx-stack, nx-section, nx-toolbar, nx-text, nx-heading, nx-status, nx-button, nx-list, nx-empty, nx-record, nx-property, nx-field, nx-checkbox, nx-dialog, nx-split-view, nx-pane, nx-tile-grid, nx-tile, nx-list-row, nx-tabs, nx-search-field, nx-file-preview, nx-terminal-view, nx-file-list, nx-file-row, nx-drop-zone, nx-media-strip, nx-compose-visual, nx-host-event { display: contents; }'],
  styleUrls: ['./styles/nelvi-nexa-app.scss', './styles/nelvi-nexa-controls.scss', './styles/nelvi-nexa-controls.2.scss', './styles/nelvi-nexa-controls-composites.scss', './styles/nelvi-nexa-controls-semantic.scss', './styles/nelvi-nexa-desktop.scss', './styles/nelvi-nexa-desktop.2.scss', './styles/nelvi-nexa-file-views.scss', './styles/nelvi-nexa-content-layout.scss', './styles/nelvi-nexa-seamless.scss', './styles/nelvi-nexa-navigation.scss', './styles/nelvi-nexa-drag-drop.scss', './styles/nelvi-nexa-workspace.scss', './styles/nelvi-nexa-workspace.2.scss', './styles/nelvi-nexa-window-frame.scss', './styles/nelvi-nexa-store.scss', './styles/nelvi-nexa-viewer.scss', './styles/nelvi-nexa-wallpaper.scss', './styles/nelvi-nexa-information-layout.scss', './styles/nelvi-nexa-sidebar-material.scss', './styles/nelvi-nexa-sidebar-material.2.scss', './styles/nelvi-nexa-launcher-adaptive.scss', './styles/nelvi-nexa-workbench.scss'],
})
export class NelviNexaStylesComponent {}
