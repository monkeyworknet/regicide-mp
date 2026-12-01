// Unit tests for the AudioManager's playback rules: the voice ceiling, layer scheduling,
// the menu playlist, and the locked-context paths. There is no DOM and no sound device in
// `node --test`, so the AudioContext is a local stub: it records what started, when, at
// what rate and level, and it can refuse to start the way a browser does before a gesture.
// Everything asserted here is bookkeeping the manager owns - nothing needs a speaker.
import test from 'node:test';
import assert from 'node:assert/strict';

import { AudioManager } from '../../regicide/server/web/audio.js';
import { clipUrl } from '../../regicide/server/web/audio-cues.js';

const REV = 'test';

class StubSource {
  constructor(ctx) {
    this.ctx = ctx;
    this.buffer = null;
    this.playbackRate = { value: 1 };
    this.destination = null;
    this.onended = null;
    this.started = false;
    this.stopped = false;
  }

  connect(dest) {
    this.destination = dest;
    return dest;
  }

  start() {
    // What a browser does with a context the gesture has not unlocked.
    if (this.ctx.refuses) throw new Error('AudioContext was not allowed to start');
    this.started = true;
    this.ctx.sources.push(this);
  }

  stop() {
    this.stopped = true;
  }
}

class StubGain {
  constructor() {
    this.gain = { value: 1 };
    this.destination = null;
  }

  connect(dest) {
    this.destination = dest;
    return dest;
  }
}

class StubContext {
  constructor() {
    this.state = 'running';
    this.destination = {};
    this.sources = [];
    this.gains = [];
    this.refuses = false;
  }

  createGain() {
    const gain = new StubGain();
    this.gains.push(gain);
    return gain;
  }

  createDynamicsCompressor() {
    return { threshold: { value: 0 }, ratio: { value: 0 }, connect: (dest) => dest };
  }

  createBufferSource() {
    return new StubSource(this);
  }

  decodeAudioData() {
    return Promise.resolve({ duration: 1 });
  }

  resume() {
    return Promise.resolve();
  }
}

// Install the browser globals the manager reaches for, and hand back the one context it
// will create. Kept local to this file: the repo's js tests have no DOM and no harness.
function installAudio({ refuses = false } = {}) {
  const ctx = new StubContext();
  ctx.refuses = refuses;
  globalThis.window = {
    AudioContext: function StubAudioContext() {
      return ctx;
    },
    addEventListener() {},
    removeEventListener() {},
  };
  globalThis.localStorage = { getItem: () => null, setItem() {} };
  globalThis.fetch = async () => ({ ok: false });
  return ctx;
}

function uninstallAudio() {
  delete globalThis.window;
  delete globalThis.localStorage;
  delete globalThis.fetch;
}

function layeredEvent(...layers) {
  return { layers: layers.map(([name, delayMs, gain, rate = 1]) => ({ file: `sounds/${name}.mp3`, delayMs, gain, rate })) };
}

// The playlist is a document-level block, not a property of a set: a manifest names its
// menu once, at the root, and every set plays it.
function manifestWith(events, root = {}) {
  return { version: 2, rev: REV, defaultSet: 'refresh', ...root, sets: { refresh: { gain: 1, events } } };
}

// A decoded buffer for every clip the active set can play, so the manager's scheduling is
// synchronous in the tests and the assertions are about order, not about fetch timing.
function seedBuffers(mgr) {
  for (const url of mgr.clipUrls()) mgr.buffers.set(url, { duration: 1, url });
  return mgr;
}

const MENU = {
  mode: 'playlist',
  volume: 0.15,
  pauseMs: 4000,
  tracks: [
    { id: 'menu_1', file: 'sounds/embers.mp3' },
    { id: 'menu_2', file: 'sounds/whistler.mp3' },
  ],
};

// The state a tested manager is in after the first gesture: a context, an active set and
// every clip decoded. Anything earlier than that is the locked-context test's business.
async function manager(manifest, options = {}, setId = 'refresh') {
  const ctx = installAudio(options);
  const mgr = new AudioManager();
  mgr.manifest = manifest;
  mgr.setSoundSet(setId);
  seedBuffers(mgr);
  mgr.unlocked = true;
  await mgr.ensureContext();
  return { mgr, ctx };
}

// One macrotask hop: the settled microtasks of a playMusicTrack() chain have run by then.
function flush() {
  return new Promise((resolve) => setImmediate(resolve));
}

