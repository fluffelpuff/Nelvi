export interface NelviIconDefinition {
  readonly paths: readonly string[];
  readonly filledPaths?: readonly string[];
  readonly strokeWidth?: number;
  readonly opticalScale?: number;
  readonly translateX?: number;
  readonly translateY?: number;
}

const stroke = (...paths:string[]):NelviIconDefinition => ({ paths });
const tuned = (paths:readonly string[], options:Omit<NelviIconDefinition,'paths'|'filledPaths'>):NelviIconDefinition => ({ paths, ...options });
const mixed = (paths:readonly string[], filledPaths:readonly string[]):NelviIconDefinition => ({ paths, filledPaths });

/**
 * Nelvi's built-in icon set is intentionally compiled into the shell bundle.
 * There are no per-icon network requests and no lazy icon chunks. Apps and shell
 * controls keep referring to stable semantic names while the geometry stays here.
 * All icons use a 24x24 coordinate system and inherit currentColor.
 */
export const NELVI_ICON_REGISTRY:Readonly<Record<string,NelviIconDefinition>> = Object.freeze({
  app: tuned(['M4.7 4.7h5.8v5.8H4.7z','M13.5 4.7h5.8v5.8h-5.8z','M4.7 13.5h5.8v5.8H4.7z','M13.5 13.5h5.8v5.8h-5.8z'],{strokeWidth:1.62,opticalScale:1.03}),
  window: stroke('M4 5.5h16v13H4z','M4 9h16','M7 7.25h.01M9.5 7.25h.01'),
  start: stroke('M5 5h6v6H5z','M13 5h6v6h-6z','M5 13h6v6H5z','M13 13h6v6h-6z'),
  search: tuned(['M10.4 4.9a5.55 5.55 0 1 0 0 11.1 5.55 5.55 0 0 0 0-11.1z','m14.55 14.55 4.35 4.35'],{strokeWidth:1.8,opticalScale:1.02}),
  notifications: stroke('M7.5 17h9','M9.2 19.2a3 3 0 0 0 5.6 0','M6.8 16.8c1-1.1 1.5-2.3 1.5-4.8v-1.4a3.7 3.7 0 0 1 7.4 0V12c0 2.5.5 3.7 1.5 4.8'),
  notification: stroke('M7.5 17h9','M9.2 19.2a3 3 0 0 0 5.6 0','M6.8 16.8c1-1.1 1.5-2.3 1.5-4.8v-1.4a3.7 3.7 0 0 1 7.4 0V12c0 2.5.5 3.7 1.5 4.8'),
  theme: stroke('M12 3.8a8.2 8.2 0 1 0 0 16.4z','M12 3.8v16.4'),
  tasks: stroke('M8 7h11','M8 12h11','M8 17h11','M4.8 7h.01M4.8 12h.01M4.8 17h.01'),
  terminal: stroke('M5 6.5h14v11H5z','m8 10-2.5 2L8 10','M12.5 14h3.5'),
  close: stroke('m7 7 10 10','M17 7 7 17'),
  minimize: stroke('M7 12h10'),
  maximize: stroke('M6.5 6.5h11v11h-11z'),
  restore: stroke('M8.5 5.5h10v10h-3','M5.5 8.5h10v10h-10z'),
  building: stroke('M5 20V7l7-3v16','M12 9h7v11','M8 9.5h1M8 12.5h1M8 15.5h1M15 12h1M15 15h1','M3.5 20h17'),
  logout: stroke('M10 5H6.5A1.5 1.5 0 0 0 5 6.5v11A1.5 1.5 0 0 0 6.5 19H10','M13 8l4 4-4 4','M8.5 12H17'),
  warning: stroke('M12 4.2 20 19H4z','M12 9v4.5','M12 16.5h.01'),
  file: stroke('M7 3.8h6l4 4V20H7z','M13 3.8V8h4'),
  folder: tuned(['M3.7 7.25h6.1l1.75 2.05h8.75v8.85a1.8 1.8 0 0 1-1.8 1.8H5.5a1.8 1.8 0 0 1-1.8-1.8z','M3.85 9.45h16.25'],{strokeWidth:1.58,opticalScale:1.03}),
  settings: tuned(['M12 8.25a3.75 3.75 0 1 0 0 7.5 3.75 3.75 0 0 0 0-7.5z','M19.2 13.3l1.4 1.1-1.8 3.1-1.7-.6a7.7 7.7 0 0 1-1.8 1l-.3 1.8h-3.6l-.3-1.8a7.7 7.7 0 0 1-1.8-1l-1.7.6-1.8-3.1 1.4-1.1a7.8 7.8 0 0 1 0-2.1L5.8 10l1.8-3.1 1.7.6a7.7 7.7 0 0 1 1.8-1l.3-1.8H15l.3 1.8a7.7 7.7 0 0 1 1.8 1l1.7-.6 1.8 3.1-1.4 1.1a7.8 7.8 0 0 1 0 2.2z'],{strokeWidth:1.56,opticalScale:1.02}),
  info: stroke('M12 4.2a7.8 7.8 0 1 0 0 15.6 7.8 7.8 0 0 0 0-15.6z','M12 10.5v5','M12 7.7h.01'),
  users: stroke('M9.2 11a3.1 3.1 0 1 0 0-6.2 3.1 3.1 0 0 0 0 6.2z','M4.5 19c.5-3 2.2-4.7 4.7-4.7s4.2 1.7 4.7 4.7','M15.4 11.2a2.6 2.6 0 1 0 0-5.2','M15.2 14.5c2.3.2 3.8 1.7 4.3 4.5'),
  user: stroke('M12 11a3.3 3.3 0 1 0 0-6.6 3.3 3.3 0 0 0 0 6.6z','M5.5 20c.6-3.5 2.9-5.4 6.5-5.4s5.9 1.9 6.5 5.4'),
  groups: stroke('M8 11a2.8 2.8 0 1 0 0-5.6 2.8 2.8 0 0 0 0 5.6z','M3.8 18.5c.4-2.7 1.9-4.1 4.2-4.1s3.8 1.4 4.2 4.1','M16.2 9.7a2.3 2.3 0 1 0 0-4.6','M14.6 13.4c2.9 0 4.9 1.6 5.4 4.6'),
  key: stroke('M8.8 14.7a4.8 4.8 0 1 1 3.4-8.2 4.8 4.8 0 0 1-3.4 8.2z','m12.2 11.2 7 7','M16 15.9l1.8-1.8','M18 17.9l1.8-1.8'),
  network: stroke('M4.5 9.2a11.2 11.2 0 0 1 15 0','M7.5 12.3a6.8 6.8 0 0 1 9 0','M10.3 15.3a2.7 2.7 0 0 1 3.4 0','M12 18.5h.01'),
  globe: stroke('M12 4a8 8 0 1 0 0 16 8 8 0 0 0 0-16z','M4.5 12h15','M12 4c2.2 2.1 3.3 4.8 3.3 8S14.2 17.9 12 20','M12 4c-2.2 2.1-3.3 4.8-3.3 8S9.8 17.9 12 20'),
  addons: stroke('M9.5 5.2h5v3.3h3.3v5h-3.3v5.3h-5v-5.3H4.2v-5h5.3z'),
  boxes: stroke('m12 3.8 5.2 3-5.2 3-5.2-3z','m6.8 6.8 5.2 3 5.2-3','M6.8 6.8v6L12 16l5.2-3.2v-6','m12 10 0 6','m7.2 14.7 4.8 2.8 4.8-2.8','M7.2 14.7v2.6L12 20l4.8-2.7v-2.6'),
  cpu: stroke('M7 7h10v10H7z','M10 10h4v4h-4z','M9 3.8v2M12 3.8v2M15 3.8v2M9 18.2v2M12 18.2v2M15 18.2v2M3.8 9h2M3.8 12h2M3.8 15h2M18.2 9h2M18.2 12h2M18.2 15h2'),
  dashboard: stroke('M4.6 4.6h6.3v6.3H4.6z','M13.1 4.6h6.3v6.3h-6.3z','M4.6 13.1h6.3v6.3H4.6z','M13.1 13.1h6.3v6.3h-6.3z'),
  memory: stroke('M5.5 7h13v10h-13z','M8.5 10h7v4h-7z','M8 4.3V7M12 4.3V7M16 4.3V7M8 17v2.7M12 17v2.7M16 17v2.7'),
  sort: stroke('M5.5 7h13','M5.5 12h10','M5.5 17h7','m16.5 15 2 2 2-2'),
  remove: stroke('M6 12h12'),
  expand: stroke('M8.5 4.5h-4v4','M4.5 4.5l5 5','M15.5 4.5h4v4','M19.5 4.5l-5 5','M8.5 19.5h-4v-4','M4.5 19.5l5-5','M15.5 19.5h4v-4','M19.5 19.5l-5-5'),
  compress: stroke('M9.5 4.5v5h-5','M4.5 9.5l5-5','M14.5 4.5v5h5','M19.5 9.5l-5-5','M9.5 19.5v-5h-5','M4.5 14.5l5 5','M14.5 19.5v-5h5','M19.5 14.5l-5 5'),
  rotateLeft: stroke('M7.2 7.5H3.8V4.1','M4.1 7.2A8 8 0 1 1 4.5 17'),
  rotateRight: stroke('M16.8 7.5h3.4V4.1','M19.9 7.2A8 8 0 1 0 19.5 17'),
  refresh: tuned(['M18.6 8V4.7l-2.35 2.25A7.1 7.1 0 1 0 19.1 12','M18.6 4.7h-3.45'],{strokeWidth:1.8,opticalScale:1.02}),
  save: stroke('M5 4.5h12l2 2V19.5H5z','M8 4.5v5h8v-5','M8 19.5v-6h8v6'),
  delete: stroke('M5.5 7.5h13','M9 7.5V5h6v2.5','M8 10.5v6M12 10.5v6M16 10.5v6','M7 7.5l.7 11h8.6l.7-11'),
  reply: stroke('m10 7-5 5 5 5','M5.5 12H14c3 0 5 1.7 5 4.5'),
  forward: tuned(['m14.2 6.8 5.2 5.2-5.2 5.2','M19 12h-8.7c-3.15 0-5.2 1.75-5.2 4.7'],{strokeWidth:1.78}),
  more: mixed([],['M6.5 12a1.25 1.25 0 1 0 0 .01z','M12 12a1.25 1.25 0 1 0 0 .01z','M17.5 12a1.25 1.25 0 1 0 0 .01z']),
  check: stroke('m5.5 12.5 4 4 9-9'),
  chevronDown: stroke('m7.5 9.5 4.5 4.5 4.5-4.5'),
  command: stroke('M9 8.5H7.2a2.2 2.2 0 1 1 2.2-2.2V18a2.2 2.2 0 1 1-2.2-2.2H17a2.2 2.2 0 1 1-2.2 2.2V6.3a2.2 2.2 0 1 1 2.2 2.2z'),
  menu: stroke('M5 7h14M5 12h14M5 17h14'),
  online: mixed([],['M12 12a3 3 0 1 0 0 .01z']),
  background: stroke('M5 8h14M5 12h14M5 16h14','M8 5v14M16 5v14'),
  inbox: stroke('M4.5 6.5h15v11h-15z','m4.5 12 2.5-3h10l2.5 3','M7 15h3l1 1h2l1-1h3'),
  back: tuned(['m10.2 6.7-5.3 5.3 5.3 5.3','M5.2 12h13.7'],{strokeWidth:1.82,opticalScale:1.01}),
  chevronLeft: tuned(['m14.65 6.4-5.6 5.6 5.6 5.6'],{strokeWidth:1.95,opticalScale:1.04,translateX:-.2}),
  chevronRight: tuned(['m9.35 6.4 5.6 5.6-5.6 5.6'],{strokeWidth:1.95,opticalScale:1.04,translateX:.2}),
  sun: stroke('M12 8a4 4 0 1 0 0 8 4 4 0 0 0 0-8z','M12 3.5v2M12 18.5v2M3.5 12h2M18.5 12h2M5.8 5.8l1.4 1.4M16.8 16.8l1.4 1.4M18.2 5.8l-1.4 1.4M7.2 16.8l-1.4 1.4'),
  moon: stroke('M18.5 15.4A7.5 7.5 0 0 1 8.6 5.5 7.5 7.5 0 1 0 18.5 15.4z'),
  fileCheck: stroke('M7 3.8h6l4 4V20H7z','M13 3.8V8h4','m9 14 2 2 4-4'),
  grid: tuned(['M4.9 4.9h5.7v5.7H4.9z','M13.4 4.9h5.7v5.7h-5.7z','M4.9 13.4h5.7v5.7H4.9z','M13.4 13.4h5.7v5.7h-5.7z'],{strokeWidth:1.62,opticalScale:1.02}),
  'grid-1x2': stroke('M5 5h6v14H5z','M14 5h5v6h-5z','M14 14h5v5h-5z'),
  service: stroke('M12 4.5a3 3 0 0 1 3 3v1h1.5a2.5 2.5 0 0 1 0 5H15v1a3 3 0 0 1-6 0v-1H7.5a2.5 2.5 0 0 1 0-5H9v-1a3 3 0 0 1 3-3z'),
  bundle: stroke('m12 3.8 7 4-7 4-7-4z','m5 7.8 7 4 7-4','M5 7.8v8.4l7 4 7-4V7.8','M12 11.8v8.4'),
  components: stroke('M5 5h6v6H5z','M13 5h6v6h-6z','M5 13h6v6H5z','M13 13h6v6h-6z'),
  table: tuned(['M8.4 6.2h10.2','M8.4 12h10.2','M8.4 17.8h10.2','M5.2 6.2h.01M5.2 12h.01M5.2 17.8h.01'],{strokeWidth:1.82,opticalScale:1.02}),
  add: tuned(['M12 4.8v14.4M4.8 12h14.4'],{strokeWidth:1.9}),
  upload: tuned(['M12 15.6V5','m7.7 9.3 4.3-4.3 4.3 4.3','M5 18.7h14'],{strokeWidth:1.78,opticalScale:1.02,translateY:-.1}),
  download: stroke('M12 5v11','m8 12 4 4 4-4','M5 19h14'),
  edit: stroke('m6 16.5-.7 3.2 3.2-.7L18 9.5 14.5 6z','m13.5 7 3.5 3.5'),
  pin: stroke('m9 4.5 6 0-.8 5 2.8 2.8H7l2.8-2.8z','M12 12.3V20'),
  recent: stroke('M12 5a7 7 0 1 1-6.4 4.2','M4.5 5.5v4h4','M12 8.5V12l2.5 1.5'),
  home: stroke('m4.5 11 7.5-6 7.5 6','M6.5 10v9h11v-9','M10 19v-5h4v5'),
  clock: stroke('M12 4.5a7.5 7.5 0 1 0 0 15 7.5 7.5 0 0 0 0-15z','M12 8v4.5l3 1.7'),
  arrowUp: stroke('M12 19V5','m7.5 9.5 4.5-4.5 4.5 4.5'),
  folderOpen: stroke('M3.8 8h5.5l1.7 2H20l-2.5 9H5.5z','M4 8V6.5h5l1.7 2H18'),
  image: stroke('M4.5 5.5h15v13h-15z','m6 15 3.5-4 3 3 2-2.2 3 3.7','M15.8 9a1.3 1.3 0 1 0 0 .01z'),
  video: tuned(['M4.5 6h15v12h-15z','m10 9 5 3-5 3z'],{strokeWidth:1.66,opticalScale:1.02}),
  music: stroke('M9 18V5l10-2v13','M9 8l10-2','M6.5 20a2.5 2 0 1 0 0-5 2.5 2 0 0 0 0 5z','M16.5 18a2.5 2 0 1 0 0-5 2.5 2 0 0 0 0 5z'),
  shareReceive: tuned(['M8.4 10.8a2.8 2.8 0 1 0 0-5.6 2.8 2.8 0 0 0 0 5.6z','M3.9 18.8c.45-2.8 2-4.25 4.5-4.25 1.1 0 2.05.28 2.78.84','M14.2 6.2h5.3v5.3','m19.5 6.2-6.2 6.2'],{strokeWidth:1.72,opticalScale:1.01}),
  shareSend: tuned(['M8.4 10.8a2.8 2.8 0 1 0 0-5.6 2.8 2.8 0 0 0 0 5.6z','M3.9 18.8c.45-2.8 2-4.25 4.5-4.25 1.1 0 2.05.28 2.78.84','M13.3 12.4h5.3V7.1','m18.6 7.1-6.2 6.2'],{strokeWidth:1.72,opticalScale:1.01}),
  link: stroke('M9.5 14.5 8 16a3 3 0 0 1-4.2-4.2l2.7-2.7a3 3 0 0 1 4.2 0','m14.5 9.5 1.5-1.5a3 3 0 0 1 4.2 4.2l-2.7 2.7a3 3 0 0 1-4.2 0','M8.5 15.5l7-7'),
  fileFolder: stroke('M3.8 7.5h6l1.7 2H20v8.8a1.7 1.7 0 0 1-1.7 1.7H5.7A1.7 1.7 0 0 1 4 18.3z','M4 9.5h16'),
  fileDocument: stroke('M7 3.8h6l4 4V20H7z','M13 3.8V8h4','M9.5 12h5M9.5 15h5'),
  fileImage: stroke('M7 3.8h6l4 4V20H7z','M13 3.8V8h4','m9 17 2.2-2.5 1.8 1.8 1.5-1.7 1.5 1.8'),
});

const ALIASES:Readonly<Record<string,string>> = Object.freeze({
  people:'users', files:'folder', folderopen:'folderOpen', filefolder:'fileFolder', filedocument:'fileDocument', fileimage:'fileImage',
});

export function nelviIconDefinition(name:string|undefined|null):NelviIconDefinition {
  const raw=(name||'app').trim();
  const key=ALIASES[raw]||ALIASES[raw.toLowerCase()]||raw;
  return NELVI_ICON_REGISTRY[key]||NELVI_ICON_REGISTRY['app'];
}

export function nelviIconNames():readonly string[] { return Object.keys(NELVI_ICON_REGISTRY); }
