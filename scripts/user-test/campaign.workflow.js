// Launch one phase of the user-test campaign. The prompts and checklists are prepared
// on disk by prepare.mjs; this script only gives each agent its cold-start order.
//
//   node scripts/user-test/prepare.mjs --phase A --run <dir>
//   subagent({ workflow: "scripts/user-test/campaign.workflow.js",
//              args: { phase: "A", run: "<dir>", repo: "<repo>" } })
//
// args: { phase: "A"|"B"|"C", run: string, repo: string, model?: string }
// The children read <run>/phase<X>/<agent>/PROMPT.md and CHECKS.md themselves, so the
// workflow carries no prompt text and stays under the args size limit.
const run = String(args.run || '');
const repo = String(args.repo || '');
const model = String(args.model || 'opencode-go/deepseek-v4.1-flash');
if (!run || !repo) throw new Error('run and repo are required');

// One call can launch several phases together: the shared table (B) and the solo deep
// pass (C) use separate rooms and do not depend on each other, so they can overlap.
const requested = Array.isArray(args.phases) && args.phases.length
  ? args.phases.map((p) => String(p).toUpperCase())
  : [String(args.phase || '').toUpperCase()];
if (!requested.every((p) => ['A', 'B', 'C'].includes(p))) throw new Error('phases must be A, B or C');

const tasks = [];
for (const phase of requested) {
  const defaults = phase === 'C' ? ['agent1'] : ['agent1', 'agent2', 'agent3', 'agent4'];
  const agents = Array.isArray(args.agents) && args.agents.length && requested.length === 1
    ? args.agents.map(String)
    : defaults;
  const dir = `${run}/phase${phase}`;
  for (const id of agents) {
    tasks.push({
      key: `${phase}-${id}`,
      agent: 'worker',
      model,
      cwd: repo,
      task: [
        `You are user-test agent ${id} in phase ${phase} of the Regicide browser campaign.`,
        `Read ${dir}/${id}/PROMPT.md and ${dir}/${id}/CHECKS.md in full before doing anything.`,
        `Follow the protocol and the checks exactly, in your own browser profile (${dir}/${id}/profile).`,
        `Write ${dir}/${id}/REPORT.md in the required shape, with screenshots under ${dir}/${id}/shots/.`,
        `Do not edit repository source, do not restart the server, and stop at the time limit.`,
        `When finished, return one short paragraph: verdict counts and the first failing check ID.`,
      ].join('\n'),
    });
  }
}

const results = await runs.all(tasks);
return results.map((r) => ({
  key: r.key,
  ok: r.ok,
  runId: r.runId,
  output: r.output,
  error: r.error,
}));
