// Unit tests for the translation runtime (A9).
//
// The runtime is the part of i18n that can be proved without a browser: the fallback,
// the plural categories, the interpolation, the Intl number and date formatting, and
// the generated pseudo-locale. Extracting the game's own copy is a later slice, so
// these tests read the catalogues straight off disk — a key that is in `en.json` and
// not in the pseudo-locale would be exactly the kind of gap this file is here to catch.
import test from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';

import {
  CATALOGUE_BASE, DEFAULT_LOCALE, SHIPPED_LOCALES,
  catalogue, formatDate, formatNumber, loadCatalogues, locale, registerCatalogues,
  setLocale, t,
} from '../../regicide/server/web/i18n.js';

const I18N = new URL('../../regicide/server/web/i18n/', import.meta.url);
const catalogueURL = (id) => new URL(`${id}.json`, I18N);
const read = (id) => JSON.parse(readFileSync(catalogueURL(id), 'utf8'));

const EN = read('en');
const EN_XA = read('en-XA');
registerCatalogues({ en: EN, 'en-XA': EN_XA });

test('a key is looked up in the active catalogue', () => {
  assert.equal(setLocale(DEFAULT_LOCALE), 'en');
  assert.equal(t('board.play_again'), EN['board.play_again']);
  assert.equal(catalogue('en')['board.play_again'], EN['board.play_again']);
});

test('interpolation fills {name}, and a missing parameter leaves its placeholder', () => {
  setLocale(DEFAULT_LOCALE);
  assert.equal(t('board.watching', { name: 'Ada' }), 'Ada is playing');
  // A number is formatted for the locale on the way in, not spliced in raw.
  assert.equal(t('board.cards_played', { count: 1234 }), '1,234 cards played');
  assert.equal(t('board.watching'), '{name} is playing');
  assert.equal(t('board.seat_label', { seat: 3 }), 'Seat 3');
  // A plural key asked for with no count has no bare form, so the key shows — the same
  // visible failure a missing key gets, not a silent singular.
  assert.equal(t('board.cards_played'), 'board.cards_played');
});

test('a count-carrying key resolves the plural category, not an if/else on 1', () => {
  setLocale(DEFAULT_LOCALE);
  assert.equal(t('board.hand_size', { count: 1 }), '1 card in hand');
  assert.equal(t('board.hand_size', { count: 5 }), '5 cards in hand');
  // English puts 0 in `other`, and the runtime asks Intl rather than assuming it.
  assert.equal(t('board.hand_size', { count: 0 }), '0 cards in hand');
});

test('the categories are the active locale\'s, so a six-form language works too', () => {
  // Polish is the deliberate odd one: one / few / many / other. If the runtime
  // hardcoded English's two forms, `few` and `many` would both fall through to `other`.
  registerCatalogues({
    pl: {
      'board.cards_played.one': '{count} zagrana karta',
      'board.cards_played.few': '{count} zagrane karty',
      'board.cards_played.many': '{count} zagranych kart',
      'board.cards_played.other': '{count} zagranej karty',
    },
  });
  assert.equal(setLocale('pl'), 'pl');
  assert.equal(t('board.cards_played', { count: 1 }), '1 zagrana karta');
  assert.equal(t('board.cards_played', { count: 3 }), '3 zagrane karty');
  assert.equal(t('board.cards_played', { count: 5 }), '5 zagranych kart');
  assert.equal(t('board.cards_played', { count: 1.5 }), '1,5 zagranej karty');
  setLocale(DEFAULT_LOCALE);
});

test('a missing key falls back to English, and an unknown key comes back as itself', () => {
  registerCatalogues({ zz: { 'board.play_again': 'Jouer encore' } });
  setLocale('zz');
  assert.equal(t('board.play_again'), 'Jouer encore');
  // Absent from the active catalogue: English answers, and in English's plural forms.
  assert.equal(t('board.seat_label', { seat: 2 }), 'Seat 2');
  assert.equal(t('board.hand_size', { count: 2 }), '2 cards in hand');
  // Absent everywhere: the key, visibly, and no exception on a live table.
  assert.equal(t('missing.key'), 'missing.key');
  assert.equal(t(), '');
  assert.equal(t(42), '');
  setLocale(DEFAULT_LOCALE);
});

