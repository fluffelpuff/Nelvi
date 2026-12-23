#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
if [[ ${1:-} == --prepare-lab ]]; then
  [[ $# == 2 && -d $2 && ! -L $2 ]] || exit 2
  TEMP=$2
else
  TEMP=$(mktemp -d)
fi
if [[ ${1:-} != --prepare-lab ]]; then trap 'rm -rf "$TEMP"' EXIT; fi
mkdir -p "$TEMP/vectors"
(cd ../host && NELVI_NGW_VECTORS="$TEMP/vectors" go test -count=1 -run 'TestNGWProducerVectors|TestNGWCompressedVectors|TestPrivatePCMPlaybackAndCaptureDenied' ./internal/services/native-runtime/{ngs,nms})
if [[ -x node_modules/.bin/tsc ]]; then TSC=node_modules/.bin/tsc; elif command -v tsc >/dev/null; then TSC=$(command -v tsc); elif [[ ${1:-} == --prepare-lab ]]; then npm ci --no-audit --no-fund && TSC=node_modules/.bin/tsc; else echo "TypeScript compiler unavailable" >&2; exit 1; fi
"$TSC" --ignoreConfig --allowJs --strict --target es2022 --module es2022 --moduleResolution bundler --lib es2022,dom --outDir "$TEMP/build" frontend/src/app/apps/runtime/ngw/*.ts tools/native-graphics/ngw-browser-test.ts tools/native-graphics/ngw-lab-test.ts tools/native-graphics/ngw-protocol-test.ts
if [[ ${1:-} == --prepare-lab ]]; then
  if [[ $(go env GOOS) == linux ]]; then
    (cd ../host && go test -count=1 ./internal/services/native-runtime/nwc)
    echo "NWC: Unix-Socket-Regression auf dem Linux-Host bestanden (kein Docker-Livetest)"
  else
    echo "NWC: Linux-Socket-Regression auf diesem Host nicht ausgeführt"
  fi
  exit 0
fi
# Run the cross-language protocol fixtures independently of browser startup.
NELVI_NGW_TEST_DIR="$TEMP" node --input-type=module <<'JS'
import {readFileSync} from 'node:fs';
import {pathToFileURL} from 'node:url';
const root=process.env.NELVI_NGW_TEST_DIR;
const {names,testProtocol,testIdleRendererLoss,testRTCControl,testBrowserRTCPeer,testLiveRTCFallback,compressedNames,testCompressed}=await import(pathToFileURL(`${root}/build/tools/native-graphics/ngw-protocol-test.js`));
const vectors=names.map(n=>new Uint8Array(readFileSync(`${root}/vectors/${n}.bin`)));
testProtocol(vectors);
testCompressed(compressedNames.map(n=>new Uint8Array(readFileSync(`${root}/vectors/${n}.bin`))));
console.log("PASS Go/TypeScript exact zlib, negotiated geometry and malformed zlib rejection");
testRTCControl(vectors);
await testBrowserRTCPeer();
await testLiveRTCFallback(vectors);
console.log("PASS browser RTC signaling, channel lifecycle, cross-lane input fence and complete damage-loss recovery (API doubles)");
await testIdleRendererLoss(vectors);
console.log("PASS simulated idle GL context loss, cached frame fallback and stale callback rejection");
const {verifyPixels,labVersion,pixelMismatch,classifyReadback,summarizeReadback,probeReference}=await import(pathToFileURL(`${root}/build/tools/native-graphics/ngw-lab-test.js`));
if(labVersion!==readFileSync('../VERSION','utf8').trim()) throw Error('NGW compiled version mismatch');
verifyPixels(vectors[9],130,129,vectors[9],'canvas2d','Full');
const bad=vectors[9].slice();bad[4]^=1;
let mismatch=false;try{verifyPixels(bad,130,129,vectors[9],'canvas2d','Full');}catch(e){if(!String(e).includes('canvas2d Full:')||!String(e).includes('(1,0)')||!String(e).includes('Soll RGBA')||!String(e).includes('Ist RGBA'))throw e;mismatch=true;}
if(!mismatch)throw Error('Pixel mismatch was accepted');
const exact={backend:"canvas2d",status:"exact",detail:"exact"},noisy={backend:"canvas2d",status:"mismatch",detail:"252 pixels"},broken={backend:"canvas2d",status:"error",detail:"read failed"};
const diff=pixelMismatch(bad,130,129,vectors[9],"canvas2d","Full");
if(diff.count!==1||!diff.first.includes("(1,0)"))throw Error("Mismatch accounting failed");
const classify=(m,r)=>classifyReadback("canvas2d","Full",m,r);
if(classify(undefined,exact).status!=="passed"||classify(diff,exact).status!=="failed"||classify(diff,noisy).status!=="unverified"||classify(undefined,noisy).status!=="unverified"||classify(diff,broken).status!=="failed")throw Error("Readback status incorrectly classified");
if(summarizeReadback([classify(undefined,exact),classify(diff,noisy)])!=="unverified"||summarizeReadback([classify(diff,exact),classify(diff,noisy)])!=="failed")throw Error("Overall status masked a failure");
let invalidShape=false;try{pixelMismatch(bad.slice(1),130,129,vectors[9],"canvas2d","Full");}catch{invalidShape=true;}if(!invalidShape)throw Error("Invalid shape accepted");
// Exercise the actual independent Canvas API adapter with deterministic simulated browser readback. This is not a browser test.
let noise=252,fill="",cleared=false;globalThis.document={createElement(){return {width:0,height:0,getContext(kind){if(kind!=="2d")throw Error("Wrong reference API");return {set fillStyle(v){fill=v;},fillRect(x,y,w,h){cleared=x===0&&y===0&&w===256&&h===256;},getImageData(){const data=new Uint8ClampedArray(256*256*4);for(let i=0;i<data.length;i+=4){data.set([17,34,i/4<noise?50:51,255],i);}return {data};}};}};}};
const noisyProbe=await probeReference("canvas2d");if(noisyProbe.status!=="mismatch"||!noisyProbe.detail.includes("252 von 65536")||fill!=="#112233"||!cleared)throw Error("Independent noisy reference not detected");
noise=0;if((await probeReference("canvas2d")).status!=="exact")throw Error("Exact reference not recognized");
console.log("PASS independent reference classification, strict mismatch and simulated Canvas readback (not real browser)");
console.log('PASS Go/TypeScript graphics, RTC reassembly and PCM protocol vectors');
console.log('PASS compiled NGW version and strict pixel mismatch diagnostic (not a browser render test)');
JS
if [[ ${1:-} == --protocol-only ]]; then exit 0; fi
# Keep the relative module layout from tsc; vectors are resolved relative to document URL.
printf '<!doctype html><meta charset="utf-8"><body data-result="PENDING"><script type="module" src="./build/tools/native-graphics/ngw-browser-test.js"></script>' > "$TEMP/index.html"
BROWSER=${NELVI_TEST_BROWSER:-$(command -v chromium)}
# Test uses an isolated browser profile, no account, network or real media device.
timeout 30s "$BROWSER" --headless --no-sandbox --disable-dev-shm-usage --allow-file-access-from-files --enable-unsafe-webgpu --use-angle=swiftshader --enable-unsafe-swiftshader --user-data-dir="$TEMP/profile" --virtual-time-budget=12000 --dump-dom "file://$TEMP/index.html" > "$TEMP/result" 2> "$TEMP/browser.log" || { cat "$TEMP/browser.log"; exit 1; }
cat "$TEMP/result"
grep -q 'data-result="PASS"' "$TEMP/result"