// Both sets, as they differ for cue timing: refresh carries the numbers the listening pass
// approved, classic carries none because it is the frozen 1.1.1 mix.
const BOTH_SETS = {
  version: 2,
  rev: REV,
  defaultSet: 'refresh',
  sets: {
    classic: { gain: 1, events: { combo: ['synth_combo.ogg'] } },
    refresh: {
      gain: 1,
      suitDelayMs: 150,
      comboRateStep: 0.08,
      events: { combo: layeredEvent(['pizz', 0, 0.8]) },
    },
  },
};

test('a layered cue plays each layer at its own delay, gain and rate', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  t.after(uninstallAudio);
  const { mgr, ctx } = await manager(manifestWith({
    play: layeredEvent(['slide', 0, 0.8], ['tap', 110, 0.6]),
  }));

  mgr.playAt('play', 0, { rate: 1.2 });
  assert.equal(ctx.sources.length, 1, 'only the delay-0 layer has started');
  assert.equal(ctx.sources[0].buffer.url, clipUrl('sounds/slide.mp3', REV));
  assert.equal(ctx.sources[0].playbackRate.value, 1.2, 'the schedule rate multiplies the authored one');
  assert.equal(ctx.sources[0].destination.gain.value, 0.8, 'the authored gain reaches the layer');

  t.mock.timers.tick(110);
  assert.equal(ctx.sources.length, 2, 'the delayed layer starts at its own delay');
  assert.equal(ctx.sources[1].buffer.url, clipUrl('sounds/tap.mp3', REV));
  assert.equal(ctx.sources[1].destination.gain.value, 0.6);
});

test('the combo cue climbs one step per extra card, capped', async (t) => {
  t.after(uninstallAudio);
  const { mgr, ctx } = await manager(BOTH_SETS);
  assert.deepEqual(mgr.cueTiming(), { suitDelayMs: 150, comboRateStep: 0.08 });

  mgr.playCombo(2);
  mgr.playCombo(4);
  mgr.playCombo(9);
  assert.deepEqual(
    ctx.sources.map((src) => src.playbackRate.value),
    [1.08, 1.24, 1.24],
    'one step per extra card, and nine cards stays at the cap',
  );
  assert.equal(ctx.sources[0].buffer.url, clipUrl('sounds/pizz.mp3', REV));
});

test('classic carries no combo step, so the combo is flat and on the instant', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  t.after(uninstallAudio);
  const { mgr, ctx } = await manager(BOTH_SETS);
  // 0.5 is the middle of every jitter band, so the take path's rate and gain are its own.
  mgr.rnd = () => 0.5;
  mgr.setSoundSet('classic');
  seedBuffers(mgr); // the classic clips are a different set of URLs
  assert.deepEqual(mgr.cueTiming(), { suitDelayMs: 0, comboRateStep: 0 }, 'a set with neither number is flat');

  mgr.playCombo(4, 150);
  assert.equal(ctx.sources.length, 0, 'the combo waits for its slot in the frame');
  t.mock.timers.tick(150);
  assert.equal(ctx.sources.length, 1);
  assert.equal(ctx.sources[0].buffer.url, clipUrl('synth_combo.ogg', REV));
  assert.equal(ctx.sources[0].playbackRate.value, 1, 'no ramp: the 1.1.1 rate');
  assert.equal(ctx.sources[0].destination.gain.value, 1, 'and the authored take gain');
});

test('the voice ceiling drops the lowest-gain pending layer', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  t.after(uninstallAudio);
  // Ten delayed layers fill the ceiling; one of them (0.2) is the quietest thing pending.
  // The event names are canonical, because an event outside the list is silence by design.
  const gains = [0.2, 0.4, 0.6, 0.8, 0.9, 0.5, 0.7, 0.3, 0.35, 0.45];
  const { mgr, ctx } = await manager(manifestWith({
    setup: layeredEvent(...gains.map((gain, i) => [`fill${i}`, 100, gain])),
    damage: layeredEvent(['loud', 10, 0.5]),
    shield: layeredEvent(['quiet', 10, 0.05]),
  }));

  mgr.play('setup');
  assert.equal(mgr.voices.size, 10, 'the ceiling is ten voices');
  assert.equal(mgr.maxVoices, 10);

  // 0.5 is louder than the quietest pending layer, so that layer makes room for it.
  mgr.play('damage');
  assert.equal(mgr.voices.size, 10, 'the new layer is admitted, not refused');
  // 0.05 is quieter than everything pending: this burst's own tail is the loser.
  mgr.play('shield');
  assert.equal(mgr.voices.size, 10);

  t.mock.timers.tick(400);
  const played = ctx.sources.map((src) => src.buffer.url);
  assert.equal(played.length, 10);
  assert.ok(!played.includes(clipUrl('sounds/fill0.mp3', REV)), 'the quietest pending layer is gone');
  assert.ok(played.includes(clipUrl('sounds/fill7.mp3', REV)), 'the next-quietest layer survived');
  assert.ok(played.includes(clipUrl('sounds/loud.mp3', REV)), 'the admitted layer plays');
  assert.ok(!played.includes(clipUrl('sounds/quiet.mp3', REV)), 'a quieter newcomer is dropped');
});

