import {createHash} from 'node:crypto';
import {deflateRawSync} from 'node:zlib';
import {closeSync, existsSync, mkdirSync, openSync, readFileSync, readdirSync, statSync, writeFileSync, writeSync} from 'node:fs';
import path from 'node:path';
import {checkReleaseVersion, projectRoot} from './check-release-version-contract.mjs';

// No external ZIP dependency, no destructive overwrite, and no developer
// runtime data or local credentials in source distributions.
//
// --public makes the archive for the public GitHub repository: the same
// sources without the internal development material (.internal/ with NIPs,
// release notes and internal documentation, every AGENTS.md, and the NIP
// validator). The version ledger is public so that the version tools work; it
// keeps its canonical path. Installation and update read none of these files.
const {version,archive:internalArchive} = checkReleaseVersion(projectRoot);
const publicArchive=process.argv.includes('--public');
const archive=publicArchive ? internalArchive.replace(/\.zip$/,'-public.zip') : internalArchive;
const publicLedger='.internal/releases/versions.json';
const internalOnly=rel=>{
  // Folders on the way to the ledger are walked; only the ledger is kept.
  if(rel===publicLedger || publicLedger.startsWith(`${rel}/`)) return false;
  return rel==='.internal' || rel.startsWith('.internal/') || rel==='AGENTS.md' || rel.endsWith('/AGENTS.md') || rel==='src/tools/check-nips.mjs';
};
const outFlag=process.argv.indexOf('--out-dir');
if (outFlag>=0 && (!process.argv[outFlag+1] || process.argv[outFlag+1].startsWith('--'))) {
  throw Error('--out-dir needs a directory path');
}
const outDir=path.resolve(outFlag>=0 ? process.argv[outFlag+1] : path.join(projectRoot,'release-out'));
const filename=path.join(outDir,archive);
mkdirSync(outDir,{recursive:true});
if (existsSync(filename) || existsSync(filename+'.sha256'))
  throw Error(`Version ${version} was already packaged at ${filename}. Bump VERSION before making another ZIP; never overwrite a release.`);
const skipDirs=new Set(['node_modules','.git','release-out','dist','dist-server','dist-compose','dist-ndk-preview','dist-distribution','mnt','coverage','.angular','.cache','__pycache__','.nelvi','.idea','build-cache','nelvi-build-output','dist-release','dist-desktop']);
const skipNames=new Set(['.DS_Store','Thumbs.db','.env','.env.local','.env.production']);
// These are generated packages, regardless of location or local build history.
const generatedExtension=/\.(?:zip|tar|gz|tgz|xz|zst|exe|dmg|vsix|napp|nservice|naddon|nbundle|nxb|nar|nelvi|nlib|msi|appimage|deb|rpm|o|obj|a|lib|so(?:\.[0-9.]+)?|dylib|dll|wasm|class|jar|pyc)$/i;
const compiledMagic=data=>{
  const head=data.subarray(0,4).toString('hex');
  return ['7f454c46','cffaedfe','feedfacf','cefaedfe','feedface','cafebabe','bebafeca','cafebabf','bfbafeca','0061736d'].includes(head) ||
    data.subarray(0,2).toString('hex')==='4d5a' ||
    data.subarray(0,8).toString('ascii')==='!<arch>\n' ||
    ['504b0304','504b0506','504b0708'].includes(head) ||
    ((data[0] >> 5) === 5 && data.includes(Buffer.from('formatVersion')) &&
      ['nelvi.app','nelvi.service','nelvi.addon','nelvi.bundle'].some(format=>data.includes(Buffer.from(format))));
};
const entries=[];
const collect=(directory,relative='')=>{
  for(const dirent of readdirSync(directory,{withFileTypes:true}).sort((a,b)=>a.name.localeCompare(b.name,'en'))){
    if(skipNames.has(dirent.name) || (dirent.name.startsWith('.env.') && !['.env.example','.env.template'].includes(dirent.name))) continue;
    const rel=relative?`${relative}/${dirent.name}`:dirent.name;
    if(publicArchive && internalOnly(rel)) continue;
    if(dirent.isDirectory()) {
      if(!skipDirs.has(dirent.name) && !['bin','data','.vscode'].includes(rel) && !dirent.name.startsWith('.nelvi-go-build-') && !dirent.name.startsWith('.nelvi-source-build-') && !dirent.name.startsWith('.nelvi-build.')) collect(path.join(directory,dirent.name),rel);
    } else if(dirent.isFile()) {
      if(generatedExtension.test(dirent.name)) continue;
      const absolute=path.join(directory,dirent.name);
      const info=statSync(absolute);
      if(info.size>32*1024*1024) throw Error(`Unexpectedly large release input: ${rel}`);
      // ZIPs must retain executable install/update entry points on Unix/macOS.
      // Older source ZIPs lost all mode bits; restore known shell entrypoints
      // even when repackaging an extracted previous build.
      const executable=(info.mode&0o111)!==0 || rel==='nelvi' || rel.endsWith('.sh');
      const data=readFileSync(absolute);
      if(compiledMagic(data)) throw Error(`Unexpected compiled or archived release input: ${rel}`);
      entries.push({name:`Nelvi-${version}/${rel}`,data,unixMode:0o100000|(executable?0o755:0o644)});
    } else if(dirent.isSymbolicLink()) {
      throw Error(`Release inputs cannot include symlinks: ${rel}`);
    }
  }
};
collect(projectRoot);
// An exclusion must never silently remove the canonical source/build inputs.
const names=new Set(entries.map(entry=>entry.name));
for(const required of ['VERSION','AGENTS.md','.env.example','.internal/documentation/NELVI-REGELWERK.md',
  '.internal/releases/versions.json','nelvi.sh','host/go.mod','host/tools/build.sh',
  'src/backend/go.mod','src/backend/cmd/nelvi-nar/repository.go','src/backend/internal/coreapps/coreapps.go',
  'src/apps/admin-center/app.json','src/distributions/nelvi/distribution.json',
  'src/examples/nar/source/example-notes.napp.json','src/tools/build-source-artifacts.sh',
  'src/package-lock.json','docker/core/Dockerfile','docker/file-service/Dockerfile',
  'ndk/go.mod','src/sdk/nexa/nelvi.nxsh','ndk/internal/compatibility/contracts/functions.json']) {
  if(publicArchive && internalOnly(required)) continue;
  if(!names.has(`Nelvi-${version}/${required}`)) throw Error(`Missing required release source: ${required}`);
}
if(publicArchive && entries.some(entry=>internalOnly(entry.name.slice(`Nelvi-${version}/`.length))))
  throw Error('Public archive must not contain internal development material');
