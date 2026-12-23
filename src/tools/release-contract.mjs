// The maintainer-owned series catalog selects actual build implementations.
import {readFileSync} from 'node:fs';
import {dirname,join} from 'node:path';
import {fileURLToPath} from 'node:url';
import {parseVersion} from './build-version-registry.mjs';
import {assertBuildSelection} from './release-selection.mjs';
// A profile explicitly maps application identity to its source implementation.
// This catalog is maintainer-owned; never infer a release from directory order.
export function releaseApps(implementation, catalog) {
  const apps=catalog.profiles?.[implementation]?.apps;
  if (!apps || typeof apps!=='object' || Array.isArray(apps) || !Object.keys(apps).length)
    throw Error(`missing application selection for ${implementation}`);
  const dirs=new Set();
  for(const [id,dir] of Object.entries(apps)) {
    if(!/^[a-z][a-z0-9._-]{0,127}$/.test(id) || typeof dir!=='string' || !/^[a-z][a-z0-9_-]{0,127}$/.test(dir) || dirs.has(dir))
      throw Error(`invalid application selection: ${id} -> ${dir}`);
    dirs.add(dir);
  }
  return apps;
}
export function releaseContract(version, releaseType, catalogFile=new URL('../release-implementations.json',import.meta.url)) {
  const {productSeries,revision}=parseVersion(version);
  assertBuildSelection(releaseType,'MAIN');
  const catalog=JSON.parse(readFileSync(catalogFile,'utf8'));
  const implementation=catalog.series?.[productSeries];
  if(catalog.schema!=='nelvi.release-implementations/v1' || !/^v[1-9][0-9]*$/.test(implementation??''))
    throw Error(`no registered implementation for release series ${productSeries}`);
  releaseApps(implementation,catalog);
  return {schema:'nelvi.source-release/v2',version,productSeries,revision,releaseType,implementation};
}
export function readReleaseContract(file) {
  const source=JSON.parse(readFileSync(file,'utf8'));
  const expected=releaseContract(source.version,source.releaseType,join(dirname(file instanceof URL?fileURLToPath(file):file),'release-implementations.json'));
  if(Object.keys(source).length!==Object.keys(expected).length || Object.keys(expected).some(key=>source[key]!==expected[key]))
    throw Error('invalid source release contract');
  return expected;
}

// Maintainer build selection: the checkout's selected series is described by
// VERSION and the existing ledger fields. Only additional, explicitly declared
// series may be targeted from the same source. The installer never calls this.
export function selectLedgerSeries(ledger, series) {
  const current=parseVersion(ledger.currentVersion);
  const currentSelection={revision:current.revision,releaseType:ledger.releaseType,releaseName:ledger.releaseName};
  const additional=ledger.maintenanceSeries ?? {};
  if (!additional || typeof additional!=='object' || Array.isArray(additional) || Object.hasOwn(additional,current.productSeries))
    throw Error('invalid maintenance-series ledger');
  function validate(key,entry) {
    if (!/^\d{2}\.(0[1-9]|1[0-2])$/.test(key) || !entry || typeof entry!=='object' || Array.isArray(entry) ||
        Object.keys(entry).length!==3 ||
        !Number.isInteger(entry.revision) || entry.revision<0 || entry.revision>999 ||
        typeof entry.releaseName!=='string' || !/^[a-z0-9]+(?:-[a-z0-9]+)*$/.test(entry.releaseName))
      throw Error(`invalid release declaration for ${key}`);
    assertBuildSelection(entry.releaseType,'MAIN');
  }
  validate(current.productSeries,currentSelection);
  for(const [key,entry] of Object.entries(additional)) validate(key,entry);
  const productSeries=series ?? current.productSeries;
  const target=productSeries===current.productSeries ? currentSelection :
    (Object.hasOwn(additional,productSeries)?additional[productSeries]:undefined);
  if(!target) throw Error(`release series ${productSeries} is not declared in the source ledger`);
  return {productSeries,revision:target.revision,releaseType:target.releaseType,releaseName:target.releaseName};
}

// A build snapshot represents precisely one intended release. Preserve the
// original declaration as a maintenance series when targeting a different one.
export function ledgerForBuild(ledger, version, selected) {
  const target=selectLedgerSeries(ledger,selected.productSeries);
  const parsed=parseVersion(version);
  if(parsed.productSeries!==target.productSeries || parsed.revision!==target.revision)
    throw Error('reserved version does not match the selected release series');
  const current=selectLedgerSeries(ledger);
  const maintenanceSeries={...ledger.maintenanceSeries};
  if(current.productSeries!==target.productSeries) {
    const {productSeries,...entry}=current;
    maintenanceSeries[productSeries]=entry;
    delete maintenanceSeries[target.productSeries];
  }
  const result={...ledger,currentVersion:version,releaseName:target.releaseName,releaseType:target.releaseType,previousVersions:[...ledger.previousVersions]};
  if(Object.keys(maintenanceSeries).length || ledger.maintenanceSeries) result.maintenanceSeries=maintenanceSeries;
  if(ledger.currentVersion!==version) result.previousVersions.push({version:ledger.currentVersion,note:'Source release used for registered build'});
  return result;
}
