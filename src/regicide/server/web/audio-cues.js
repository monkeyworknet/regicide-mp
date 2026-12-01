// Pure cue resolution for both sound sets: no DOM, no Audio, no fetch.
//
// `audio.json` v2 stores `classic` as an array of Ogg takes and `refresh` as an object
// with authored layers. resolveCue normalises both to one entry shape - every playable
// file as { url, delayMs, gain, rate } - so playback code never branches on the set
// name. The distinction it does keep is `kind`: a `take` cue is a list of alternatives
// (pick one), a `layers` cue is a list of sounds that play together. `takes` carries
// every playable option with the default first, which is where pickTake rotates: a
// classic event has one take per file, a refresh event has its chosen layers plus the
// auditioned alternates from `takes`.

export const EVENTS = Object.freeze([
  'play', 'setup', 'draw', 'suffer', 'combo', 'shield', 'heal', 'damage',
  'damage_double', 'enemy_attack', 'enemy_reveal', 'tier', 'defeat', 'recruit',
  'jester_flip', 'turn_end', 'yield', 'win', 'lose', 'leaderboard',
]);

const COMBO_RATE_CAP = 1.24;

// A changed clip must be a new URL: /sounds/ and /sfx/ are cached for a day, so the
// manifest's `rev` is the cache-buster. Classic files are bare names under /sfx/;
// refresh files already carry their "sounds/" prefix in the manifest.
export function clipUrl(file, rev) {
  const path = file.startsWith('sounds/') || file.startsWith('sfx/') ? `/${file}` : `/sfx/${file}`;
  return rev ? `${path}?v=${encodeURIComponent(rev)}` : path;
}

// One of the takes, deterministic for a supplied rnd. A one-file list always returns
// that file; a two-file list reaches both at rnd 0 and rnd just under 1.
export function pickTake(files, rnd = Math.random) {
  if (!Array.isArray(files) || files.length === 0) {
    throw new TypeError('pickTake: need a non-empty list of takes');
  }
  const pick = Math.max(0, Math.min(files.length - 1, Math.floor(rnd() * files.length)));
  return files[pick];
}

// The combo pitch ramp: one extra step per card beyond the first, clamped. The cap is
// a rate, not a multiplier, so 1588 Hz cannot become a dog whistle.
export function comboRate(base, cards, step, cap = COMBO_RATE_CAP) {
  const count = Math.max(1, Math.floor(Number(cards)) || 1);
  const raised = base + step * (count - 1);
  return Math.min(cap, Math.max(base, raised));
}

// Bounded jitter for a take cue: base +/- spread, symmetric around base. The caller
// supplies rnd so tests are seeded; authored layers never take this path (their rate
// and gain are the authored ones).
export function jitter(base, spread, rnd = Math.random) {
  const amount = Math.abs(spread);
  const value = base + (rnd() * 2 - 1) * amount;
  return Math.max(base - amount, Math.min(base + amount, value));
}

// How long a cue occupies the schedule: the last layer's delay plus its duration at
// its rate. Durations are an argument (milliseconds), never a decode, so this stays
// pure. A missing duration counts as 0 - the delay alone is still a useful floor.
export function cueSpan(files, durationOf) {
  let span = 0;
  for (const file of files) {
    const durationMs = typeof durationOf === 'function' ? durationOf(file.url) : durationOf?.[file.url];
    const known = Number.isFinite(durationMs) ? durationMs : 0;
    span = Math.max(span, file.delayMs + known / file.rate);
  }
  return span;
}

function cueEntry(layer, where, rev) {
  if (layer === null || typeof layer !== 'object' || Array.isArray(layer)) {
    throw new TypeError(`${where}: a layer must be an object`);
  }
  if (typeof layer.file !== 'string' || layer.file === '') {
    throw new TypeError(`${where}: a layer has no file`);
  }
  const delayMs = layer.delayMs ?? 0;
  const gain = layer.gain ?? 1;
  const rate = layer.rate;
  if (typeof rate !== 'number' || !Number.isFinite(rate) || rate <= 0) {
    throw new TypeError(`${where}: layer rate ${String(rate)} is not a positive number`);
  }
  if (typeof delayMs !== 'number' || !Number.isFinite(delayMs) || delayMs < 0) {
    throw new TypeError(`${where}: layer delayMs ${String(delayMs)} is not a number >= 0`);
  }
  if (typeof gain !== 'number' || !Number.isFinite(gain)) {
    throw new TypeError(`${where}: layer gain ${String(gain)} is not a number`);
  }
  return { url: clipUrl(layer.file, rev), delayMs, gain, rate };
}

function takeLayers(layers, where, rev) {
  if (!Array.isArray(layers) || layers.length === 0) {
    throw new TypeError(`${where}: no layers`);
  }
  return layers.map((layer, i) => cueEntry(layer, `${where} layer ${i}`, rev));
}

function classicFiles(files, where, rev) {
  if (files.length === 0) throw new TypeError(`${where}: no takes`);
  return files.map((file, i) => {
    if (typeof file !== 'string' || file === '') {
      throw new TypeError(`${where}: take ${i} has no file`);
    }
    return { url: clipUrl(file, rev), delayMs: 0, gain: 1, rate: 1 };
  });
}

// null for an event outside the canonical list: silence is the correct answer to a
// name nobody authored. A canonical event missing from the chosen set is a broken
// manifest, not silence, so that throws.
export function resolveCue(manifest, setId, event) {
  if (typeof event !== 'string' || !EVENTS.includes(event)) return null;
  const set = manifest?.sets?.[setId];
  if (set === null || typeof set !== 'object') {
    throw new TypeError(`resolveCue: unknown set ${String(setId)}`);
  }
  const entry = set.events?.[event];
  if (entry === undefined) {
    throw new Error(`resolveCue: the ${setId} set does not answer ${event}`);
  }
  const rev = manifest.rev;
  const setGain = Number.isFinite(set.gain) ? set.gain : 1;
  const where = `resolveCue: ${setId} ${event}`;

  if (Array.isArray(entry)) {
    const files = classicFiles(entry, where, rev);
    return { kind: 'take', setGain, files, takes: files.map((file) => [file]) };
  }
  if (entry === null || typeof entry !== 'object') {
    throw new TypeError(`${where}: a cue must be an array of takes or an object with layers`);
  }

  const files = takeLayers(entry.layers, where, rev);
  const takes = [files];
  if (entry.takes !== undefined) {
    if (!Array.isArray(entry.takes)) throw new TypeError(`${where}: takes is not an array`);
    entry.takes.forEach((take, i) => {
      if (take === null || typeof take !== 'object') {
        throw new TypeError(`${where}: take ${i} is not an object`);
      }
      takes.push(takeLayers(take.layers, `${where} take ${i}`, rev));
    });
  }
  return { kind: 'layers', setGain, option: entry.option, label: entry.label, files, takes };
}
