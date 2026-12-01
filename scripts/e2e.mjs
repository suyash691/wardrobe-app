// Phone-viewport end-to-end: setup -> add item with photo -> see it in the grid.
// Usage: node scripts/e2e.mjs http://127.0.0.1:8080 [screenshot-dir]
// Needs playwright-core resolvable (npm i playwright-core) and a Playwright Chromium.
import { chromium, devices } from 'playwright-core';
import { writeFileSync, mkdirSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { createRequire } from 'node:module';

// axe-core audits every swept page against WCAG 2.1 level A (plus 2.0 A).
const axeSource = readFileSync(createRequire(import.meta.url).resolve('axe-core/axe.min.js'), 'utf8');

const base = process.argv[2] || 'http://127.0.0.1:8080';
const shots = process.argv[3] || '';
if (shots) mkdirSync(shots, { recursive: true });

// 1x1 red PNG; the server re-encodes to JPEG and makes a 400x400 thumb.
const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8DwHwAFBQIAX8jx0gAAAABJRU5ErkJggg==', 'base64');

// CHROME_PATH lets a host use an already-downloaded Chromium build.
const browser = await chromium.launch({ executablePath: process.env.CHROME_PATH || undefined });
// bypassCSP only so the axe script can be injected; the app's CSP is still asserted by the Go tests.
const ctx = await browser.newContext({ ...devices['Pixel 7'], locale: 'en-x-pseudo', bypassCSP: true });
const page = await ctx.newPage();
const snap = async (name) => shots && page.screenshot({ path: join(shots, name + '.png'), fullPage: true });
const fail = (msg) => { console.error('FAIL:', msg); process.exit(1); };

await page.goto(base + '/');
if (!page.url().endsWith('/setup')) fail('expected redirect to /setup, got ' + page.url());
await page.fill('input[name=household_name]', 'Home');
await page.fill('input[name=admin_name]', 'Ana');
await page.fill('input[name=email]', 'ana@example.com');
await page.fill('input[name=password]', 'correct horse battery');
await page.fill('input[name=password_confirm]', 'correct horse battery');
await snap('01-setup');
await page.click('button[type=submit]');
await page.waitForURL(base + '/');
await snap('02-home');

await page.goto(base + '/items/new');
await page.fill('input[name=name]', 'Black tee');
await page.selectOption('select[name=category_id]', '11');
await page.check('input[name=colors][value=black]');
await page.check('input[name=seasons][value=all]');
await page.fill('input[name=price]', '19.99');
await page.fill('input[name=tags]', 'basic, summer');
await page.setInputFiles('input[name=photos]', { name: 'tee.png', mimeType: 'image/png', buffer: png });
await snap('03-form');
await page.click('form.item-form button[type=submit]');
await page.waitForURL(/\/items\/\d+$/);
await snap('04-detail');

const thumbs = await page.locator('img[src*="?size=thumb"]').count();
if (thumbs !== 1) fail('expected 1 photo on detail, got ' + thumbs);
const img = page.locator('img[src*="?size=thumb"]').first();
const natural = await img.evaluate((el) => el.complete && el.naturalWidth ? [el.naturalWidth, el.naturalHeight] : new Promise((r) => { el.addEventListener('load', () => r([el.naturalWidth, el.naturalHeight]), { once: true }); el.scrollIntoView(); }));
if (natural[0] !== 400 || natural[1] !== 400) fail('thumb not 400x400: ' + natural);

const body = await page.textContent('body');
if (!body.includes('[')) fail('pseudo-locale not applied');
if (body.includes('⟦') || body.includes('<no value>')) fail('missing i18n key or argument rendered');
if (!body.includes('basic') || !body.includes('summer') || !body.includes('19.99')) fail('item facts missing');

await page.goto(base + '/items');
await snap('05-grid');
if ((await page.locator('.grid .card').count()) !== 1) fail('grid should show 1 card');
const viewport = page.viewportSize();
const overflow = await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth);
if (overflow) fail('horizontal overflow on phone viewport ' + JSON.stringify(viewport));

await page.fill('input[name=q]', 'black');
await page.click('.filters button[type=submit]');
if ((await page.locator('.grid .card').count()) !== 1) fail('search should keep 1 card');
await page.fill('input[name=q]', 'zzz');
await page.click('.filters button[type=submit]');
if ((await page.locator('.grid .card').count()) !== 0) fail('search zzz should show nothing');

// Wear + laundry + dashboard, then a layout sweep: every page at several
// widths must have a single vertical scroll and no sideways-scrolling box.
const itemUrl = page.url().match(/\/items\/\d+/) ? page.url() : null;
await page.goto(base + '/items');
const firstItem = await page.locator('.grid .card a').first().getAttribute('href');
await page.goto(base + firstItem);
await page.click('form[action$="/wear"].inline button');
await page.waitForURL(base + firstItem);
if (!(await page.textContent('body')).includes('1')) fail('wear count not shown');
await page.click('form[action="/items/bulk"] button');
await page.waitForURL(base + firstItem);
await page.goto(base + '/laundry');
if ((await page.locator('input[name=ids]').count()) !== 1) fail('laundry should list 1 item');
await page.goto(base + '/');
if ((await page.locator('.stats li').count()) < 5) fail('dashboard stats missing');

