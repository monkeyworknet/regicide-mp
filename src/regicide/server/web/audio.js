// AudioManager: the playback half of the sound system. It owns the AudioContext, the
// active sound set, the voices and the menu playlist; what a cue *is* - which files, at
// what delay, gain and rate - comes from audio-cues.js, so nothing here branches on a
// set name or reads `audio.json`'s shapes itself. No dependencies.
//
// Two properties of this file are load-bearing:
//   - it imports in node, where the js unit tests run: every browser global is touched
//     inside a method, never at module scope, and a decoded buffer is recognised by its
//     duration rather than by `instanceof AudioBuffer`.
//   - a locked or absent AudioContext never throws out of a public method. Music that
//     cannot start yet is a console-level annoyance, not a broken game.

import { EVENTS, clipUrl, comboRate, jitter, pickTake, resolveCue } from './audio-cues.js';

const PREFS_KEY = 'regicide.audio';

// Ten voices. A three-layer refresh cue plus a combo plus music was already four under the
// old six-voice model, and the ceiling exists to stop a machine-gun, not to starve a cue
// that is layered on purpose (PLAN-1.1.2-AUDIO 3.2).
const MAX_VOICES = 10;

// Jitter is for the legacy random-take path only: a two-take classic event should not be
// bit-identical every time. Authored refresh layers keep the rate and gain the listening
// pass approved, or the combo ramp would fight the jitter.
const JITTER_RATE = 0.02;
const JITTER_GAIN_DB = 1.5;

// A decoded AudioBuffer is duck-typed: AudioBuffer is a browser global, and the js tests
// import this module in node, where `instanceof undefined` is a TypeError.
function isDecoded(value) {
  return value !== null && typeof value === 'object' && typeof value.duration === 'number';
}

function isRaw(value) {
  return value instanceof ArrayBuffer;
}

export class AudioManager {
  constructor() {
    this.ctx = null;
    this.gain = null; // master: enabled ? volume : 0
    this.musicGain = null; // menu.volume, under the master so mute silences music too
    this.buffers = new Map(); // url -> ArrayBuffer (raw) or a decoded buffer
    this.loads = new Map(); // url -> Promise, so preload and a play never fetch twice
    this.manifest = null;
    this.setId = null;
    this.setGain = 1;
    this.enabled = true;
    this.volume = 0.6;
    this.unlocked = false;
    this.voices = new Set(); // live and pending voices; its size is the ceiling
    this.maxVoices = MAX_VOICES;
    this.musicWanted = false;
    this.musicIndex = 0; // session state: the playlist resumes where it stopped
    this.musicTrack = null;
    this.musicSource = null;
    this.musicTimer = null;
    this.musicRun = 0; // bumped by each track start: only the newest run may play
    this.stingerGain = null; // the end sheet's bus: one track, under the master
    this.stingerWanted = null; // the event the sheet currently owns, or null
    this.stingerRun = 0; // bumped by a stop, so an in-flight load cannot start late
    this.stingerSources = new Set(); // started track sources; stopEndStinger silences these
    this.rnd = Math.random; // seeded by the tests
    this.loadPrefs();
  }

  loadPrefs() {
    try {
      const raw = localStorage.getItem(PREFS_KEY);
      if (raw) {
        const p = JSON.parse(raw);
        this.enabled = p.enabled !== false;
        this.volume = typeof p.volume === 'number' ? Math.min(1, Math.max(0, p.volume)) : 0.6;
      }
    } catch {
      /* ignore corrupt prefs */
    }
  }

  savePrefs() {
    try {
      localStorage.setItem(PREFS_KEY, JSON.stringify({ enabled: this.enabled, volume: this.volume }));
    } catch {
      /* storage may be unavailable (private mode) */
    }
  }

