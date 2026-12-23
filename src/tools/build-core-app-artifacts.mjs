import { spawnSync } from 'node:child_process';
const check = process.argv.includes('--check');
const args = ['run','-C','backend','./cmd/nelvi-nar','repo-apps','-root','..','-core'];
if (check) args.push('-check');
const res = spawnSync('go', args, {stdio:'inherit'});
if (res.error || res.status !== 0) process.exit(res.status || 1);