const crcTable=Array.from({length:256},(_,i)=>{
  let c=i;
  for(let k=0;k<8;k++) c=c&1 ? 0xEDB88320^(c>>>1) : c>>>1;
  return c>>>0;
});
const crc32=data=>{
  let crc=0xFFFFFFFF;
  for(const byte of data)crc=crcTable[(crc^byte)&255]^(crc>>>8);
  return (crc^0xFFFFFFFF)>>>0;
};
const chunks=[],centers=[];
let offset=0;
const put=buffer=>{chunks.push(buffer);offset+=buffer.length;};
for(const entry of entries){
  const name=Buffer.from(entry.name,'utf8');
  const compressed=deflateRawSync(entry.data,{level:9});
  const crc=crc32(entry.data);
  const localOffset=offset;
  const local=Buffer.alloc(30);
  local.writeUInt32LE(0x04034b50,0);
  local.writeUInt16LE(20,4);
  local.writeUInt16LE(0x0800,6);
  local.writeUInt16LE(8,8);
  local.writeUInt32LE(crc,14);
  local.writeUInt32LE(compressed.length,18);
  local.writeUInt32LE(entry.data.length,22);
  local.writeUInt16LE(name.length,26);
  put(local);put(name);put(compressed);
  const center=Buffer.alloc(46);
  center.writeUInt32LE(0x02014b50,0);
  center.writeUInt16LE((3<<8)|20,4); // Unix creator: extraction can honor executable mode bits
  center.writeUInt16LE(20,6);
  center.writeUInt16LE(0x0800,8);
  center.writeUInt16LE(8,10);
  center.writeUInt32LE(crc,16);
  center.writeUInt32LE(compressed.length,20);
  center.writeUInt32LE(entry.data.length,24);
  center.writeUInt16LE(name.length,28);
  center.writeUInt32LE((entry.unixMode<<16)>>>0,38);
  center.writeUInt32LE(localOffset,42);
  centers.push(center,name);
}
const centralOffset=offset;
for(const center of centers)put(center);
const end=Buffer.alloc(22);
end.writeUInt32LE(0x06054b50,0);
end.writeUInt16LE(entries.length,8);
end.writeUInt16LE(entries.length,10);
end.writeUInt32LE(offset-centralOffset,12);
end.writeUInt32LE(centralOffset,16);
put(end);
// Exclusive create prevents an accidental replay using the same version.
const data=Buffer.concat(chunks);
let fd;
try {
  fd=openSync(filename,'wx');
  writeSync(fd,data);
} finally {if(fd!==undefined)closeSync(fd);}
const digest=createHash('sha256').update(data).digest('hex');
writeFileSync(filename+'.sha256',`${digest}  ${archive}\n`,{flag:'wx'});
console.log(`Created ${filename} (${entries.length} files, ${data.length} bytes, SHA-256 ${digest})`);
