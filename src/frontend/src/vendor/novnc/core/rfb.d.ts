/** Nelvi's narrow typing of the pinned noVNC 1.5.0 API and input-release internals. */
export default class RFB extends EventTarget {
  constructor(target: HTMLElement, url: string, options: {shared?: boolean; wsProtocols?: string[]; nelviLossless?: boolean});
  viewOnly: boolean;
  clipViewport: boolean;
  scaleViewport: boolean;
  resizeSession: boolean;
  focusOnClick: boolean;
  disconnect(): void;
  focus(options?: FocusOptions): void;
  blur(): void;
  protected _keyboard: {_allKeysUp(): void};
  protected _mouseButtonMask: number;
  protected _mouseMoveTimer: ReturnType<typeof setTimeout> | null;
  protected _mousePos: {x?: number; y?: number};
  protected _rfbInitState: string;
  protected _FBU: {encoding:number|null; width:number; height:number};
  protected _display: {flush(): Promise<void>};
  protected _handleRect(): boolean;
  protected _framebufferUpdate(): boolean;
  protected _sendMouse(x: number, y: number, mask: number): void;
  protected _handleMouseButton(x: number, y: number, down: boolean, mask: number): void;
}
