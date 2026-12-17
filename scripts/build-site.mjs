import { copyFile, lstat, mkdir, readFile, rm, stat, writeFile } from 'node:fs/promises';
import { createServer } from 'node:http';
import { dirname, extname, join, posix, relative, resolve, sep } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const output = join(root, 'dist', 'site');
const prefix = '/packetcode/';
const argumentsSet = new Set(process.argv.slice(2));

// Keep the publication boundary explicit. Local files and maintainer notes
// beside the manual must never get copied just because they share a folder.
const siteFiles = [
  'index.html', 'guide/index.html', '404.html', 'robots.txt', 'sitemap.xml',
  'assets/favicon.svg', 'assets/site.css', 'assets/site.js',
  'assets/social-card.png', 'assets/social-card.svg',
  'assets/fonts/DMSans-LICENSE.txt', 'assets/fonts/DMSans-Variable.ttf',
  'assets/fonts/InstrumentSerif-LICENSE.txt', 'assets/fonts/InstrumentSerif-Regular.ttf',
  'assets/fonts/InstrumentSerif-Italic.ttf',
];
const references = [
  'docs/packetcode-manual.html', 'docs/releases.md', 'docs/mcp-http-trust-contract.md',
  'README.md', 'CHANGELOG.md', 'LICENSE',
];
const captures = ['chat', 'approval', 'agents', 'models'];

// Keep links local in the offline manual. Only the published copies need
// repository URLs for documents outside the site's public file list.
function siteReference(source, text) {
  const repo = 'https://github.com/packetloss404/packetcode/blob/main/';
  const base = new URL(source, repo);
  const links = source.endsWith('.html')
    ? /(<a\b[^>]*?\bhref=["'])([^"']+)/gi
    : /(\]\(|\b(?:href|src)=["'])([^\s)"']+)/g;
  return text.replace(links, (match, start, href) => {
    if (/^(?:[a-z]+:|#|\/)/i.test(href)) return match;
    const url = new URL(href, base);
    const path = url.href.slice(repo.length).split(/[?#]/)[0];
    if (references.includes(path)) return match;
    if (captures.some(view => path === `docs/images/packetcode-${view}.jpg`)) {
      const image = posix.join('assets/screenshots', posix.basename(path));
      return start + posix.relative(posix.dirname(source), image) + url.search + url.hash;
    }
    return start + url.href;
  });
}

async function publishFile(source, destination) {
  let input = root;
  for (const part of source.split('/')) {
    input = join(input, part);
    if ((await lstat(input)).isSymbolicLink()) throw new Error(`Static site contains a symbolic link: ${input}`);
  }
  const target = join(output, destination);
  await mkdir(dirname(target), { recursive: true });
  if (source.endsWith('.md') || source === 'docs/packetcode-manual.html') {
    await writeFile(target, siteReference(source, await readFile(input, 'utf8')));
  } else {
    await copyFile(input, target);
  }
}

async function build() {
  // Delete only this project's generated website, never the release binaries
  // or other artifacts that may already be in dist/.
  await mkdir(dirname(output), { recursive: true });
  if ((await lstat(dirname(output))).isSymbolicLink()) throw new Error('Refusing to build through a linked dist directory.');
  await rm(output, { recursive: true, force: true });
  for (const file of siteFiles) await publishFile(`site/${file}`, file);
  for (const file of references) await publishFile(file, file);
  for (const view of captures) {
    const name = `packetcode-${view}.jpg`;
    await publishFile(`docs/images/${name}`, `assets/screenshots/${name}`);
  }
  await writeFile(join(output, '.nojekyll'), '');
  await stat(join(output, 'index.html'));
  await stat(join(output, 'guide', 'index.html'));
  console.log(`Built PacketCode website: ${relative(root, output)}`);
}

const contentTypes = {
  '.css': 'text/css; charset=utf-8',
  '.html': 'text/html; charset=utf-8',
  '.jpg': 'image/jpeg',
  '.js': 'text/javascript; charset=utf-8',
  '.json': 'application/json; charset=utf-8',
  '.md': 'text/plain; charset=utf-8',
  '.png': 'image/png',
  '.svg': 'image/svg+xml',
  '.txt': 'text/plain; charset=utf-8',
  '.ttf': 'font/ttf',
  '.webp': 'image/webp',
  '.woff': 'font/woff',
  '.woff2': 'font/woff2',
  '.xml': 'application/xml; charset=utf-8',
};

async function serve() {
  await stat(join(output, 'index.html'));
  const port = Number(process.env.SITE_PORT || 4177);
  if (!Number.isInteger(port) || port < 1 || port > 65535) throw new Error('SITE_PORT must be a valid port number.');
  const server = createServer(async (request, response) => {
    if (!['GET', 'HEAD'].includes(request.method)) {
      response.writeHead(405, { Allow: 'GET, HEAD' }).end();
      return;
    }
    try {
      const url = new URL(request.url, 'http://localhost');
      if (url.pathname === '/' || url.pathname === prefix.slice(0, -1)) {
        response.writeHead(302, { Location: prefix }).end();
        return;
      }
      if (!url.pathname.startsWith(prefix)) {
        response.writeHead(404).end('Not found');
        return;
      }
      let target = resolve(output, decodeURIComponent(url.pathname.slice(prefix.length)));
      if (target !== output && !target.startsWith(output + sep)) {
        response.writeHead(404).end('Not found');
        return;
      }
      const info = await stat(target);
      if (info.isDirectory()) {
        if (!url.pathname.endsWith('/')) {
          response.writeHead(302, { Location: url.pathname + '/' + url.search }).end();
          return;
        }
        target = join(target, 'index.html');
      }
      const body = await readFile(target);
      response.writeHead(200, {
        'Content-Type': contentTypes[extname(target)] || 'application/octet-stream',
        'Content-Length': body.length,
        'Cache-Control': 'no-store',
      });
      response.end(request.method === 'HEAD' ? undefined : body);
    } catch (error) {
      if (error.code === 'ENOENT' || error.code === 'ENOTDIR') {
        try {
          const body = await readFile(join(output, '404.html'));
          response.writeHead(404, { 'Content-Type': 'text/html; charset=utf-8' });
          response.end(request.method === 'HEAD' ? undefined : body);
        } catch {
          response.writeHead(404).end('Not found');
        }
      } else {
        response.writeHead(400).end('Bad request');
      }
    }
  });
  await new Promise((fulfill, reject) => {
    server.once('error', reject);
    server.listen(port, '127.0.0.1', fulfill);
  });
  console.log(`PacketCode preview: http://127.0.0.1:${port}${prefix}`);
}

try {
  if (!argumentsSet.has('--skip-build')) await build();
  if (argumentsSet.has('--serve')) await serve();
} catch (error) {
  console.error(`Website: ${error.message}`);
  process.exitCode = 1;
}