test('the menu playlist plays in order and wraps 1 -> 2 -> 1', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  t.after(uninstallAudio);
  const { mgr, ctx } = await manager(manifestWith({ play: layeredEvent(['slide', 0, 1]) }, { menu: MENU }));

  await mgr.startMenuMusic();
  assert.equal(mgr.musicTrack.id, 'menu_1');
  assert.equal(mgr.musicGain.gain.value, 0.15, 'the playlist volume is the manifest volume');
  assert.equal(ctx.sources.length, 1);

  ctx.sources.at(-1).onended();
  assert.notEqual(mgr.musicTimer, null, 'the pause between tracks is queued');
  t.mock.timers.tick(4000);
  await flush();
  assert.equal(mgr.musicTrack.id, 'menu_2');
  assert.equal(ctx.sources.length, 2);

  ctx.sources.at(-1).onended();
  t.mock.timers.tick(4000);
  await flush();
  assert.equal(mgr.musicTrack.id, 'menu_1', 'the end of the list wraps to the first track');
  assert.equal(ctx.sources.length, 3);
});

test('the playlist reads the manifest root, not the active set', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  t.after(uninstallAudio);
  // The menu block moved from `sets.activeSet.menu` to the document root, and a manager
  // still reading the set found no tracks - a silent home screen beside a manifest whose
  // playlist is right there. The root block is the only source, so a set that still
  // carries one is not played either.
  const { mgr, ctx } = await manager(manifestWith({ play: layeredEvent(['slide', 0, 1]) }, { menu: MENU }));
  assert.deepEqual(mgr.menu(), MENU, 'the root menu block is the playlist');
  await mgr.startMenuMusic();
  assert.equal(ctx.sources.length, 1, 'the playlist plays at the root block');
  assert.equal(mgr.musicGain.gain.value, 0.15, 'and its volume is what the music bus plays at');

  const setOnly = manifestWith({ play: layeredEvent(['slide', 0, 1]) });
  setOnly.sets.refresh.menu = MENU;
  const { mgr: stale } = await manager(setOnly);
  assert.equal(stale.menu(), null, 'a menu inside a set is not the playlist any more');
  await stale.startMenuMusic();
  assert.equal(stale.musicSource, null);
  assert.equal(stale.musicWanted, true, 'the want is still remembered, there is just nothing to play');
});

test('the volume slider scales the master gain every bus hangs under', async (t) => {
  t.after(uninstallAudio);
  // The Settings Volume row calls setVolume() on input. The three buses - cue voices, the
  // menu playlist and the end-sheet stinger - connect into that one master gain, so the
  // slider's one number is the whole of its effect. Before this release the handler only
  // wrote the draft, so the slider was cosmetic until Save.
  const { mgr, ctx } = await manager(manifestWith({ play: layeredEvent(['slide', 0, 1]) }, { menu: MENU }));
  const master = mgr.gain;
  assert.ok(master, 'the context made a master gain');
  assert.equal(mgr.ensureMusicBus().destination, master, 'the playlist bus sits under the master');
  assert.equal(mgr.ensureStingerBus().destination, master, 'the end-sheet bus sits under the master');

  mgr.setVolume(0.35);
  assert.equal(master.gain.value, 0.35, 'setVolume writes the master gain');
  mgr.play('play');
  assert.equal(ctx.sources.at(-1).destination.destination, master, 'a cue voice sits under the master too');

  mgr.setVolume(2);
  assert.equal(master.gain.value, 1, 'the slider cannot push the master past unity');
  mgr.setVolume(-1);
  assert.equal(master.gain.value, 0, 'nor below silence');

  mgr.setVolume(0.35);
  mgr.setEnabled(false);
  assert.equal(master.gain.value, 0, 'the sound switch still mutes the same master');
  mgr.setEnabled(true);
  assert.equal(master.gain.value, 0.35, 'and unmuting comes back to the volume it was set to');
});

