import fs from 'node:fs';

const policy = String(process.argv[2] || process.env.NELVI_PWA_UPDATE_POLICY || '').trim().toLowerCase();
if (policy !== 'normal' && policy !== 'critical') {
  throw new Error('usage: node tools/set-pwa-update-policy.mjs <normal|critical>');
}
const file = 'ngsw-config.json';
const config = JSON.parse(fs.readFileSync(file, 'utf8'));
config.appData ||= {};
config.appData.nelvi ||= {};
config.appData.nelvi.updatePolicy = policy;
fs.writeFileSync(file, JSON.stringify(config, null, 2) + '\n');
console.log(`Nelvi PWA update policy: ${policy}`);
