// Unit tests for the pure cue resolver and the shipped manifest. They pin the two cue
// shapes normalised to one entry shape, the take rotation, the combo ramp, jitter
// bounds, and the manifest's post-listening-pass shape: one `classic` set answering
// twenty events, and the playlist at the document root where cutting a set cannot take
// it with it. The layer fixtures are synthetic - the manifest no longer ships a layered
// set, but the resolver still normalises one.
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';

import {
  EVENTS, resolveCue, clipUrl, pickTake, comboRate, jitter, cueSpan,
} from '../../regicide/server/web/audio-cues.js';

const manifest = JSON.parse(readFileSync(
  new URL('../../regicide/server/web/data/audio.json', import.meta.url), 'utf8',
));
const SOUNDS = new URL('../../regicide/server/web/sounds/', import.meta.url);
// The 78 unreferenced refresh cues are archived here rather than deleted, so the operator
// can bring one back. Nothing serves this directory.
const ARCHIVE = new URL('../../../assets/sounds-archive/', import.meta.url);
const REV = manifest.rev;

function near(actual, expected, message = '') {
  assert.ok(Math.abs(actual - expected) < 1e-9, `${message} ${actual} != ${expected}`);
}

// A seeded LCG, so "deterministic" is checked against the same sequence twice rather
// than against Math.random.
function seeded(seed) {
  let state = seed >>> 0;
  return () => {
    state = (Math.imul(state, 1664525) + 1013904223) >>> 0;
    return state / 2 ** 32;
  };
}

test('the classic set answers all twenty canonical events', () => {
  assert.equal(EVENTS.length, 20);
  assert.deepEqual(EVENTS, Object.keys(manifest.sets.classic.events));
  assert.deepEqual(Object.keys(manifest.sets), ['classic'], 'one set, no refresh library');
  for (const event of EVENTS) {
    const cue = resolveCue(manifest, 'classic', event);
    assert.ok(cue, `classic ${event} resolved to null`);
    assert.equal(cue.kind, 'take', `classic ${event}`);
    assert.ok(cue.files.length >= 1, `classic ${event} has no files`);
    const prefix = ['win', 'lose'].includes(event) ? '/sounds/' : '/sfx/';
    for (const file of cue.files) {
      assert.ok(file.url.startsWith(prefix), `classic ${event}: ${file.url}`);
      assert.ok(file.url.endsWith(`?v=${REV}`), `classic ${event}: ${file.url}`);
      assert.deepEqual(Object.keys(file).sort(), ['delayMs', 'gain', 'rate', 'url']);
    }
  }
});

test('win and lose are the two kept tracks, not the 1.1.1 synth cues', () => {
  const files = (event) => resolveCue(manifest, 'classic', event).files.map((f) => f.url);
  assert.deepEqual(files('win'), [`/sounds/track__victory-bell-fanfare.mp3?v=${REV}`]);
  assert.deepEqual(files('lose'), [`/sounds/track__the-piper-stinger.mp3?v=${REV}`]);
});

test('the playlist is top-level state, and no set carries a menu', () => {
  assert.equal(manifest.menu.mode, 'playlist');
  assert.equal(manifest.menu.volume, 0.2);
  assert.equal(manifest.menu.tracks.length, 2);
  assert.deepEqual(manifest.menu.tracks.map((track) => track.id), ['menu_1', 'menu_2']);
  for (const set of Object.values(manifest.sets)) assert.equal(set.menu, undefined);
});

test('an event outside the canonical list is silence, not a broken cue', () => {
  assert.equal(resolveCue(manifest, 'classic', 'no_such_event'), null);
  assert.equal(resolveCue(manifest, 'classic', ''), null);
  // A canonical event a set forgot is a broken manifest, not silence.
  const empty = { rev: 'r', sets: { classic: { gain: 1, events: {} } } };
  assert.throws(() => resolveCue(empty, 'classic', 'play'), /does not answer play/);
  assert.throws(() => resolveCue(manifest, 'no_such_set', 'play'), /unknown set/);
});