test('stopMenuMusic silences the track and clears the pending pause', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  t.after(uninstallAudio);
  const { mgr, ctx } = await manager(manifestWith({ play: layeredEvent(['slide', 0, 1]) }, { menu: MENU }));

  await mgr.startMenuMusic();
  const playing = ctx.sources.at(-1);
  mgr.stopMenuMusic();
  assert.equal(playing.stopped, true, 'a playing track is silenced at once');
  assert.equal(playing.onended, null, 'a stop must not advance the playlist');
  assert.equal(mgr.musicSource, null);
  assert.equal(mgr.musicTimer, null);

  // The pause between two tracks is the other state that has to be cancellable.
  await mgr.startMenuMusic();
  ctx.sources.at(-1).onended(); // the track finishes; the next one waits on pauseMs
  assert.notEqual(mgr.musicTimer, null);
  mgr.stopMenuMusic();
  assert.equal(mgr.musicTimer, null, 'the pending pause is cleared, not merely ignored');

  t.mock.timers.tick(20000);
  await flush();
  assert.equal(ctx.sources.length, 2, 'nothing resumes on its own');
});

test('music waits for a gesture, and a locked context does not throw', async (t) => {
  t.after(uninstallAudio);
  const ctx = installAudio();
  const mgr = new AudioManager();
  mgr.manifest = manifestWith({ play: layeredEvent(['slide', 0, 1]) }, { menu: MENU });
  mgr.setSoundSet('refresh');
  seedBuffers(mgr);

  await mgr.startMenuMusic(); // before any gesture
  assert.equal(ctx.sources.length, 0, 'no autoplay');
  assert.equal(mgr.musicWanted, true, 'the request is remembered for the unlock');

  mgr.unlocked = true;
  ctx.refuses = true; // the context exists but refuses to start, as browsers do
  await mgr.startMenuMusic();
  assert.equal(mgr.musicSource, null);
  assert.equal(ctx.sources.length, 0, 'silence, and nothing started');

  // Playback itself must also survive a context that is not there at all.
  const bare = new AudioManager();
  bare.manifest = manifestWith({ play: layeredEvent(['slide', 0, 1]) });
  bare.setSoundSet('refresh');
  assert.doesNotThrow(() => bare.play('play'));
});

test('asking for menu music twice does not stack a second playlist', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  t.after(uninstallAudio);
  const { mgr, ctx } = await manager(manifestWith({ play: layeredEvent(['slide', 0, 1]) }, { menu: MENU }));

  // The home screen and the waiting room both ask, and the waiting room asks again on
  // every poll frame: a second track would double the music and its timer.
  await mgr.startMenuMusic();
  await mgr.startMenuMusic();
  assert.equal(ctx.sources.length, 1, 'one track started, not two');
  assert.equal(mgr.musicWanted, true);

  // The pause between two tracks is the other "already on" state.
  ctx.sources.at(-1).onended();
  const waiting = mgr.musicTimer;
  assert.notEqual(waiting, null, 'the pause is queued');
  await mgr.startMenuMusic();
  assert.equal(mgr.musicTimer, waiting, 'the pending pause was not rescheduled');
  t.mock.timers.tick(4000);
  await flush();
  assert.equal(ctx.sources.length, 2, 'the playlist advanced once, not twice');
});

test('a second ask while the first track loads cannot start a track nothing owns', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  t.after(uninstallAudio);
  const { mgr, ctx } = await manager(manifestWith({ play: layeredEvent(['slide', 0, 1]) }, { menu: MENU }));

  // The app never awaits startMenuMusic(): the unlock handler asks for the playlist the
  // first gesture revealed, and the screen paint of that same click (the waiting room the
  // join answer draws) asks again. Both land while the first track's clip is still
  // loading, which is the whole window before playMusicTrack owns musicSource - so the
  // "already on" fence in startMenuMusic saw nothing and both runs started a source. The
  // second overwrote musicSource and the first became a track no stop could reach.
  mgr.startMenuMusic();
  mgr.startMenuMusic();
  await flush();
  assert.equal(ctx.sources.length, 1, 'one track started, not two');

  // The deal: showBoard() sets screenOwnsMusic false and calls stopMenuMusic(). Nothing
  // the player can still hear may survive it.
  mgr.stopMenuMusic();
  assert.equal(mgr.musicWanted, false);
  assert.deepEqual(
    ctx.sources.filter((src) => !src.stopped).length,
    0,
    'every started track is silenced, not just the one musicSource pointed at',
  );
});