  // Boot loads the manifest and the default set; it does not load a single clip. Nothing
  // is fetched until a gesture has happened (see installUnlock), because 2.3 MB of refresh
  // MP3s decoded for a player who never taps is wasted work.
  async init() {
    try {
      const res = await fetch('/data/audio.json');
      if (res.ok) this.manifest = await res.json();
    } catch {
      this.manifest = null; // no manifest is silence, which is the acceptable failure
    }
    // The saved set is a preference and lands with Settings (A2.6); until then the
    // manifest's defaultSet is what the session starts on.
    const sets = this.manifest?.sets ?? {};
    const first = this.manifest?.defaultSet;
    const id = first && sets[first] ? first : Object.keys(sets)[0];
    if (id) this.useSet(id);
    this.installUnlock();
  }

  // ---------------------------------------------------------------- sets

  soundSet() {
    return this.setId;
  }

  // Switching sets stops every live source and the music, then loads the new set lazily.
  // No cross-fade: half a second of two libraries at once sounds like a bug.
  setSoundSet(id) {
    if (id === this.setId) return;
    this.stopAllVoices();
    this.stopMenuMusic();
    this.stopEndStinger();
    this.useSet(id);
    if (this.unlocked) this.preload();
  }

  // useSet stores the id and its manifest gain (the loudness trim between libraries). It
  // does not touch the audio graph, so it is safe before a context exists.
  useSet(id) {
    const set = this.manifest?.sets?.[id];
    if (!set || typeof set !== 'object') {
      throw new TypeError(`setSoundSet: unknown set ${String(id)}`);
    }
    this.setId = id;
    this.setGain = Number.isFinite(set.gain) ? set.gain : 1;
  }

  // The manifest's root menu block: the playlist belongs to the document, not to a set,
  // so cutting a set cannot take the menu music with it. No tracks is silence, not a bug.
  menu() {
    const menu = this.manifest?.menu;
    if (!menu || !Array.isArray(menu.tracks) || menu.tracks.length === 0) return null;
    return menu;
  }

  // Every file the active set can play: every take of every canonical event plus the menu
  // tracks. Resolution stays in audio-cues.js so this list cannot drift from what plays.
  clipUrls() {
    const urls = new Set();
    if (!this.manifest || !this.setId) return [];
    for (const event of EVENTS) {
      const cue = this.cue(event);
      if (!cue) continue;
      for (const take of cue.takes) for (const file of take) urls.add(file.url);
    }
    const menu = this.menu();
    for (const track of menu ? menu.tracks : []) urls.add(clipUrl(track.file, this.manifest.rev));
    return [...urls];
  }

  // The active set's cue timing: how far apart suit cues fired in one frame are scheduled
  // (`suitDelayMs`) and how far the combo cue's pitch climbs per extra card
  // (`comboRateStep`). Both are the manifest's numbers, and a set that carries neither -
  // classic - answers 0 and 0, which is a flat mix: no stagger and no ramp, so a player
  // who switches back hears exactly the 1.1.1 sound (D-109).
  cueTiming() {
    const set = this.manifest?.sets?.[this.setId] ?? {};
    return {
      suitDelayMs: Number.isFinite(set.suitDelayMs) ? set.suitDelayMs : 0,
      comboRateStep: Number.isFinite(set.comboRateStep) ? set.comboRateStep : 0,
    };
  }

  // ---------------------------------------------------------------- context

  installUnlock() {
    const unlock = async () => {
      await this.ensureContext();
      if (this.ctx && this.ctx.state === 'suspended') {
        try {
          await this.ctx.resume();
        } catch {
          /* ignore */
        }
      }
      this.unlocked = this.ctx !== null;
      window.removeEventListener('pointerdown', unlock);
      window.removeEventListener('keydown', unlock);
      window.removeEventListener('touchstart', unlock);
      // Preload now, after the gesture, not at boot. Not awaited: unlocking must not wait
      // on 2.3 MB, and every cue falls back to its own lazy load until it lands.
      this.preload();
      // Music asked for before the gesture starts here, which is the only place it can -
      // but only if the screen still wants it. The gesture that unlocks the context can be
      // the click that dealt the cards, and that transition has already stopped the music;
      // re-asking here would start a track over the board (D-109).
      if (this.musicWanted) this.startMenuMusic();
    };
    window.addEventListener('pointerdown', unlock, { passive: true });
    window.addEventListener('keydown', unlock);
    window.addEventListener('touchstart', unlock, { passive: true });
  }