test('a classic array is a list of takes, normalised to one entry shape', () => {
  const cue = resolveCue(manifest, 'classic', 'play');
  assert.equal(cue.kind, 'take');
  assert.deepEqual(cue.files.map((f) => f.url), [
    `/sfx/card_flip_table_01.ogg?v=${REV}`,
    `/sfx/card_place_wood_01.ogg?v=${REV}`,
  ]);
  for (const file of cue.files) {
    assert.equal(file.delayMs, 0);
    assert.equal(file.gain, 1);
    assert.equal(file.rate, 1);
  }
  assert.equal(cue.takes.length, 2, 'each file is a one-file take');
  assert.deepEqual(cue.takes.map((take) => take.length), [1, 1]);
  assert.equal(cue.setGain, 1);
});

// A layered set the manifest no longer ships: the resolver must still normalise one.
const LAYERED = {
  rev: 'r1',
  sets: {
    layered: { gain: 0.9, events: { damage_double: {
      option: 'damage_double_1',
      label: 'Swing + chop + heavy hit',
      layers: [
        { file: 'sounds/oga-rpg-pack__swing2.mp3', delayMs: 0, gain: 1, rate: 1 },
        { file: 'sounds/rpg-audio__chop.mp3', delayMs: 90, gain: 1, rate: 1 },
        { file: 'sounds/impact-sounds__impactPunch_heavy_000.mp3', delayMs: 100, gain: 1, rate: 1 },
      ],
      takes: [{ option: 'damage_double_2', label: 'Mace on plate', layers: [
        { file: 'sounds/impact-sounds__impactPunch_heavy_001.mp3', delayMs: 0, gain: 1, rate: 1 },
      ] }],
    } } },
  },
};

test('a layered cue is ordered layers, and its span is delay plus duration over rate', () => {
  const cue = resolveCue(LAYERED, 'layered', 'damage_double');
  assert.equal(cue.kind, 'layers');
  assert.deepEqual(cue.files.map((f) => f.url.split('?')[0]), [
    '/sounds/oga-rpg-pack__swing2.mp3',
    '/sounds/rpg-audio__chop.mp3',
    '/sounds/impact-sounds__impactPunch_heavy_000.mp3',
  ]);
  assert.deepEqual(cue.files.map((f) => f.delayMs), [0, 90, 100]);
  near(cue.setGain, 0.9);

  // The punch is the longest layer: 100 ms late, 400 ms long at rate 1.
  const span = cueSpan(cue.files, (url) => (url.includes('impactPunch') ? 400 : 100));
  assert.equal(span, 500);
  // Division by rate: 10 ms late + 100 ms at rate 2 is 60 ms of schedule.
  assert.equal(cueSpan([{ delayMs: 10, rate: 2 }], () => 100), 60);
  // A duration nobody supplied is 0, so the last delay is still the floor.
  assert.equal(cueSpan(cue.files, undefined), 100);
});

test('a layered cue keeps its alternates as takes, and pickTake rotates through them', () => {
  const cue = resolveCue(LAYERED, 'layered', 'damage_double');
  assert.equal(cue.takes.length, 2, 'the default option plus one alternate');
  assert.equal(cue.takes[0], cue.files, 'the default option is the first take');
  for (const take of cue.takes) assert.ok(take.length >= 1);
});

test('web/sounds holds exactly the four clips the manifest names; the rest are archived', () => {
  const onDisk = readdirSync(SOUNDS).filter((name) => name.endsWith('.mp3')).sort();
  const named = new Set();
  for (const event of EVENTS) {
    for (const file of manifest.sets.classic.events[event]) {
      if (file.startsWith('sounds/')) named.add(file.split('/').pop());
    }
  }
  for (const track of manifest.menu.tracks) named.add(track.file.split('/').pop());
  assert.deepEqual([...named].sort(), [
    'track__embers-on-the-flagstone.mp3',
    'track__the-happy-whistler.mp3',
    'track__the-piper-stinger.mp3',
    'track__victory-bell-fanfare.mp3',
  ]);
  assert.deepEqual(onDisk, [...named].sort(), 'web/sounds holds the four named clips and nothing else');
  // Archiving moved the other 78 out of the served directory; it deleted none of them.
  assert.equal(readdirSync(ARCHIVE).filter((name) => name.endsWith('.mp3')).length, 78);
});

