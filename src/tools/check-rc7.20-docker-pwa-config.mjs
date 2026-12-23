import fs from 'node:fs';
import { npmVersionForBuild } from './build-version-registry.mjs';

const read = p => fs.readFileSync(p, 'utf8');
const json = p => JSON.parse(read(p));
const fail = message => { throw new Error(`RC7.20 contract failed: ${message}`); };
const expect = (condition, message) => { if (!condition) fail(message); };

const pkg = json('package.json');
const angular = json('angular.json');
const dockerfile = read('../docker/frontend/Dockerfile');

const buildVersion = read('../VERSION').trim();
const expectedNpmVersion = npmVersionForBuild(buildVersion);
expect(pkg.version === expectedNpmVersion, 'npm package version does not match the canonical Nelvi build version');
expect(angular.projects?.nelvi?.architect?.build?.configurations?.production?.serviceWorker === 'ngsw-config.json', 'production service worker config path changed unexpectedly');
expect(dockerfile.includes('COPY src/ngsw-config.json ./ngsw-config.json'), 'frontend Docker build does not copy ngsw-config.json into the Angular build working directory');
expect(dockerfile.indexOf('COPY src/ngsw-config.json ./ngsw-config.json') < dockerfile.indexOf('npm run build:frontend'), 'ngsw-config.json must be copied before Angular production build');

console.log('RC7.20 Docker PWA config buildfix contract OK');
