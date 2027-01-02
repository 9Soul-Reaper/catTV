// Minify the web UI sources into desktop/webui/min/ (esbuild is the only dev
// dependency; install it with `npm i esbuild` or point ESBUILD_PATH at it).
// pack_embed.go and android/scripts/build-apk.sh prefer these files when they
// exist, so the readable sources in assets/ stay untouched.
const esbuildPath = process.env.ESBUILD_PATH || 'esbuild';
const { transform } = await import(esbuildPath);
import { mkdirSync, readdirSync, readFileSync, writeFileSync, existsSync } from 'node:fs';
import { dirname, join, relative } from 'node:path';

const root = join(dirname(new URL(import.meta.url).pathname.replace(/^\/([A-Za-z]:)/, '$1')), '..', 'desktop', 'webui');
const minRoot = join(root, 'min');
const jobs = [];
for (const dir of ['assets/js']) {
  const abs = join(root, dir);
  if (!existsSync(abs)) continue;
  for (const f of readdirSync(abs)) if (f.endsWith('.js') && !f.endsWith('.min.js')) jobs.push([join(dir, f), 'js']);
}
jobs.push(['assets/css/app.css', 'css']);

let raw = 0, out = 0;
for (const [rel, loader] of jobs) {
  const src = readFileSync(join(root, rel), 'utf8');
  const res = await transform(src, { loader, minify: true, legalComments: 'none', charset: 'utf8', format: loader === 'js' ? 'esm' : undefined });
  const dst = join(minRoot, rel);
  mkdirSync(dirname(dst), { recursive: true });
  writeFileSync(dst, res.code);
  raw += Buffer.byteLength(src); out += Buffer.byteLength(res.code);
  console.log(rel, Buffer.byteLength(src), '->', Buffer.byteLength(res.code));
}
console.log('total', raw, '->', out, `(-${Math.round((1 - out / raw) * 100)}%)`);