// Outfit, wishlist, lending, trash.
await page.goto(base + '/outfits/new?item=' + firstItem.split('/').pop());
await page.fill('input[name=name]', 'Friday');
await page.check('input[name=occasions][value=casual]');
await page.click('form.item-form button[type=submit]');
await page.waitForURL(/\/outfits\/\d+$/);
const outfitUrl = page.url().replace(base, '');
await page.click('form[action$="/wear"].inline button');
await page.waitForURL(base + outfitUrl);
await page.goto(base + '/wishlist');
await page.fill('input[name=name]', 'Wool coat');
await page.fill('input[name=price]', '199');
await page.click('form.panel button[type=submit]');
await page.waitForURL(base + '/wishlist');
if (!(await page.textContent('body')).includes('Wool coat')) fail('wish not listed');
await page.goto(base + firstItem);
await page.click('#loans summary');
await page.fill('form[action$="/lend"] input[name=borrower]', 'Cy');
await page.click('form[action$="/lend"] button[type=submit]');
await page.waitForURL(/#loans$/);
await page.goto(base + '/loans');
if (!(await page.textContent('body')).includes('Cy')) fail('loan not listed');
await page.click('form[action$="/return"] button');
await page.waitForURL(base + '/loans');

// Trip with packing, a reminder, a notification channel.
await page.goto(base + '/trips');
await page.fill('form[action="/trips"] input[name=name]', 'Lisbon');
await page.click('form[action="/trips"] button[type=submit]');
await page.waitForURL(/\/trips\/\d+$/);
const tripUrl = page.url().replace(base, '');
await page.check('input[name=item_ids]');
await page.click('form[action$="/items"] button[type=submit]');
await page.waitForURL(base + tripUrl);
await page.click('form[action$="/pack"] button');
await page.waitForURL(base + tripUrl);
if ((await page.locator('meter').first().getAttribute('value')) !== '1') fail('pack did not register');
await page.goto(base + '/reminders');
await page.fill('input[name=title]', 'Winter swap');
await page.fill('input[name=due_on]', '2026-10-01');
await page.click('form[action="/reminders"] button[type=submit]');
await page.waitForURL(base + '/reminders');
if (!(await page.textContent('body')).includes('Winter swap')) fail('reminder not listed');
await page.goto(base + '/account/notifications');
await page.selectOption('select[name=kind]', 'ntfy');
await page.fill('input[name=url]', 'https://ntfy.sh/wardrobe-e2e');
await page.click('form[action="/account/notifications"] button[type=submit]');
await page.waitForURL(base + '/account/notifications');

await page.goto(base + '/account/security');
await page.fill('input[name=token_name]', 'Home Assistant');
await page.click('form[action="/account/security/tokens"] button[type=submit]');
if (!/wt_[A-Za-z0-9_-]+/.test(await page.textContent('body'))) fail('API token not shown');
await page.goto(base + '/account/security');
if (!(await page.textContent('body')).includes('Home Assistant')) fail('API token not listed');

const pages = ['/', '/items', '/items?view=table', '/items?status=active&view=table', firstItem, firstItem + '/edit', '/items/new', '/laundry', '/locations', '/account', '/account/password', '/account/sessions', '/admin/users',
  '/outfits', '/outfits/new', outfitUrl, outfitUrl + '/edit', '/wishlist', '/loans', '/trash', '/trips', tripUrl, '/reminders', '/account/notifications', '/admin/backup',
  '/insights', '/insights/insurance', '/activity', '/labels?kind=locations', '/admin/settings', '/account/security', '/forgot', '/offline'];
// CSS-pixel viewports: phones 2020-2026 (HD+ and up), tablets, 1080p at
// 200/150/125/100 % scale, Apple laptops and displays at their defaults, and
// 1440p/4K at common scales.
const viewports = [
  { w: 360, h: 780, name: 'phone-360 (Galaxy A/S FHD+)' },
  { w: 375, h: 667, name: 'phone-375 (iPhone SE)' },
  { w: 390, h: 844, name: 'phone-390 (iPhone 12-14)' },
  { w: 393, h: 852, name: 'phone-393 (Pixel 7/8, iPhone 15 Pro)' },
  { w: 412, h: 915, name: 'phone-412 (Pixel 7 Pro)' },
  { w: 430, h: 932, name: 'phone-430 (iPhone Pro Max)' },
  { w: 480, h: 1040, name: 'phone-480 (Galaxy Ultra large text)' },
  { w: 768, h: 1024, name: 'tablet-768 (iPad portrait)' },
  { w: 820, h: 1180, name: 'tablet-820 (iPad 10)' },
  { w: 960, h: 540, name: '1080p @200%' },
  { w: 1024, h: 768, name: 'tablet-1024 (iPad landscape)' },
  { w: 1280, h: 720, name: '1080p @150%' },
  { w: 1440, h: 900, name: 'MacBook Air 13 (scaled)' },
  { w: 1470, h: 956, name: 'MacBook Air 13/15 default' },
  { w: 1512, h: 982, name: 'MacBook Pro 14 default' },
  { w: 1536, h: 864, name: '1080p @125%' },
  { w: 1707, h: 960, name: '1440p @150%' },
  { w: 1728, h: 1117, name: 'MacBook Pro 16 default' },
  { w: 1920, h: 1080, name: '1080p @100% / 4K @200%' },
  { w: 2240, h: 1260, name: 'iMac 24 default' },
  { w: 2560, h: 1440, name: '1440p @100% / 5K @200%' },
  { w: 3840, h: 2160, name: '4K @100%' },
];
const problems = [];
async function checkLayout(w, label) {
  const res = await page.evaluate(() => {
    const root = document.documentElement;
    const out = { pageOverflow: root.scrollWidth > root.clientWidth, scrollers: [] };
    for (const el of document.querySelectorAll('body *')) {
      if (el.closest('details:not([open]) > :not(summary)')) continue;
      const cs = getComputedStyle(el);
      const scrollsX = (cs.overflowX === 'auto' || cs.overflowX === 'scroll') && el.scrollWidth > el.clientWidth + 1;
      const scrollsY = (cs.overflowY === 'auto' || cs.overflowY === 'scroll') && el.scrollHeight > el.clientHeight + 1 && el.tagName !== 'TEXTAREA' && el.tagName !== 'SELECT';
      if (scrollsX || scrollsY) out.scrollers.push(el.tagName + (el.className ? '.' + el.className : ''));
      if (el.getBoundingClientRect().right > root.clientWidth + 1 && cs.position !== 'absolute') out.scrollers.push('offscreen:' + el.tagName + (el.className ? '.' + el.className : ''));
    }
    return out;
  });
  if (res.pageOverflow || res.scrollers.length) problems.push(`${w}px ${label}: ${res.pageOverflow ? 'page scrolls sideways; ' : ''}${res.scrollers.join(', ')}`);
  const header = await page.evaluate(() => {
    const nav = document.querySelector('.top nav');
    const first = nav && nav.querySelector('a, summary');
    return { h: document.querySelector('.top').getBoundingClientRect().height, vh: innerHeight, nav: nav ? nav.getBoundingClientRect().height : 0, row: first ? first.getBoundingClientRect().height : 0 };
  });
  if (header.h > header.vh * 0.3) problems.push(`${w}px ${label}: header takes ${Math.round(header.h)}px of ${header.vh}px`);
  if (header.row && header.nav > header.row * 1.5) problems.push(`${w}px ${label}: nav wraps to ${Math.round(header.nav / header.row)} lines`);
  if (shots && w === 393) await snap('sweep' + label.replace(/[^a-z0-9]+/gi, '_'));
  if (w === 393 || w === 1470) await checkA11y(w, label);
}
const a11y = [];
async function checkA11y(w, label) {
  await page.addScriptTag({ content: axeSource });
  const result = await page.evaluate(() => axe.run(document, { runOnly: { type: 'tag', values: ['wcag2a', 'wcag21a'] }, resultTypes: ['violations'] }));
  for (const v of result.violations) {
    a11y.push(`${w}px ${label}: [${v.id}] ${v.help} -> ${v.nodes.slice(0, 3).map((n) => n.target.join(' ')).join(' | ')}`);
  }
}
for (const { w, h } of viewports) {
  await page.setViewportSize({ width: w, height: h });
  for (const p of pages) {
    await page.goto(base + p);
    await checkLayout(w, p);
  }
  await page.goto(base + '/account/security');
  await page.click('form[action="/account/security/totp/begin"] button');
  if (!(await page.locator('img.qr').count())) fail('TOTP QR not shown');
  await checkLayout(w, '/account/security#totp-setup');
  await page.goto(base + '/items');
  await page.click('details.menu summary.who');
  await checkLayout(w, '/items#account-menu');
}
if (problems.length) fail('layout problems:\n  ' + problems.join('\n  '));
if (a11y.length) fail('WCAG 2.1 A violations:\n  ' + a11y.join('\n  '));

console.log('OK: setup, add item with photo, thumb 400x400, grid, search, wear, laundry, dashboard, pseudo-locale; single vertical scroll on', pages.length, 'pages across', viewports.length, 'viewports (' + viewports[0].w + '-' + viewports.at(-1).w + ' px); no WCAG 2.1 A violations');
await browser.close();
if (shots) writeFileSync(join(shots, 'OK'), 'ok\n');
