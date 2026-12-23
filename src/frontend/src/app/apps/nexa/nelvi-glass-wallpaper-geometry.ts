/** Aligns a cropped desktop wallpaper to the exact viewport position of a glass pane.
 * No sampling of other windows, no screenshot/canvas, no duplicated wallpaper state.
 */
export type GlassRect = {left:number; top:number; width:number; height:number};
export type WallpaperGeometry = {size:string; position:string};
export function desktopGlassWallpaperGeometry(
  desktop:GlassRect,
  glass:GlassRect,
  imageSize?:{width:number;height:number},
  sizing:'cover'|'contain'='cover'
):WallpaperGeometry {
  if (![desktop.width,desktop.height,glass.width,glass.height].every(v=>Number.isFinite(v)&&v>0))
    return {size:'100% 100%',position:'0px 0px'};
  let width=desktop.width, height=desktop.height;
  if(imageSize?.width && imageSize?.height && imageSize.width>0 && imageSize.height>0) {
    const scale=(sizing==='contain'?Math.min:Math.max)(desktop.width/imageSize.width,desktop.height/imageSize.height);
    width=imageSize.width*scale;
    height=imageSize.height*scale;
  }
  const x=desktop.left+(desktop.width-width)/2-glass.left;
  const y=desktop.top+(desktop.height-height)/2-glass.top;
  return {size:`${width}px ${height}px`,position:`${x}px ${y}px`};
}