test('a stop then a start resumes the playlist at the track it stopped on', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  t.after(uninstallAudio);
  const { mgr, ctx } = await manager(manifestWith({ play: layeredEvent(['slide', 0, 1]) }, { menu: MENU }));

  await mgr.startMenuMusic();
  assert.equal(mgr.musicTrack.id, 'menu_1');
  ctx.sources.at(-1).onended(); // the first track ends, the pause runs
  t.mock.timers.tick(4000);
  await flush();
  assert.equal(mgr.musicTrack.id, 'menu_2');

  // The deal stops the music; the index is session state, so the home screen after it
  // resumes rather than restarting the list.
  mgr.stopMenuMusic();
  assert.equal(mgr.musicIndex, 1, 'a stop does not rewind the playlist');
  await mgr.startMenuMusic();
  assert.equal(mgr.musicTrack.id, 'menu_2', 'the playlist resumed where it stopped');
  assert.equal(ctx.sources.length, 3);
});

test('the screen transitions never throw on a locked or absent context', async (t) => {
  t.after(uninstallAudio);
  const ctx = installAudio({ refuses: true });
  const mgr = new AudioManager();
  mgr.manifest = manifestWith({ play: layeredEvent(['slide', 0, 1]) }, { menu: MENU });
  mgr.setSoundSet('refresh');
  seedBuffers(mgr);

  // home -> waiting room -> board -> end sheet -> home -> board, with no gesture: every
  // call is silence, and a screen change is never allowed to break the game.
  assert.doesNotThrow(() => {
    mgr.startMenuMusic();
    mgr.startMenuMusic();
    mgr.stopMenuMusic();
    mgr.stopMenuMusic();
    mgr.startMenuMusic();
    mgr.stopMenuMusic();
  });
  assert.equal(mgr.musicSource, null);
  assert.equal(mgr.musicTimer, null);
  assert.equal(ctx.sources.length, 0, 'nothing started, because the context is locked');
  assert.equal(mgr.musicWanted, false, 'the last transition was a stop');
  assert.doesNotThrow(() => mgr.stopMenuMusic(), 'stopping silence twice is still silence');

  // The same transitions on a browser that has no AudioContext at all.
  globalThis.window.AudioContext = undefined;
  mgr.unlocked = true;
  assert.doesNotThrow(() => mgr.startMenuMusic());
  await flush();
  assert.equal(mgr.musicSource, null);
  assert.doesNotThrow(() => mgr.stopMenuMusic());
});

test('a gesture starts the playlist only if the screen still wants it', async (t) => {
  t.after(uninstallAudio);
  const ctx = installAudio();
  const listeners = new Map();
  globalThis.window.addEventListener = (type, fn) => listeners.set(type, fn);
  const mgr = new AudioManager();
  mgr.manifest = manifestWith({ play: layeredEvent(['slide', 0, 1]) }, { menu: MENU });
  mgr.setSoundSet('refresh');
  seedBuffers(mgr);
  mgr.installUnlock();

  // The deal beat the gesture: the board's stop is the last word, so the unlock must not
  // start a track over it (D-109).
  mgr.stopMenuMusic();
  await listeners.get('pointerdown')();
  assert.equal(ctx.sources.length, 0, 'a screen that stopped stays silent through the unlock');

  // The home screen was up when the gesture landed: the remembered want starts now, and
  // this is the only path that may play before the screen asks again.
  mgr.unlocked = false;
  mgr.installUnlock();
  mgr.startMenuMusic();
  assert.equal(ctx.sources.length, 0, 'a locked context records the want only');
  await listeners.get('pointerdown')();
  await flush(); // the unlock hands the start to playMusicTrack, which awaits its clips
  assert.equal(ctx.sources.length, 1, 'the unlock starts the track the screen wanted');
  assert.equal(mgr.musicTrack.id, 'menu_1');

  mgr.stopMenuMusic();
  await listeners.get('pointerdown')();
  assert.equal(ctx.sources.length, 1, 'a later gesture does not revive a stopped screen');
});