  async ensureContext() {
    if (this.ctx) return this.ctx;
    const Ctx = window.AudioContext || window.webkitAudioContext;
    if (!Ctx) return null;
    this.ctx = new Ctx();
    this.gain = this.ctx.createGain();
    this.gain.gain.value = this.enabled ? this.volume : 0;
    const limiter = this.ctx.createDynamicsCompressor();
    limiter.threshold.value = -12;
    limiter.ratio.value = 6;
    this.gain.connect(limiter).connect(this.ctx.destination);

    // Decode in the background; play() falls back to silence until ready.
    for (const [url, raw] of this.buffers) {
      if (isRaw(raw)) {
        this.ctx
          .decodeAudioData(raw.slice(0))
          .then((buf) => this.buffers.set(url, buf))
          .catch(() => this.buffers.delete(url));
      }
    }
    return this.ctx;
  }

  // ---------------------------------------------------------------- loading

  // Fetch once, decode once, share the promise: a preload and the cue that beat it to the
  // same file must not both fetch. Resolves to the decoded buffer, or null when the clip
  // is missing - a missing sound must never break the game.
  loadClip(url) {
    const inFlight = this.loads.get(url);
    if (inFlight) return inFlight;
    const load = (async () => {
      try {
        const cached = this.buffers.get(url);
        if (isDecoded(cached)) return cached;
        const raw = isRaw(cached) ? cached : await this.readBytes(url);
        if (!raw) return null;
        const ctx = await this.ensureContext();
        if (!ctx || !ctx.decodeAudioData) return null; // decoded at the next context
        const decoded = await ctx.decodeAudioData(raw.slice(0));
        this.buffers.set(url, decoded);
        return decoded;
      } catch {
        return null;
      } finally {
        this.loads.delete(url);
      }
    })();
    this.loads.set(url, load);
    return load;
  }

  async readBytes(url) {
    try {
      const res = await fetch(url);
      if (!res.ok) return null;
      const raw = await res.arrayBuffer();
      this.buffers.set(url, raw);
      return raw;
    } catch {
      return null;
    }
  }

  async preload() {
    const urls = this.clipUrls();
    await Promise.all(urls.map((url) => this.loadClip(url)));
  }

  // ---------------------------------------------------------------- set state

  setEnabled(on) {
    this.enabled = Boolean(on);
    this.savePrefs();
    if (this.gain) this.gain.gain.value = this.enabled ? this.volume : 0;
  }

  setVolume(v) {
    this.volume = Math.min(1, Math.max(0, Number(v)));
    this.savePrefs();
    if (this.gain) this.gain.gain.value = this.enabled ? this.volume : 0;
  }

  // ---------------------------------------------------------------- cues

  // One event's cue, or null. null for an event outside the canonical list is silence by
  // design; a manifest the data gate rejects is caught here rather than thrown into a game
  // loop (`tools/assets/check_web_data.py` and the audio-cues tests are where it fails).
  cue(event) {
    if (!this.manifest || !this.setId) return null;
    try {
      return resolveCue(this.manifest, this.setId, event);
    } catch {
      return null;
    }
  }

  play(event) {
    this.playAt(event, 0);
  }

  // The combo cue for a hand of `cards` cards: one pitch step per card beyond the first, at
  // the set's own step, capped by the resolver's limit. `when` puts it after the frame's
  // last card cue. A set with no step plays it flat.
  playCombo(cards, when = 0) {
    this.playAt('combo', when, { rate: comboRate(1, cards, this.cueTiming().comboRateStep) });
  }

