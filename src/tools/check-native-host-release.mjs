import { readFileSync, existsSync, statSync } from 'node:fs';
import { join, resolve } from 'node:path';
import { createHash } from 'node:crypto';
const root = resolve('..');
const version = readFileSync(join(root,'VERSION'),'utf8').trim();
const manifest=readFileSync(join(root,'bin','nelvi-host.sha256'),'utf8').trim().split(/\r?\n/);
if(manifest.length!==4)throw Error('Expected four native Go artifacts');
for(const [os,arch] of [['darwin','amd64'],['darwin','arm64'],['linux','amd64'],['linux','arm64']]){
  const name=`nelvi-host-${os}-${arch}`;
  const line=manifest.find(x=>x.endsWith(`  ${name}`));
  if(!line||!new RegExp('^[a-f0-9]{64}  '+name+'$').test(line))throw Error(`Missing native checksum for ${name}`);
  const p=join(root,'bin',name);
  if(!existsSync(p)||statSync(p).size<100000)throw Error(`Missing native binary ${name}`);
  const bytes=readFileSync(p),hash=createHash('sha256').update(bytes).digest('hex');
  if(hash!==line.slice(0,64))throw Error(`Tampered or outdated native binary: ${name}`);
  // Go embeds the immutable VERSION string in the program. This check detects
  // an unsynchronized binary; not a cryptographic signature/authenticity proof.
  if(!bytes.includes(Buffer.from(version)))throw Error(`Native binary version mismatch: ${name}`);
  const magic=os==='linux'?'7f454c46':null;
  if(magic&&!bytes.subarray(0,4).equals(Buffer.from(magic,'hex')))throw Error('Expected ELF');
  if(os==='darwin'&&!['cffaedfe','feedfacf'].includes(bytes.subarray(0,4).toString('hex')))throw Error('Expected Mach-O');
}
console.log(`OK four native Go binaries match ${version} and SHA-256 manifest (not signed)`);
