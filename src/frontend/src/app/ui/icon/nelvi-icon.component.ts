import { ChangeDetectionStrategy, Component, Input } from '@angular/core';
import { NelviIconDefinition, nelviIconDefinition } from './nelvi-icon.registry';

export type NelviIconSize='inherit'|'xs'|'sm'|'md'|'lg'|'xl';
export type NelviIconVariant='system'|'app';

@Component({
  selector:'nelvi-icon',
  standalone:true,
  changeDetection:ChangeDetectionStrategy.OnPush,
  host:{
    '[class.size-xs]':"size==='xs'",'[class.size-sm]':"size==='sm'",'[class.size-md]':"size==='md'",'[class.size-lg]':"size==='lg'",'[class.size-xl]':"size==='xl'",
    '[class.variant-app]':"variant==='app'",'[attr.data-icon]':'name'
  },
  template:`<svg class="nelvi-icon" viewBox="0 0 24 24" aria-hidden="true" focusable="false"><g [attr.transform]="opticalTransform"><g class="nelvi-icon-stroke" [attr.stroke-width]="definition.strokeWidth||1.72">@for(path of definition.paths;track $index){<path [attr.d]="path" />}</g>@if(definition.filledPaths?.length){<g class="nelvi-icon-fill">@for(path of definition.filledPaths;track $index){<path [attr.d]="path" />}</g>}</g></svg>`,
  styles:[`:host{display:inline-grid;place-items:center;width:var(--nelvi-icon-size,1.15em);height:var(--nelvi-icon-size,1.15em);line-height:1;flex:0 0 auto}:host(.size-xs){--nelvi-icon-size:var(--nelvi-icon-xs,14px)}:host(.size-sm){--nelvi-icon-size:var(--nelvi-icon-sm,16px)}:host(.size-md){--nelvi-icon-size:var(--nelvi-icon-md,18px)}:host(.size-lg){--nelvi-icon-size:var(--nelvi-icon-lg,22px)}:host(.size-xl){--nelvi-icon-size:var(--nelvi-icon-xl,28px)}.nelvi-icon{display:block;width:100%;height:100%;overflow:visible;color:inherit}.nelvi-icon-stroke{fill:none;stroke:currentColor;stroke-linecap:round;stroke-linejoin:round;vector-effect:non-scaling-stroke}.nelvi-icon-fill{fill:currentColor;stroke:none}`]
})
export class NelviIconComponent {
  private iconName='app';
  definition:NelviIconDefinition=nelviIconDefinition('app');
  @Input() size:NelviIconSize='inherit';
  @Input() variant:NelviIconVariant='system';
  @Input() set name(value:string|undefined|null){this.iconName=(value||'app').trim();this.definition=nelviIconDefinition(this.iconName);}
  get name():string{return this.iconName;}
  get opticalTransform():string|null{
    const scale=this.definition.opticalScale??1,dx=this.definition.translateX??0,dy=this.definition.translateY??0;
    if(scale===1 && dx===0 && dy===0)return null;
    return `translate(${dx} ${dy}) translate(12 12) scale(${scale}) translate(-12 -12)`;
  }
}
