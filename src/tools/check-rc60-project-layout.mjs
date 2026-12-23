import { existsSync, readFileSync } from 'node:fs';
const fail=m=>{throw new Error(m)};
const root='../';
for(const f of ['../compose.yml','../.env.example','../VERSION','../docker/core/Dockerfile','../docker/file-service/Dockerfile','../docker/frontend/Dockerfile','../.internal/documentation/archive/docs/NELVI-RC60-PROJECT-LAYOUT.md']) if(!existsSync(f)) fail(`missing project-root entry: ${f}`);
for(const f of ['package.json','angular.json','frontend/src/main.ts','backend/go.mod','apps','distributions','tools']) if(!existsSync(f)) fail(`missing source entry: ${f}`);
for(const forbidden of ['package.json','angular.json','backend','apps','distributions','tools']) if(existsSync(`../${forbidden}`)) fail(`source content leaked into project root: ${forbidden}`);
const compose=readFileSync('../compose.yml','utf8');
for(const dockerfile of ['../docker/core/Dockerfile','../docker/file-service/Dockerfile','../docker/frontend/Dockerfile']) { const docker=readFileSync(dockerfile,'utf8'); if(!docker.includes('COPY src/')) fail(`${dockerfile} does not build from src/`); }
console.log('OK  RC6.0 project/deployment root is separated from src workspace');