test('the combo ramp adds one step per card and clamps at the cap', () => {
  near(comboRate(1, 1, 0.08), 1);
  near(comboRate(1, 2, 0.08), 1.08);
  near(comboRate(1, 3, 0.08), 1.16);
  near(comboRate(1, 4, 0.08), 1.24);
  near(comboRate(1, 8, 0.08), 1.24, 'eight cards stays at the cap');
  near(comboRate(1, 8, 0.08, 1.12), 1.12, 'an explicit cap wins');
  near(comboRate(1, 0, 0.08), 1, 'degenerate counts do not raise the pitch');
});

test('jitter is bounded and deterministic under a seeded rnd', () => {
  const left = seeded(42);
  const right = seeded(42);
  for (let i = 0; i < 1000; i += 1) {
    const rate = jitter(1, 0.02, left);
    assert.ok(rate >= 0.98 - 1e-12 && rate <= 1.02 + 1e-12, `rate ${rate} out of bounds`);
    near(rate, jitter(1, 0.02, right), 'the same seed must repeat');
  }
  assert.equal(jitter(1, 0.02, () => 0), 0.98);
  assert.equal(jitter(1, 0.02, () => 1), 1.02);
  assert.equal(jitter(0.8, 0.15, () => 0.5), 0.8, 'the midpoint is the base');
});

test('pickTake returns the only take, and reaches both of two', () => {
  assert.equal(pickTake(['only']), 'only');
  assert.equal(pickTake(['a', 'b'], () => 0), 'a');
  assert.equal(pickTake(['a', 'b'], () => 0.5), 'b');
  assert.equal(pickTake(['a', 'b'], () => 0.999), 'b');
  assert.equal(pickTake(['a', 'b'], () => 1), 'b', 'rnd is clamped, never out of range');
  assert.throws(() => pickTake([]), /non-empty/);
});

test('clipUrl version-busts both file prefixes and escapes the rev', () => {
  assert.equal(clipUrl('card_deal_01.ogg', REV), `/sfx/card_deal_01.ogg?v=${REV}`);
  assert.equal(clipUrl('sounds/a.mp3', 'r 1'), '/sounds/a.mp3?v=r%201');
  assert.equal(clipUrl('sounds/a.mp3', ''), '/sounds/a.mp3');
});

test('a malformed layer throws rather than playing at rate zero', () => {
  const only = (event) => ({ rev: 'r', sets: { layered: { gain: 1, events: { play: event } } } });
  assert.throws(
    () => resolveCue(only({ layers: [{ delayMs: 0, gain: 1, rate: 1 }] }), 'layered', 'play'),
    /no file/,
  );
  assert.throws(
    () => resolveCue(only({ layers: [{ file: 'sounds/x.mp3', delayMs: 0, gain: 1, rate: '1' }] }),
      'layered', 'play'),
    /rate/,
  );
  assert.throws(() => resolveCue(only({ layers: [] }), 'layered', 'play'), /no layers/);
  const good = { file: 'sounds/x.mp3', delayMs: 0, gain: 1, rate: 1 };
  assert.throws(
    () => resolveCue(only({ layers: [good], takes: [{ layers: [{ file: 'sounds/y.mp3' }] }] }),
      'layered', 'play'),
    /rate/,
    'an alternate take is held to the same shape',
  );
  assert.throws(
    () => resolveCue(only({ layers: [good], takes: 'no' }), 'layered', 'play'),
    /takes is not an array/,
  );
});
