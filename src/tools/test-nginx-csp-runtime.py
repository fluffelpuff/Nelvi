from pathlib import Path
import re, subprocess, tempfile, os, signal, urllib.request, time
import sys
base=Path(sys.argv[1]).resolve() if len(sys.argv)>1 else Path(__file__).resolve().parents[2]
original=(base/'docker/frontend/nginx.conf').read_text()
policy=(base/'docker/frontend/security-headers.conf')
map_snips=[]
for name in ('frame','form'):
  part='frame_source' if name=='frame' else 'form_sources'
  match=re.search(r'map "\$\{NELVI_SYSTEM_UI_HOST\}" \$nelvi_system_ui_'+part+r' \{[\s\S]*?\n\}',original,re.S)
  assert match,(name,original[:700])
  map_snips.append(match.group(0))
for i,hostname in enumerate(('','surface.disabled.invalid','system.example.test')):
  with tempfile.TemporaryDirectory(prefix='nelvi-csp-nginx-') as d:
    cfg=Path(d)/'nginx.conf'
    maps='\n'.join(map_snips).replace('${NELVI_SYSTEM_UI_HOST}',hostname)
    cfg.write_text(f'''pid {d}/nginx.pid;\nevents {{ worker_connections 128; }}\nhttp {{\n {maps}\n server {{ listen 127.0.0.1:{18099+i}; server_name localhost;\n include {policy};\n location / {{ return 204; }}\n }}\n}}\n''')
    subprocess.run(['nginx','-t','-c',str(cfg)],check=True,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
    proc=subprocess.Popen(['nginx','-g','daemon off;','-c',str(cfg)],stdout=subprocess.PIPE,stderr=subprocess.PIPE)
    try:
      hdr=None
      for attempt in range(40):
        try:
          resp=urllib.request.urlopen('http://127.0.0.1:'+str(18099+i)+'/',timeout=0.5)
          hdr=resp.headers.get('Content-Security-Policy'); break
        except Exception:
          time.sleep(0.05)
      assert hdr, f'No CSP response; err={proc.poll()}'
      actions=re.search(r'form-action ([^;]+);',hdr).group(1)
      frames=re.search(r'frame-src ([^;]+)',hdr).group(1)
      assert actions== ("'self'" if i<2 else "'self' https://system.example.test"),(hostname,actions)
      assert frames==("'none'" if i<2 else 'https://system.example.test'),(hostname,frames)
      assert "script-src 'self'" in hdr and "'unsafe-inline'" not in re.search(r'script-src ([^;]+)',hdr).group(1)
      assert hdr.count('form-action')==1
      print('PASS:',hostname,'| form-action',actions,'| frame-src',frames,'| script-src self')
    finally:
      proc.terminate()
      try: proc.wait(timeout=3)
      except subprocess.TimeoutExpired:proc.kill()

# Backend-only gateway includes the same shared CSP but exposes no Surface.
# Its own safe variable defaults must compile in real Nginx without the SPA.
with tempfile.TemporaryDirectory(prefix='nelvi-csp-gateway-') as d:
  config=Path(d)/'nginx.conf'
  gateway=(base/'docker/gateway/nginx.conf').read_text()
  gateway=gateway.replace('listen 8080;', 'listen 127.0.0.1:18933;')
  gateway=gateway.replace('include /etc/nginx/nelvi/security-headers.conf;', f'include {policy};')
  config.write_text(f'pid {d}/nginx.pid; events {{ worker_connections 128; }} http {{\n' + gateway + '\n}\n')
  subprocess.run(['nginx','-t','-c',str(config)],check=True,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
  print('PASS: backend-only gateway compiles with shared CSP default variables')