  // playAt schedules an event `when` ms from now; `rate` is a multiplier over every
  // layer's authored rate (the combo ramp). Each layer keeps its own delay on top of it.
  playAt(event, when = 0, { rate = 1 } = {}) {
    if (!this.enabled) return;
    const cue = this.cue(event);
    if (!cue || cue.takes.length === 0) return;
    // One take per call: a classic event rotates its files, a refresh event rotates its
    // auditioned options with the chosen one first. Either way it is one layer list.
    const layers = pickTake(cue.takes, this.rnd);
    // Authored layers play exactly as authored; only the legacy take path is jittered.
    const legacy = cue.kind === 'take';
    for (const layer of layers) this.scheduleVoice(layer, when, rate, legacy);
  }

  scheduleVoice(layer, when, rateScale, legacy) {
    let gain = layer.gain * this.setGain;
    let rate = layer.rate * rateScale;
    if (legacy) {
      rate *= jitter(1, JITTER_RATE, this.rnd);
      gain *= 10 ** (jitter(0, JITTER_GAIN_DB, this.rnd) / 20);
    }
    const voice = { url: layer.url, gain, rate, timer: null, source: null };
    if (!this.admit(voice)) return;
    this.voices.add(voice);
    const delay = Math.max(0, when + layer.delayMs);
    if (delay > 0) {
      // A pending voice is a timer, not a started source: that is what makes it legal to
      // drop when the ceiling is hit.
      voice.timer = setTimeout(() => {
        voice.timer = null;
        this.startVoice(voice);
      }, delay);
    } else {
      this.startVoice(voice);
    }
  }

  // The voice ceiling. Over the limit the loser is the quietest *pending* layer, not the
  // newest call. A layered cue is layered because its first layer is the attack and the
  // later ones are the tail: the tail is the cheapest thing to lose because it has not
  // been heard yet (nothing has to be un-played), the loudest layer is the one that says
  // which event fired, and dropping the newest call instead would make a burst sound like
  // the game lost events rather than like it played tightly. When nothing pending is
  // quieter than the newcomer, the newcomer is this burst's tail and loses.
  admit(voice) {
    if (this.voices.size < this.maxVoices) return true;
    let victim = null;
    for (const other of this.voices) {
      if (other.timer === null) continue; // already sounding: too late to cancel
      if (other.gain >= voice.gain) continue;
      if (victim === null || other.gain < victim.gain) victim = other;
    }
    if (victim === null) return false;
    this.dropVoice(victim);
    return true;
  }

  dropVoice(voice) {
    if (voice.timer !== null) {
      clearTimeout(voice.timer);
      voice.timer = null;
    }
    const src = voice.source;
    voice.source = null;
    if (src) {
      src.onended = null;
      try {
        src.stop();
      } catch {
        /* already ended */
      }
    }
    this.voices.delete(voice);
  }

  stopAllVoices() {
    for (const voice of [...this.voices]) this.dropVoice(voice);
  }

  // Resolve the buffer for a voice, then fire it. A voice is admitted before its bytes
  // exist, so a cue is late rather than missing on a cold clip; its slot in the ceiling is
  // held in the meantime, which is what stops a burst from being admitted twice.
  startVoice(voice) {
    if (!this.voices.has(voice)) return;
    const cached = this.buffers.get(voice.url);
    if (isDecoded(cached)) {
      this.fire(voice, cached);
      return;
    }
    this.loadClip(voice.url).then((buffer) => {
      if (!this.voices.has(voice)) return; // dropped or stopped while it loaded
      if (buffer) this.fire(voice, buffer);
      else this.dropVoice(voice);
    });
  }