test('setLocale refuses a locale with no catalogue and reports the one still active', () => {
  setLocale(DEFAULT_LOCALE);
  assert.equal(setLocale('fr'), 'en');
  assert.equal(locale(), 'en');
  assert.equal(catalogue('fr'), null);
});

test('every English key survives the pseudo-locale, accented and padded', () => {
  const plain = /[aeiouAEIOU]/;
  assert.deepEqual(Object.keys(EN_XA).sort(), Object.keys(EN).sort());
  for (const key of Object.keys(EN)) {
    const english = EN[key];
    const pseudo = EN_XA[key];
    assert.notEqual(pseudo, english, `${key} is still plain English`);
    assert.match(pseudo, /[^\x00-\x7F]/, `${key} carries no non-ASCII text`);
    // Strip the placeholders and the pad, and no ASCII vowel is left: nothing readable
    // as English survives. That is what makes "not extracted" visible on screen.
    const body = pseudo.replace(/\{[^{}]*\}/g, '').replaceAll('·', '');
    assert.doesNotMatch(body, plain, `${key} still has a plain vowel: ${body}`);
    // Accented, not truncated: the pad is a real ~30 % of the string.
    assert.ok(pseudo.length >= Math.ceil(english.length * 1.3),
      `${key} was not padded: ${english.length} -> ${pseudo.length}`);
  }
});

test('the pseudo-locale keeps its placeholders, so it still interpolates', () => {
  setLocale('en-XA');
  assert.match(t('board.watching', { name: 'Ada' }), /^Ada ís pláyíng·+$/);
  assert.match(t('board.cards_played', { count: 2 }), /^2 cárds pláyéd·+$/);
  assert.match(t('board.seat_label', { seat: 1 }), /^Séát 1·+$/);
  setLocale(DEFAULT_LOCALE);
});

test('formatNumber and formatDate follow the active locale, and never throw', () => {
  setLocale(DEFAULT_LOCALE);
  assert.equal(formatNumber(1234.5), '1,234.5');
  assert.equal(formatDate(new Date('2026-12-01T12:00:00Z'), { dateStyle: 'medium', timeZone: 'UTC' }), 'Dec 1, 2026');
  // The same number in a locale that swaps the separators: this is the behaviour the
  // codebase has never had, since nothing in web/ used Intl before this module.
  registerCatalogues({ de: {} });
  setLocale('de');
  assert.equal(formatNumber(1234.5), '1.234,5');
  setLocale(DEFAULT_LOCALE);
  assert.equal(formatNumber('not a number'), '');
  assert.equal(formatDate('not a date'), '');
});

test('loadCatalogues fetches one flat JSON per shipped locale', async () => {
  const asked = [];
  const realFetch = globalThis.fetch;
  globalThis.fetch = async (url) => {
    asked.push(url);
    if (url.endsWith('en-XA.json')) return { ok: false, status: 404 };
    return { ok: true, json: async () => ({ 'board.play_again': 'from the wire' }) };
  };
  try {
    await assert.rejects(loadCatalogues(), /en-XA\.json answered 404/,
      'a catalogue that did not load must not pass silently');
    assert.deepEqual(asked, SHIPPED_LOCALES.map((id) => `${CATALOGUE_BASE}/${id}.json`));
  } finally {
    globalThis.fetch = realFetch;
    // This test overwrote the shipped catalogues on its way through; put them back so
    // the order the tests run in cannot change what the next one sees.
    registerCatalogues({ en: EN, 'en-XA': EN_XA });
  }
});

test('the pseudo-locale generator is idempotent, and the committed file is its output', () => {
  const script = fileURLToPath(new URL('../../../tools/assets/build_pseudo_locale.py', import.meta.url));
  const before = readFileSync(catalogueURL('en-XA'), 'utf8');
  const run = () => {
    const out = spawnSync('python3', [script], { encoding: 'utf8' });
    assert.equal(out.status, 0, out.stderr);
    return readFileSync(catalogueURL('en-XA'), 'utf8');
  };
  const first = run();
  assert.equal(first, run(), 'a second run on the same input changed the output');
  assert.equal(first, before, 'the committed catalogue is not what the generator produces');
  // And the run is not a no-op: the transform still moves the text.
  assert.notEqual(JSON.parse(first)['board.play_again'], EN['board.play_again']);
});
