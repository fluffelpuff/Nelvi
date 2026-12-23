/**
 * A visitor cookie belongs to its authenticated, published page and slot.
 * Angular may update @Input() path/slot before OnChanges revokes the old mount.
 * Keep the ORIGINAL coordinates so logout never targets the next app slot.
 * This is lifecycle bookkeeping, not a Core capability or access grant.
 */
export interface ComposeVisitorSlot { readonly path:string; readonly slot:string; }
export class ComposeVisitorSlotLease {
  private active:ComposeVisitorSlot|null=null;
  activate(path:string,slot:string):void {
    if (this.active) throw new Error('Previous visitor slot must be released first');
    this.active=Object.freeze({path,slot});
  }
  matches(path:string,slot:string):boolean {
    return this.active!==null && this.active.path===path && this.active.slot===slot;
  }
  release():ComposeVisitorSlot|null {
    const old=this.active;
    this.active=null;
    return old;
  }
}