  fire(voice, buffer) {
    const ctx = this.ctx;
    if (!ctx || !this.gain) {
      this.dropVoice(voice);
      return;
    }
    try {
      const src = ctx.createBufferSource();
      src.buffer = buffer;
      src.playbackRate.value = voice.rate;
      const level = ctx.createGain();
      level.gain.value = Math.max(0, voice.gain);
      src.connect(level).connect(this.gain);
      src.onended = () => {
        voice.source = null;
        this.voices.delete(voice);
      };
      voice.source = src;
      src.start();
    } catch {
      this.dropVoice(voice);
    }
  }

  // playMany fires a sequence of events with a small gap (used for animations).
  async sequence(events, gapMs = 120) {
    for (const event of events) {
      this.play(event);
      await new Promise((r) => setTimeout(r, gapMs));
    }
  }

  // ---------------------------------------------------------------- music

  // The menu bus, deliberately separate from the cue bus: the playlist's volume is the
  // manifest's number, and the master gain above it still mutes everything at once.
  // Music does not count against the voice ceiling - the ceiling is about cue machine-guns.
  ensureMusicBus() {
    if (!this.ctx || !this.gain) return null;
    if (!this.musicGain) {
      this.musicGain = this.ctx.createGain();
      this.musicGain.connect(this.gain);
    }
    return this.musicGain;
  }

  // startMenuMusic is a request, not a promise to play: before the first gesture it only
  // records the want, and the unlock handler starts the playlist. That is the autoplay
  // policy, not a race. A manifest with no root menu simply has no music.
  startMenuMusic() {
    this.musicWanted = true;
    if (!this.menu()) return;
    if (!this.unlocked) return;
    if (this.musicSource || this.musicTimer !== null) return; // already on
    return this.playMusicTrack();
  }

  // Plays the current track, then hands the next one to the pause timer. Every failure
  // path here is silence: a locked context, a decode error, a stop mid-load.
  async playMusicTrack() {
    const menu = this.menu();
    if (!menu || !this.musicWanted || !this.unlocked) return;
    // A track is not owned until its clip has loaded, and its callers are fire-and-forget
    // screen paints, so two asks can land inside that window: the unlock handler starts
    // the playlist the first gesture revealed and the waiting room the same click draws
    // asks again. Each run used to start a source and the later one overwrote
    // `musicSource`, leaving the earlier track playing with nothing able to stop it - the
    // menu playlist that outlived the board and died at the end of one track (CARRIED).
    // The run number is the same fence the end sheet uses; it is checked after the await
    // because that is the moment a source exists.
    const run = (this.musicRun += 1);
    const track = menu.tracks[this.musicIndex % menu.tracks.length];
    this.musicTrack = track;
    let ctx = null;
    try {
      ctx = await this.ensureContext();
    } catch {
      ctx = null; // a context that refuses to be created is silence, not a throw
    }
    if (!ctx) return;
    const bus = this.ensureMusicBus();
    if (!bus) return;
    bus.gain.value = Number.isFinite(menu.volume) ? menu.volume : 0.15;
    const buffer = await this.loadClip(clipUrl(track.file, this.manifest.rev));
    if (run !== this.musicRun || !this.musicWanted) return; // superseded, or stopped mid-load
    if (!buffer) {
      // A track that fails to load is skipped, not fatal: the next one gets its turn.
      this.queueNextTrack(menu, 0);
      return;
    }
    try {
      const src = ctx.createBufferSource();
      src.buffer = buffer;
      src.connect(bus);
      this.musicSource = src;
      src.onended = () => {
        if (this.musicSource !== src) return;
        this.musicSource = null;
        this.queueNextTrack(menu, menu.pauseMs ?? 0);
      };
      src.start();
    } catch {
      this.musicSource = null; // a suspended context can refuse; do not spin on a timer
    }
  }

  // Advance in array order, wrap after the last track, then wait the manifest's pause. The
  // index is kept across stop/start so a return to the home screen resumes the playlist
  // instead of restarting track one.
  queueNextTrack(menu, pauseMs) {
    this.musicIndex = (this.musicIndex + 1) % menu.tracks.length;
    if (!this.musicWanted || this.musicTimer !== null) return;
    this.musicTimer = setTimeout(() => {
      this.musicTimer = null;
      this.playMusicTrack();
    }, Math.max(0, pauseMs));
  }

