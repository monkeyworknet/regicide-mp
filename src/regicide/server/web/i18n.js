// The translation runtime: keyed copy, plural categories, locale-aware numbers and
// dates.
//
// Copy is data: `web/i18n/<id>.json`, one flat map per locale with keys namespaced by
// area (`board.play_again`, `error.seat_required`), fetched once at boot by
// loadCatalogues(). English is the default locale and the fallback: a key missing from
// the active catalogue is answered from `en`, and a key missing from `en` too comes back
// as the key itself — a missing string is visible and never an exception, because it
// shows up mid-render on a live table.
//
// English is also bundled rather than awaited: `web/i18n/en.js` is generated from
// en.json and imported here, so `t()` answers before any fetch has resolved, and under
// `node --test`, where nothing fetches a catalogue at all. A generated ES module rather
// than a JSON import because a JSON import attribute is not supported by every browser
// this ships to; the module needs no fetch and no new dependency.
//
// Rendering is the caller's job, and its rule is `textContent` (or `.value`), never
// `innerHTML`: a catalogue is writable by anyone who can edit a JSON file, so this
// module returns text and only text.
//
// None of this needs a DOM, which is how the whole surface is tested from node.
//
// A count-carrying message is plural: pass `{ count }` and the key is looked up as
// `<key>.<category>` using the active locale's own `Intl.PluralRules` categories (`one`
// for English, `one`/`few`/`many` for Polish, and so on), then `<key>.other`, then the
// bare key. Numbers inside a message are formatted for the active locale, so a
// `{count}` of 1234 is "1,234 cards played" — not the hand-formatted string the board
// builds today.

import en from './i18n/en.js';

export const DEFAULT_LOCALE = 'en';

// The shipped catalogues, in the order Settings will offer them. `en-XA` is the
// pseudo-locale (the Android private-use convention): it is generated from en.json with
// every vowel accented and every string padded, so any text that still reads as plain
// English is a string nobody has extracted yet.
export const SHIPPED_LOCALES = ['en', 'en-XA'];

// Where loadCatalogues() fetches from: `web/i18n/<id>.json`, served beside index.html.
export const CATALOGUE_BASE = 'i18n';

const catalogues = new Map();
let active = DEFAULT_LOCALE;
const pluralRules = new Map();
const formatters = new Map();

// registerCatalogues installs already-parsed catalogues — the boot fetch calls it, and
// so do the tests. Each map is copied and frozen, because a JSON file that reaches this
// point is finished data and a catalogue that changes under a render is a bug.
export function registerCatalogues(byId) {
  for (const [id, entries] of Object.entries(byId || {})) {
    if (!entries || typeof entries !== 'object') continue;
    catalogues.set(id, Object.freeze({ ...entries }));
  }
  return [...catalogues.keys()];
}

// English is installed at module load, from the bundled catalogue, so the default locale
// and the fallback are present synchronously. loadCatalogues() keeps fetching every
// shipped locale, English included: the boot path is unchanged, that request returns the
// same bytes, and the bundled copy is what answers until it lands.
registerCatalogues({ [DEFAULT_LOCALE]: en });

// catalogue(id) is the loaded flat map for that locale, or null when it is not loaded.
// Defaults to the active one: this is what the literal scan and the coverage check of
// the gate stage will read.
export function catalogue(id = active) {
  return catalogues.get(id) || null;
}

// setLocale switches the active catalogue and returns the locale that is active
// afterwards. An id with no loaded catalogue is not an error and changes nothing: a
// stale preference in localStorage must not leave the page with no strings at all, so
// the return value — not a throw — is how a caller learns the switch did not happen.
export function setLocale(id) {
  if (typeof id === 'string' && catalogues.has(id)) active = id;
  return active;
}

export function locale() {
  return active;
}

