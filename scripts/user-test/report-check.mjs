#!/usr/bin/env node
// Validate user-test reports without reading transcripts.
//
//   node scripts/user-test/report-check.mjs artifacts/p3-usertest/<run>
//   node scripts/user-test/report-check.mjs <run>/phaseB
//
// Phase A/C are independent runs: every agent must answer every check, and a FAIL is a
// failure. Phase B is one shared table: different agents see different halves, so a
// check passes if any agent PASSes it with evidence; a FAIL only counts when someone
// reports an observed contradiction, not "not observed from my seat". Exit 0 green
// (PASS/N-A/not-observed), 1 a real failure or missing report, 2 no reports.
import { existsSync, readFileSync, readdirSync, statSync } from 'node:fs';
import { basename, dirname, join, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const HERE = dirname(fileURLToPath(import.meta.url));
const CHECKS = JSON.parse(readFileSync(join(HERE, 'checks.json'), 'utf8'));

const target = resolve(process.argv[2] || '');
if (!target) {
  console.error('usage: report-check.mjs <run dir | phase dir>');
  process.exit(2);
}

let root = target;
const phases = [];
if (existsSync(join(target, 'phaseA'))) {
  for (const p of ['A', 'B', 'C']) if (existsSync(join(target, `phase${p}`))) phases.push(p);
} else if (/^phase[A-C]$/.test(basename(target))) {
  root = dirname(target);
  phases.push(basename(target).slice(-1));
} else {
  console.error(`no phaseA/B/C under ${target}`);
  process.exit(2);
}

const cells = (line) => line.split('|').slice(1, -1).map((s) => s.trim());
const baseVerdict = (v) => {
  const m = /^(PASS|FAIL|N\/A)\b/i.exec(v || '');
  return m ? m[1].toUpperCase() : '';
};
// A FAIL that says it could not observe the thing is not a product failure. Shared-table
// checks have two halves; an agent that never saw the other half must not veto a PASS.
const unobserved = (v) =>
  /not observed|not run|not measured|unobserved|partial|could not|not verified|never appeared|never left|not confirmed|not reproducible|no chip|not reproduce|belongs to another agent|no .*vantage/i.test(v || '');

function readAgent(dir) {
  const report = join(dir, 'REPORT.md');
  if (!existsSync(report)) return null;
  const rows = new Map();
  for (const line of readFileSync(report, 'utf8').split('\n')) {
    if (!line.trim().startsWith('|')) continue;
    const c = cells(line);
    if (c.length < 5 || !/^[ABC]\d+$/.test(c[0])) continue;
    rows.set(c[0], { observed: c[2], verdict: c[3], evidence: c[4] });
  }
  return rows;
}

function evidenceOK(dir, evidence) {
  const ref = (evidence.match(/shots\/[A-Za-z0-9._-]+\.png/) || [])[0];
  if (!ref) return false;
  const f = join(dir, ref);
  return existsSync(f) && statSync(f).size >= 1024;
}

let failures = 0;
let checked = 0;

for (const p of phases) {
  const phaseDir = join(root, `phase${p}`);
  const expected = CHECKS[`phase${p}`].checks;
  const agents = readdirSync(phaseDir).filter((n) => /^agent\d+$/.test(n) && statSync(join(phaseDir, n)).isDirectory()).sort();
  if (!agents.length) { console.log(`phase ${p}: no agents`); failures++; continue; }
  const reports = new Map();
  for (const a of agents) {
    const rows = readAgent(join(phaseDir, a));
    if (!rows) { console.log(`  ${a}: FAIL no REPORT.md`); failures++; continue; }
    reports.set(a, rows);
  }

  // Console and HTTP warnings, per agent.
  for (const a of reports.keys()) {
    const errFile = join(phaseDir, a, 'errors.json');
    if (!existsSync(errFile)) continue;
    try {
      const events = JSON.parse(readFileSync(errFile, 'utf8'));
      const hard = events.filter((e) => e.kind === 'exception' || e.kind === 'console' || e.kind === 'log');
      const http = events.filter((e) => e.kind === 'http');
      if (hard.length) console.log(`  ${a}: ${hard.length} console error(s), first: ${hard[0].text.slice(0, 110)}`);
      if (http.length) console.log(`  ${a}: ${http.length} HTTP >=400, first: ${http.slice(0, 2).map((e) => `${e.status} ${e.url}`).join(', ')}`);
    } catch (err) {
      console.log(`  ${a}: errors.json unreadable (${err.message})`);
    }
  }

  console.log(`\n== phase ${p} (${phaseDir})`);
  if (p !== 'B') {
    // Independent runs: per agent, every check.
    for (const [a, rows] of reports) {
      let bad = 0;
      for (const c of expected) {
        checked++;
        const row = rows.get(c.id);
        if (!row) { console.log(`  ${a}/${c.id}: FAIL missing`); bad++; continue; }
        const v = baseVerdict(row.verdict);
        if (!v) { console.log(`  ${a}/${c.id}: FAIL bad verdict "${row.verdict}"`); bad++; continue; }
        if (v === 'PASS' && !row.observed) { console.log(`  ${a}/${c.id}: FAIL PASS without observed value`); bad++; continue; }
        if (v === 'PASS' && c.visual && !evidenceOK(join(phaseDir, a), row.evidence)) {
          console.log(`  ${a}/${c.id}: FAIL visual PASS without a real shots/*.png`); bad++; continue;
        }
        if (v === 'FAIL') { console.log(`  ${a}/${c.id}: FAIL ${row.observed.slice(0, 80)}`); bad++; }
      }
      failures += bad;
      console.log(`  ${a}: ${bad ? 'FAIL' : 'PASS'} ${expected.length - bad}/${expected.length}`);
    }
    continue;
  }

  // Shared table: aggregate each check across seats.
  const missing = expected.filter((c) => ![...reports.values()].some((rows) => rows.has(c.id)));
  if (missing.length) { console.log(`  missing from every report: ${missing.map((c) => c.id).join(',')}`); failures += missing.length; }
  for (const c of expected) {
    checked++;
    const seen = [];
    for (const [a, rows] of reports) {
      const row = rows.get(c.id);
      if (row) seen.push({ agent: a, ...row, base: baseVerdict(row.verdict) });
    }
    const pass = seen.find((r) => r.base === 'PASS' && (!c.visual || evidenceOK(join(phaseDir, r.agent), r.evidence)));
    if (pass) {
      if (seen.some((r) => r.base === 'PASS' && c.visual && !evidenceOK(join(phaseDir, r.agent), r.evidence))) {
        // A qualified PASS from another seat without a shot does not veto evidence.
      }
      console.log(`  ${c.id}: PASS (${pass.agent})`);
      continue;
    }
    const hard = seen.find((r) => r.base === 'FAIL' && !unobserved(`${r.observed} ${r.verdict}`));
    if (hard) { console.log(`  ${c.id}: FAIL (${hard.agent}) ${hard.observed.slice(0, 80)}`); failures++; continue; }
    if (seen.some((r) => r.base === 'N/A')) { console.log(`  ${c.id}: N/A`); continue; }
    if (seen.length) { console.log(`  ${c.id}: NOT-OBSERVED (${seen.map((r) => r.agent).join(',')})`); continue; }
    console.log(`  ${c.id}: FAIL not reported`); failures++;
  }
  for (const [a] of reports) {
    const n = [...reports.get(a).values()].filter((r) => baseVerdict(r.verdict) === 'PASS').length;
    console.log(`  ${a}: ${n} PASS reported`);
  }
}

console.log(`\n${checked} checks read, ${failures} failure(s)`);
process.exit(failures ? 1 : 0);
