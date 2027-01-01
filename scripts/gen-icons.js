// Regenerates every derived icon from branding/icon.svg:
//   - branding/icon.ico                         (Windows executable icon)
//   - android/app/src/main/res/mipmap-*/        (legacy + adaptive foreground PNGs)
//   - desktop/webui/assets/img/icon.svg         (copy used by the web UI)
//
// Usage: node scripts/gen-icons.js   (needs playwright-core + a Chromium/Edge binary)
const { chromium } = require('playwright-core');
const fs = require('fs');
const path = require('path');

const ROOT = path.resolve(__dirname, '..');
const BRAND = path.join(ROOT, 'branding');
const RES = path.join(ROOT, 'android/app/src/main/res');
const EDGE = process.env.BROWSER_PATH || 'C:/Program Files (x86)/Microsoft/Edge/Application/msedge.exe';

const iconSvg = fs.readFileSync(path.join(BRAND, 'icon.svg'), 'utf8').trim();
// Glyph = the aperture mark without the rounded background plate (for adaptive icons).
const glyphSvg = iconSvg
  .replace(/<rect width="256" height="256" rx="58"[^>]*\/>/, '')
  .replace(/<radialGradient id="glow"[\s\S]*?<\/radialGradient>/, '')
  .replace(/<circle[^>]*fill="url\(#glow\)"[^>]*\/>/, '');

async function render(browser, svg, size) {
  // Draw the SVG onto a canvas inside the page and export PNG data — no
  // screenshot involved, so transparent corners stay exact and it is fast.
  const ctx = await browser.newContext({ viewport: { width: 64, height: 64 } });
  const page = await ctx.newPage();
  const dataUrl = await page.evaluate(async ({ svg, size }) => {
    const blob = new Blob([svg], { type: 'image/svg+xml' });
    const url = URL.createObjectURL(blob);
    const img = new Image();
    await new Promise((res, rej) => { img.onload = res; img.onerror = rej; img.src = url; });
    const c = document.createElement('canvas');
    c.width = size; c.height = size;
    const g = c.getContext('2d');
    g.imageSmoothingEnabled = true; g.imageSmoothingQuality = 'high';
    g.drawImage(img, 0, 0, size, size);
    URL.revokeObjectURL(url);
    return c.toDataURL('image/png');
  }, { svg: svg.replace(/width="256" height="256"/, ''), size });
  await ctx.close();
  return Buffer.from(dataUrl.split(',')[1], 'base64');
}

function buildIco(entries) {
  // entries: [{size, png}] sorted ascending. PNG-compressed ICO entries.
  const header = Buffer.alloc(6);
  header.writeUInt16LE(0, 0); header.writeUInt16LE(1, 2); header.writeUInt16LE(entries.length, 4);
  const dir = Buffer.alloc(16 * entries.length);
  let offset = 6 + dir.length;
  entries.forEach((e, i) => {
    const o = i * 16;
    dir.writeUInt8(e.size >= 256 ? 0 : e.size, o);
    dir.writeUInt8(e.size >= 256 ? 0 : e.size, o + 1);
    dir.writeUInt8(0, o + 2); dir.writeUInt8(0, o + 3);
    dir.writeUInt16LE(1, o + 4); dir.writeUInt16LE(32, o + 6);
    dir.writeUInt32LE(e.png.length, o + 8);
    dir.writeUInt32LE(offset, o + 12);
    offset += e.png.length;
  });
  return Buffer.concat([header, dir, ...entries.map(e => e.png)]);
}

(async () => {
  const browser = await chromium.launch({ executablePath: EDGE, headless: true, args: ['--no-sandbox'] });

  // 1) Windows .ico
  const icoSizes = [16, 24, 32, 48, 64, 128, 256];
  const icoEntries = [];
  for (const s of icoSizes) icoEntries.push({ size: s, png: await render(browser, iconSvg, s) });
  fs.writeFileSync(path.join(BRAND, 'icon.ico'), buildIco(icoEntries));
  console.log('wrote branding/icon.ico', fs.statSync(path.join(BRAND, 'icon.ico')).size, 'bytes');

  // 2) Android legacy mipmaps
  const legacy = { 'mipmap-mdpi': 48, 'mipmap-hdpi': 72, 'mipmap-xhdpi': 96, 'mipmap-xxhdpi': 144, 'mipmap-xxxhdpi': 192 };
  for (const [dir, size] of Object.entries(legacy)) {
    const target = path.join(RES, dir);
    fs.mkdirSync(target, { recursive: true });
    const png = await render(browser, iconSvg, size);
    fs.writeFileSync(path.join(target, 'ic_launcher.png'), png);
    if (dir === 'mipmap-xxxhdpi') fs.writeFileSync(path.join(target, 'ic_launcher_round.png'), png);
  }
  // 3) Android adaptive foreground (glyph on transparent canvas, 108dp density buckets)
  const fg = { 'mipmap-mdpi': 108, 'mipmap-hdpi': 162, 'mipmap-xhdpi': 216, 'mipmap-xxhdpi': 324, 'mipmap-xxxhdpi': 432 };
  for (const [dir, size] of Object.entries(fg)) {
    const png = await render(browser, glyphSvg, size);
    fs.writeFileSync(path.join(RES, dir, 'ic_launcher_foreground.png'), png);
  }
  // 4) Linux / README raster previews
  fs.writeFileSync(path.join(BRAND, 'icon-256.png'), await render(browser, iconSvg, 256));
  fs.writeFileSync(path.join(BRAND, 'icon-512.png'), await render(browser, iconSvg, 512));
  await browser.close();
  fs.copyFileSync(path.join(BRAND, 'icon.svg'), path.join(ROOT, 'desktop/webui/assets/img/icon.svg'));
  console.log('icons regenerated');
})();