  // ---------------------------------------------------------------- end sheet

  // The end sheet's bus, deliberately separate from the menu playlist and from the cue
  // voices. The win/lose track is not a cue: one track, played once, on its own gain.
  // It does not count against the voice ceiling - the ceiling exists to stop a cue
  // machine-gun, and this bus can only ever hold the sheet's one track.
  ensureStingerBus() {
    if (!this.ctx || !this.gain) return null;
    if (!this.stingerGain) {
      this.stingerGain = this.ctx.createGain();
      this.stingerGain.connect(this.gain);
    }
    return this.stingerGain;
  }

  // playEndStinger starts (or keeps) the end card's music. The win/lose event fires it as
  // the result animates, and the sheet asks again when it opens; asking twice for the
  // same event is agreement, not a second copy, so the request already on this bus is
  // left alone. A different event replaces it.
  playEndStinger(event) {
    if (event !== 'win' && event !== 'lose') return;
    if (this.stingerWanted === event) return;
    this.stopEndStinger();
    this.stingerWanted = event;
    const cue = this.cue(event);
    if (!cue || cue.takes.length === 0) return;
    // One take, the same pick play() makes: classic's single file, or refresh's
    // chosen layers plus its auditioned backups.
    const layers = pickTake(cue.takes, this.rnd);
    const run = this.stingerRun;
    for (const layer of layers) this.startStinger(layer, cue.setGain, cue.kind === 'take', run);
  }

  async startStinger(layer, setGain, legacy, run) {
    // classic's result cue is a take, and it keeps the same rate/gain treatment the cue
    // path gives it: only the bus and the ownership change, not its feel.
    let gain = layer.gain;
    let rate = layer.rate;
    if (legacy) {
      rate *= jitter(1, JITTER_RATE, this.rnd);
      gain *= 10 ** (jitter(0, JITTER_GAIN_DB, this.rnd) / 20);
    }
    let ctx = null;
    try {
      ctx = await this.ensureContext();
    } catch {
      ctx = null; // a context that refuses to be created is silence, not a throw
    }
    if (!ctx || run !== this.stingerRun) return;
    const bus = this.ensureStingerBus();
    if (!bus) return;
    bus.gain.value = Math.max(0, gain * setGain);
    const buffer = await this.loadClip(layer.url);
    if (!buffer || run !== this.stingerRun) return; // the sheet closed while it loaded
    try {
      const src = ctx.createBufferSource();
      src.buffer = buffer;
      src.playbackRate.value = rate;
      src.connect(bus);
      this.stingerSources.add(src);
      src.onended = () => this.stingerSources.delete(src);
      src.start();
    } catch {
      /* a suspended context is silence, not a broken sheet */
    }
  }

  // stopEndStinger is the sheet closing, a new run starting, or the menu: silence now,
  // and a new run number that makes any in-flight load a no-op. Idempotent, because a
  // sheet exit and the screen it lands on both ask for the stop.
  stopEndStinger() {
    this.stingerWanted = null;
    this.stingerRun += 1;
    for (const src of this.stingerSources) {
      src.onended = null;
      try {
        src.stop();
      } catch {
        /* already ended */
      }
    }
    this.stingerSources.clear();
  }

  // Silence now and forget the pending pause. `musicWanted` is cleared first so nothing
  // that is mid-load or already queued can start a track behind us.
  stopMenuMusic() {
    this.musicWanted = false;
    if (this.musicTimer !== null) {
      clearTimeout(this.musicTimer);
      this.musicTimer = null;
    }
    const src = this.musicSource;
    this.musicSource = null;
    if (!src) return;
    src.onended = null; // a stop is not a track ending: it must not advance the playlist
    try {
      src.stop();
    } catch {
      /* already ended */
    }
  }
}
