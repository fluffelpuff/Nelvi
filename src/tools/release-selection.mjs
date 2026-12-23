// Source release type is never an administrator-selectable build argument.
export function assertBuildSelection(releaseType,buildMode) {
  if (!['DEV','Beta Preview','Beta','Stable'].includes(releaseType)) throw Error('invalid release type');
  if (!['DEV','MAIN'].includes(buildMode)) throw Error('invalid build mode');
  if (releaseType==='Stable' && buildMode!=='MAIN') throw Error('Stable source requires MAIN build mode');
}
