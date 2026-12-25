"""Stage only LinkX desktop artifacts and refresh both visible SHA-256 values."""
import hashlib
import json
from pathlib import Path
import re
import shutil
from render_guide import render_guide

root = Path(__file__).resolve().parents[1]
version = json.loads((root / 'apps/desktop/src-tauri/tauri.conf.json').read_text())['version']
release = root / 'releases' / ('linkx-v' + version)
site = root / 'site'
dest = site / 'downloads'
dest.mkdir(exist_ok=True)
files = ['LinkX-macOS-arm64.dmg', 'LinkX-macOS-arm64.zip', 'LinkX-Windows-x64-Setup.exe', 'LinkX-EasyTier-source.tar.gz']
sums = {name: hashlib.sha256((release / name).read_bytes()).hexdigest() for name in files}
manifest = ''.join(f'{value}  {name}\n' for name, value in sums.items())
if (release / 'SHA256SUMS.txt').read_text() != manifest:
    raise SystemExit('Release checksum mismatch. Rebuild the packages before publishing.')
page = site / 'index.html'
html = page.read_text()
if f'LINKX · {version}' not in html:
    raise SystemExit('Website and client version mismatch.')
for name in (files[0], files[2]):
    if f'href="/downloads/{name}"' not in html:
        raise SystemExit('Missing download link for ' + name)
    pattern = r'(<code data-file="' + re.escape(name) + r'">)[^<]*(</code>)'
    html, count = re.subn(pattern, lambda m: m[1] + sums[name] + m[2], html)
    if count != 1:
        raise SystemExit('Expected exactly one checksum for ' + name)
if html.count('href="/guide.html"') < 2:
    raise SystemExit('Missing online guide links')
render_guide(release, site, version)
for name in [*files, 'SHA256SUMS.txt']:
    shutil.copyfile(release / name, dest / name)
page.write_text(html)
print('Prepared LinkX ' + version)
