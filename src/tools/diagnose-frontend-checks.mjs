import {spawnSync} from 'node:child_process';
import {cpSync, existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, rmSync, symlinkSync, statSync, writeFileSync} from 'node:fs';
import {tmpdir} from 'node:os';
import path from 'node:path';

// Diagnostic companion to check:frontend. This never replaces the required
// fail-fast Docker/source-scope or Angular production gates. It executes the
// individual gates independently to show *all* currently visible failures.
const packageJson=JSON.parse(readFileSync(new URL('../package.json',import.meta.url),'utf8'));
const opts=process.argv.slice(2);
const requestedScript=opts.includes('--contracts')?'check:contracts':'check:frontend';
const chain=packageJson.scripts[requestedScript];
if (typeof chain!=='string' || !chain.length) throw Error(`${requestedScript} script is missing`);
const commands=chain.split(' && ');
const includes=opts.includes('--include-isolation');
const fullSource=opts.includes('--full-source')||requestedScript==='check:contracts';
const outAt=opts.indexOf('--output');
if (outAt>=0 && (!opts[outAt+1] || opts[outAt+1].startsWith('--'))) throw Error('--output needs a filename');
const outputFile=outAt>=0 ? opts[outAt+1] : null;
const timeoutAt=opts.indexOf('--timeout-ms');
const timeoutMs=timeoutAt>=0 ? Number(opts[timeoutAt+1]) : 60000;
if (!Number.isSafeInteger(timeoutMs) || timeoutMs<1000 || timeoutMs>300000) throw Error('timeout must be between 1000 and 300000 ms');
// A full-repository invocation gives false positives for frontend-only Docker
// boundary tests. By default run against the real frontend Docker COPY scope,
// not the full source tree. The official build-contract test still verifies
// that this staging view agrees with Docker and that npm deps are local.
const createFrontendStage=()=>{
  const dockerfile=path.resolve('../docker/frontend/Dockerfile');
  const source=readFileSync(dockerfile,'utf8').split(/^FROM\s+/im).slice(1,2)[0];
  if(!source)throw Error('frontend Docker build stage is missing');
  const copies=source.split(/\r?\n/).map(line=>line.trim().replace(/\s+/g,' ')).filter(line=>/^COPY\b/i.test(line));
  const stage=mkdtempSync(path.join(tmpdir(),'nelvi-frontend-diagnose-'));
  try {
    for(const instruction of copies){
      const tokens=instruction.split(' ').slice(1);
      const destination=tokens.pop();
      const count=tokens.length;
      if(!destination||!count)throw Error(`Unsupported frontend COPY: ${instruction}`);
      for(const pattern of tokens){
        const files=pattern==='docker/frontend/Dockerfile' ?
          [{name:path.basename(pattern),source:dockerfile}] : ( ()=>{
            if(!pattern.startsWith('src/'))throw Error(`Frontend COPY outside src/: ${pattern}`);
            const localPattern=pattern.slice(4);
            if(!localPattern.includes('*'))return [{name:path.basename(localPattern),source:path.resolve(localPattern)}];
            const [prefix,suffix]=localPattern.split('*');
            if(localPattern.includes('/') || localPattern.split('*').length!==2)throw Error(`Unsupported COPY glob: ${pattern}`);
            return readdirSync('.').filter(name=>name.startsWith(prefix)&&name.endsWith(suffix)).map(name=>({name,source:path.resolve(name)}));
          })();
        if(!files.length)throw Error(`Frontend COPY matched no files: ${pattern}`);
        for(const file of files){
          if(!existsSync(file.source))throw Error(`Missing frontend COPY source: ${file.source}`);
          const target=statSync(file.source).isDirectory() ? path.join(stage,destination) :
            (destination.endsWith('/') || count>1 || files.length>1 ? path.join(stage,destination,file.name) : path.join(stage,destination));
          mkdirSync(path.dirname(target),{recursive:true});
          cpSync(file.source,target,{recursive:true});
        }
      }
    }
    if(existsSync(path.resolve('node_modules')))symlinkSync(path.resolve('node_modules'),path.join(stage,'node_modules'),'dir');
    return stage;
  }catch(error){rmSync(stage,{recursive:true,force:true});throw error;}
};
const stage=fullSource?null:createFrontendStage();
const cwd=stage||process.cwd();
const results=[];
const checkpoint=()=>{
  if(!outputFile)return;
  const summary={passed:results.filter(x=>x.status==='passed').length,failed:results.filter(x=>x.status==='failed').length,notRun:results.filter(x=>x.status==='not-run').length,total:results.length};
  writeFileSync(outputFile,JSON.stringify({format:1,source:requestedScript,complete:false,summary,results},null,2)+'\n');
};
const isolationTest=/^node tools\/test-frontend-build-context\.mjs(?:\s|$)/;
console.log(`Diagnosing ${commands.length} frontend commands (${fullSource?'full source':'Docker COPY scope'}, independent execution).`);
for (const [index,command] of commands.entries()) {
  if (requestedScript==='check:frontend' && !includes && isolationTest.test(command)) {
    results.push({index:index+1,command,status:'not-run',reason:'nested Docker-source-scope contract (run via mandatory production gate)'});
    checkpoint();
    continue;
  }
  const start=Date.now();
  const result=spawnSync(command,{
    shell:true,cwd,encoding:'utf8',timeout:timeoutMs,
    env:{...process.env,...(isolationTest.test(command)?{NELVI_FRONTEND_SCOPE_CHILD:''}:{NELVI_FRONTEND_SCOPE_CHILD:'1'})},maxBuffer:8*1024*1024
  });
  const status=result.status===0&&!result.error ? 'passed':'failed';
  const combined=((result.stdout||'')+'\n'+(result.stderr||'')).trim();
  const record={index:index+1,command,status,exitCode:result.status,elapsedMs:Date.now()-start};
  if (status==='failed') {
    record.reason=result.error?.message||`exit ${result.status}`;
    record.outputTail=combined.slice(-4000);
    console.error(`FAIL [${index+1}/${commands.length}] ${command}\n${record.outputTail}\n`);
  } else console.log(`PASS [${index+1}/${commands.length}] ${command}`);
  results.push(record);
  checkpoint();
}
if(stage)rmSync(stage,{recursive:true,force:true});
const summary={passed:results.filter(x=>x.status==='passed').length,
  failed:results.filter(x=>x.status==='failed').length,
  notRun:results.filter(x=>x.status==='not-run').length,total:results.length};
const report={format:1,source:requestedScript,complete:true,summary,results};
if (outputFile)writeFileSync(outputFile,JSON.stringify(report,null,2)+'\n');
console.log('Frontend diagnostic summary:',JSON.stringify(summary));
console.log('Diagnostic only: always run the mandatory frontend source-isolation and Angular production gates for release.');
if (summary.failed)process.exitCode=1;
else if (summary.notRun)process.exitCode=2;