// t is the lookup. `key` is `area.name`; `params` fills `{name}` placeholders and, when
// it carries a finite numeric `count`, selects the plural category.
export function t(key, params) {
  const name = typeof key === 'string' ? key : '';
  if (!name) return '';
  const count = Number.isFinite(params && params.count) ? params.count : null;
  const message = lookupAll(name, count);
  return interpolate(message === undefined ? name : message, params);
}

// formatNumber and formatDate key Intl off the active locale. Both return '' for a
// value they cannot format rather than throwing: a broken score or a missing timestamp
// should leave a gap on the screen, not blank the screen.
export function formatNumber(value, options) {
  const number = typeof value === 'number' ? value : Number(value);
  if (!Number.isFinite(number)) return '';
  return getFormatter('number', active, options).format(number);
}

export function formatDate(value, options) {
  const date = value instanceof Date ? value : new Date(value);
  if (Number.isNaN(date.getTime())) return '';
  return getFormatter('date', active, options).format(date);
}

// loadCatalogues fetches every shipped catalogue at boot and registers it. A failed
// fetch is loud here — a page with no catalogue renders keys, and that should be a
// startup error in the console, not a mystery sentence in the UI.
export async function loadCatalogues(base = CATALOGUE_BASE, ids = SHIPPED_LOCALES) {
  if (typeof fetch !== 'function') throw new Error('i18n: loadCatalogues needs fetch');
  const loaded = await Promise.all(ids.map(async (id) => {
    const response = await fetch(`${base}/${id}.json`);
    if (!response.ok) throw new Error(`i18n: ${base}/${id}.json answered ${response.status}`);
    return [id, await response.json()];
  }));
  return registerCatalogues(Object.fromEntries(loaded));
}

// lookupAll answers from the active locale, then from English. The count is resolved
// against each locale's own plural rules, so a fallback sentence is grammatical in the
// language it is actually written in.
function lookupAll(key, count) {
  const message = lookupOne(active, key, count);
  if (message !== undefined) return message;
  if (active === DEFAULT_LOCALE) return undefined;
  return lookupOne(DEFAULT_LOCALE, key, count);
}

function lookupOne(id, key, count) {
  if (count !== null) {
    const category = rulesFor(id).select(count);
    const byCategory = entry(id, `${key}.${category}`);
    if (byCategory !== undefined) return byCategory;
    // `other` is the one category CLDR requires, so a catalogue that ships fewer forms
    // than its language needs still answers rather than falling through to the key.
    const other = entry(id, `${key}.other`);
    if (other !== undefined) return other;
  }
  return entry(id, key);
}

function entry(id, key) {
  const entries = catalogues.get(id);
  if (!entries || !Object.prototype.hasOwnProperty.call(entries, key)) return undefined;
  return typeof entries[key] === 'string' ? entries[key] : undefined;
}

function interpolate(message, params) {
  if (!params) return message;
  return message.replace(/\{(\w+)\}/g, (placeholder, name) => {
    if (!Object.prototype.hasOwnProperty.call(params, name)) return placeholder;
    const value = params[name];
    if (typeof value === 'number') return formatNumber(value);
    return value === null || value === undefined ? placeholder : String(value);
  });
}

function rulesFor(id) {
  let rules = pluralRules.get(id);
  if (!rules) {
    try {
      rules = new Intl.PluralRules(id);
    } catch {
      // A tag Intl rejects still renders; it just resolves plurals as the default
      // locale does. The catalogue, not Intl, is the source of the text.
      rules = new Intl.PluralRules(DEFAULT_LOCALE);
    }
    pluralRules.set(id, rules);
  }
  return rules;
}

function getFormatter(kind, id, options) {
  const key = `${kind}|${id}|${options ? JSON.stringify(options) : ''}`;
  let formatter = formatters.get(key);
  if (!formatter) {
    formatter = kind === 'number'
      ? new Intl.NumberFormat(id, options)
      : new Intl.DateTimeFormat(id, options);
    formatters.set(key, formatter);
  }
  return formatter;
}
