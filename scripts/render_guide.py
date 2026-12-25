"""Build the online guide and the legacy text download from the same release."""
import hashlib
from html import escape
from pathlib import Path
import re


def paragraphs(lines):
    # The packaged README hard-wraps some sentences to fit text viewers.
    pending = ''
    for line in lines:
        text = line.strip()
        if not text:
            continue
        if pending and (pending.endswith(('。', '！', '？')) or re.match(r'^(?:•|\d+\. )', text)):
            yield pending
            pending = ''
        if pending and pending[-1].isascii() and text[0].isascii():
            pending += ' '
        pending += text
    if pending:
        yield pending


def render_guide(release: Path, site: Path, version: str):
    text = (release / 'README.txt').read_text(encoding='utf-8-sig')
    if not text.startswith((f'LinkX {version} · ', f'LinkX {version} 测试版 · ')) or '\ufffd' in text:
        raise ValueError('Unexpected README version or invalid characters')
    # Preserve the old URL for bookmarks and native text viewers.
    (site / 'downloads/README.txt').write_text(text, encoding='utf-8-sig')
    title, *sections = re.split(r'\n\s*\n', text.strip())
    toc, body = [], []
    for n, section in enumerate(sections, 1):
        heading, *lines = section.splitlines()
        if not lines:
            raise ValueError(f'Empty guide section: {heading}')
        label = escape(heading)
        toc.append(f'<a href="#part-{n}">{label}</a>')
        body.append(f'<section id="part-{n}"><h2><span>{n:02}</span>{label}</h2>')
        for paragraph in paragraphs(lines):
            line = escape(paragraph)
            if line.startswith('• '):
                line = re.sub(r'^• (\S+)  +', r'• <strong>\1</strong>　', line)
                body.append(f'<p class="point">{line[2:]}</p>')
            elif re.match(r'^\d+\. ', line):
                body.append(f'<p class="step">{line}</p>')
            else:
                body.append(f'<p>{line}</p>')
        body.append('</section>')
    css = hashlib.sha256((site / 'guide.css').read_bytes()).hexdigest()[:12]
    page = f'''<!doctype html>
<html lang="zh-CN">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width,initial-scale=1">
  <meta name="format-detection" content="telephone=no">
  <title>使用说明 · LinkX {escape(version)}</title>
  <link rel="stylesheet" href="/guide.css?v={css}">
</head>
<body id="top">
  <header><div class="wrap">
    <a class="brand" href="/" aria-label="LinkX 首页"><svg viewBox="0 0 48 48" aria-hidden="true">
      <g fill="none" stroke="currentColor" stroke-width="7" stroke-linecap="round" transform="rotate(-40 24 24)">
        <path d="M20 14H14a10 10 0 0 0 0 20h6M28 34h6a10 10 0 0 0 0-20h-6M16 24h16"/>
      </g></svg>LinkX</a>
    <a href="/#downloads">客户端下载</a>
  </div></header>
  <main class="wrap">
    <div class="intro"><h1>使用说明</h1><p>{escape(title)}</p></div>
    <nav aria-label="使用说明目录">{''.join(toc)}</nav>
    <article>{chr(10).join(body)}</article>
  </main>
  <footer class="wrap"><a href="/downloads/README.txt" download>下载文本版</a><a href="#top">返回顶部 ↑</a></footer>
</body>
</html>
'''
    (site / 'guide.html').write_text(page, encoding='utf-8')
