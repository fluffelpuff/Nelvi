// macOS app bundles can be assembled on Linux, but cannot be Apple-signed there.
const path = require('node:path');
const fs = require('node:fs');
const cp = require('node:child_process');
const { packager } = require('@electron/packager');
if (typeof packager !== 'function') throw new Error('Expected @electron/packager.packager() from v20.3.0');

async function main() {
  const version = process.env.NELVI_VERSION;
  const arch = process.env.NELVI_PACK_ARCH;
  if (!/^\d+\.\d+\.\d+\.\d+$/.test(version || '') || !['arm64', 'x64'].includes(arch)) {
    throw new Error('Invalid package version or architecture.');
  }
  const parts = version.split('.');
  const appVersion = parts.slice(0, 3).join('.');
  const buildVersion = parts[3];
  const buildConfig = JSON.parse(fs.readFileSync('/tmp/nelvi-mac-build/app/build-config.json', 'utf8'));
  if (!['remote', 'bundled'].includes(buildConfig.rendererMode)) throw new Error('Invalid fixed renderer mode.');
  if (buildConfig.rendererMode === 'bundled' &&
      !fs.existsSync('/tmp/nelvi-mac-build/app/renderer/index.html')) {
    throw new Error('Client-side build is missing its bundled Workspace.');
  }
  const bundlePaths = await packager({
    dir: '/tmp/nelvi-mac-build/app',
    out: '/tmp/nelvi-mac-build/bundles',
    name: 'Nelvi Workspace',
    platform: 'darwin',
    arch,
    electronVersion: '44.5.0',
    // Explicit @electron/get v4 cacheRoot: ELECTRON_CACHE alone is not respected.
    // /cache/electron is the writable, host-persisted mount from build-app.sh.
    download: { cacheRoot: '/cache/electron' },
    appBundleId: 'com.nelvi.workspace',
    appVersion,
    buildVersion,
    icon: '/tmp/nelvi-mac-build/nelvi.icns',
    // Ensure LaunchServices reads the actual Nelvi icon, not Electron's default.
    extendInfo: { CFBundleIconFile: 'nelvi.icns' },
    asar: true,
    prune: true,
    overwrite: true,
    osxSign: false,
    ignore: buildConfig.rendererMode === 'remote'
      ? [/^\/prepare-package\.mjs$/, /^\/renderer\//]
      : [/^\/prepare-package\.mjs$/]
  });
  const appPath = path.join(bundlePaths[0], 'Nelvi Workspace.app');
  const iconResource = path.join(appPath, 'Contents/Resources/nelvi.icns');
  fs.copyFileSync('/tmp/nelvi-mac-build/nelvi.icns', iconResource);
  if (!fs.statSync(iconResource).size) throw new Error('Packaged Nelvi icon is empty.');
  const infoPlist = fs.readFileSync(path.join(appPath, 'Contents/Info.plist'), 'utf8');
  if (!/<key>CFBundleIconFile<\/key>\s*<string>nelvi\.icns<\/string>/.test(infoPlist)) {
    throw new Error('macOS Info.plist does not reference the packaged Nelvi icon.');
  }
  if (!fs.existsSync(path.join(appPath, 'Contents/MacOS/Nelvi Workspace'))) {
    throw new Error('Packaged macOS executable not found.');
  }
  const outputMode = buildConfig.rendererMode === 'remote' ? 'serverside' : 'clientside';
  const archive = `Nelvi-Workspace-${version}-${outputMode}-macOS-${arch}.app.zip`;
  const output = path.join('/out', archive);
  if (fs.existsSync(output)) throw new Error(`Refusing to overwrite existing app: ${output}`);
  cp.execFileSync('zip', ['-qry', '-X', '-y', output, 'Nelvi Workspace.app'], {
    cwd: bundlePaths[0], stdio: 'inherit'
  });
  console.log(`macOS app bundle created: ${output}`);
}
main().catch(error => { console.error(error); process.exitCode = 1; });
