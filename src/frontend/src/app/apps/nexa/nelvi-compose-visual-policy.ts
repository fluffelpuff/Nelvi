/** Presentation rules of Compose pages, shared by the Workspace editor and the public website.
 * Typed tokens only: never interpret CSS, markup, selectors or author JavaScript.
 * Pure by design: may be imported by both isolated Angular Docker build contexts.
 */
export type ComposeTokenName = 'contentWidth' | 'textScale' | 'cornerStyle' | 'sectionGap' | 'gridCollapse';
export type ComposeTokenValues = {contentWidth:'narrow'|'standard'|'wide';textScale:'compact'|'normal'|'large';cornerStyle:'square'|'soft'|'rounded';sectionGap:'compact'|'normal'|'relaxed';gridCollapse:'tablet'|'mobile'};
const defaults: ComposeTokenValues = {contentWidth:'standard',textScale:'normal',cornerStyle:'soft',sectionGap:'normal',gridCollapse:'tablet'};
const choices: {[K in ComposeTokenName]:readonly ComposeTokenValues[K][]} = {
  contentWidth:['narrow','standard','wide'],textScale:['compact','normal','large'],cornerStyle:['square','soft','rounded'],sectionGap:['compact','normal','relaxed'],gridCollapse:['tablet','mobile']
};
export function composeTokens(input:unknown):ComposeTokenValues {
  const raw=input && typeof input==='object' && !Array.isArray(input) ? input as Record<string,unknown> : {};
  const result={...defaults};
  for(const key of Object.keys(defaults) as ComposeTokenName[]) {
    const v=raw[key];
    if(typeof v==='string' && (choices[key] as readonly string[]).includes(v)) (result as unknown as Record<string,string>)[key]=v;
  }
  return result;
}
export function composeMetrics(input:unknown) {
  const t=composeTokens(input);
  const widths={narrow:680,standard:900,wide:1232};
  const corners={square:0,soft:10,rounded:22};
  const gaps={compact:14,normal:22,relaxed:36};
  const fonts={compact:{heading:37,hero:60,body:15},normal:{heading:42,hero:72,body:17},large:{heading:48,hero:82,body:19}};
  return {contentWidth:widths[t.contentWidth],corner:corners[t.cornerStyle],sectionGap:gaps[t.sectionGap],...fonts[t.textScale],gridCollapse:t.gridCollapse};
}
/** Renderer-equivalent HTTPS image URL admission, also used in private preview. */
export function composeSafeImage(value:unknown):string {
  if(typeof value!=='string'||value.length>2048||!value.startsWith('https://')||/[\\\s]/.test(value))return '';
  try {
    const url=new URL(value),host=url.hostname.toLowerCase();
    if(url.protocol!=='https:'||url.username||url.password||url.hash||!host.includes('.')||host.endsWith('.')||
       /(?:^|\.)(?:localhost|local|internal)$/.test(host)||/^\d+\.\d+\.\d+\.\d+$/.test(host)||host.includes(':'))return '';
    return url.href;
  }catch{return '';}
}