test('the end stinger plays outside the voice ceiling', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  t.after(uninstallAudio);
  // Ten pending layers fill the ceiling; the result track must still have its own bus.
  const fills = Array.from({ length: 10 }, (_, i) => [`fill${i}`, 100, 0.3 + i * 0.01]);
  const { mgr, ctx } = await manager(manifestWith({
    setup: layeredEvent(...fills),
    win: layeredEvent(['fanfare', 0, 0.8]),
  }));

  mgr.play('setup');
  assert.equal(mgr.voices.size, 10, 'the ceiling is full');
  mgr.playEndStinger('win');
  await flush();

  assert.equal(mgr.voices.size, 10, 'the stinger is not one of the ten voices');
  assert.equal(mgr.stingerSources.size, 1, 'and it still plays');
  assert.equal(ctx.sources.length, 1);
  assert.equal(ctx.sources[0].buffer.url, clipUrl('sounds/fanfare.mp3', REV));
  assert.equal(ctx.sources[0].destination.gain.value, 0.8, 'the cue gain is the bus gain');
});

test('stopEndStinger silences the track and is safe to call twice', async (t) => {
  t.after(uninstallAudio);
  const { mgr, ctx } = await manager(manifestWith({
    win: layeredEvent(['fanfare', 0, 0.8]),
    lose: layeredEvent(['piper', 0, 0.8]),
  }));

  mgr.playEndStinger('win');
  await flush();
  const playing = ctx.sources.at(-1);
  assert.equal(playing.stopped, false);

  mgr.stopEndStinger();
  assert.equal(playing.stopped, true, 'a playing track is silenced at once');
  assert.equal(playing.onended, null, 'a stop is not the track ending');
  assert.equal(mgr.stingerSources.size, 0);
  assert.equal(mgr.stingerWanted, null);
  assert.doesNotThrow(() => mgr.stopEndStinger(), 'stopping silence twice is still silence');
});

test('opening then closing the end sheet leaves no live stinger', async (t) => {
  t.after(uninstallAudio);
  const { mgr, ctx } = await manager(manifestWith({
    win: layeredEvent(['fanfare', 0, 0.8]),
    lose: layeredEvent(['piper', 0, 0.8]),
  }));

  // The win event fires while the result animates, then showEndSheet asks again: one
  // track, not a second copy starting over the first.
  mgr.playEndStinger('win');
  await flush();
  assert.equal(ctx.sources.length, 1);
  const playing = ctx.sources[0];
  mgr.playEndStinger('win');
  await flush();
  assert.equal(ctx.sources.length, 1, 'the sheet agreeing with the event does not restart it');
  assert.equal(mgr.stingerWanted, 'win');

  // What every exit from the sheet calls: closeOverlay, Escape, a new deal, the menu.
  mgr.stopEndStinger();
  assert.equal(playing.stopped, true);
  assert.equal(mgr.stingerSources.size, 0, 'no live stinger is left');
  assert.equal(mgr.stingerWanted, null);

  // A stop does not poison the bus: the next win starts a fresh track.
  mgr.playEndStinger('win');
  await flush();
  assert.equal(ctx.sources.length, 2);
  assert.equal(mgr.stingerSources.size, 1);
});

test('a classic result cue is one take on the stinger bus, unchanged', async (t) => {
  t.after(uninstallAudio);
  const { mgr, ctx } = await manager({
    version: 2,
    rev: REV,
    defaultSet: 'classic',
    sets: { classic: { gain: 1, events: { win: ['victory.ogg'], lose: ['synth_defeat.ogg'] } } },
  }, {}, 'classic');
  // 0.5 is the middle of every jitter band, so the take path's rate and gain are its own.
  mgr.rnd = () => 0.5;

  mgr.playEndStinger('lose');
  await flush();
  assert.equal(ctx.sources.length, 1, 'one short cue, not a track');
  assert.equal(ctx.sources[0].buffer.url, clipUrl('synth_defeat.ogg', REV));
  assert.equal(ctx.sources[0].playbackRate.value, 1, 'the 1.1.1 take rate');
  assert.equal(ctx.sources[0].destination.gain.value, 1, 'the authored take gain reaches the bus');
  assert.equal(mgr.voices.size, 0, 'classic takes the same exempt bus');
});
