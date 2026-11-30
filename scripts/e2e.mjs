// Phone-viewport end-to-end: setup -> add item with photo -> see it in the grid.
// Usage: node scripts/e2e.mjs http://127.0.0.1:8080 [screenshot-dir]
// Needs playwright-core resolvable (npm i playwright-core) and a Playwright Chromium.
import { chromium, devices } from 'playwright-core';
import { writeFileSync, mkdirSync } from 'node:fs';
import { join } from 'node:path';

const base = process.argv[2] || 'http://127.0.0.1:8080';
const shots = process.argv[3] || '';
if (shots) mkdirSync(shots, { recursive: true });

// 1x1 red PNG; the server re-encodes to JPEG and makes a 400x400 thumb.
const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8DwHwAFBQIAX8jx0gAAAABJRU5ErkJggg==', 'base64');

// CHROME_PATH lets a host use an already-downloaded Chromium build.
const browser = await chromium.launch({ executablePath: process.env.CHROME_PATH || undefined });
const ctx = await browser.newContext({ ...devices['Pixel 7'], locale: 'en-x-pseudo' });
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
const natural = await img.evaluate((el) => [el.naturalWidth, el.naturalHeight]);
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
const widths = [320, 412, 768, 1280];
const problems = [];
async function checkLayout(w, label) {
  const res = await page.evaluate(() => {
    const root = document.documentElement;
    const out = { pageOverflow: root.scrollWidth > root.clientWidth, scrollers: [] };
    for (const el of document.querySelectorAll('body *')) {
      const cs = getComputedStyle(el);
      const scrollsX = (cs.overflowX === 'auto' || cs.overflowX === 'scroll') && el.scrollWidth > el.clientWidth + 1;
      const scrollsY = (cs.overflowY === 'auto' || cs.overflowY === 'scroll') && el.scrollHeight > el.clientHeight + 1 && el.tagName !== 'TEXTAREA' && el.tagName !== 'SELECT';
      if (scrollsX || scrollsY) out.scrollers.push(el.tagName + (el.className ? '.' + el.className : ''));
      if (el.getBoundingClientRect().right > root.clientWidth + 1 && cs.position !== 'absolute') out.scrollers.push('offscreen:' + el.tagName + (el.className ? '.' + el.className : ''));
    }
    return out;
  });
  if (res.pageOverflow || res.scrollers.length) problems.push(`${w}px ${label}: ${res.pageOverflow ? 'page scrolls sideways; ' : ''}${res.scrollers.join(', ')}`);
  if (shots && w === 412) await snap('sweep' + label.replace(/[^a-z0-9]+/gi, '_'));
}
for (const w of widths) {
  await page.setViewportSize({ width: w, height: 800 });
  for (const p of pages) {
    await page.goto(base + p);
    await checkLayout(w, p);
  }
  await page.goto(base + '/account/security');
  await page.click('form[action="/account/security/totp/begin"] button');
  if (!(await page.locator('img.qr').count())) fail('TOTP QR not shown');
  await checkLayout(w, '/account/security#totp-setup');
}
if (problems.length) fail('layout problems:\n  ' + problems.join('\n  '));

console.log('OK: setup, add item with photo, thumb 400x400, grid, search, wear, laundry, dashboard, pseudo-locale; single vertical scroll on', pages.length, 'pages at', widths.join('/'), 'px');
await browser.close();
if (shots) writeFileSync(join(shots, 'OK'), 'ok\n');
