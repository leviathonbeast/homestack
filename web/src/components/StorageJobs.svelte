<script>
  // Storage → Jobs: each job the server runs on the array, on one card with
  // what it does, when it runs, its options, Run now and its last runs. Above
  // them, the night's jobs in the order they run, and what to change when
  // the disks would spin down and up again between two of them.
  import { api } from '../lib/api.js';
  import { ago, dateTime, duration } from '../lib/format.js';
  import Icon from '../lib/Icon.svelte';
  import ScheduleEditor from './ScheduleEditor.svelte';
  import ParitySettings from './ParitySettings.svelte';
  import MoverAge from './MoverAge.svelte';

  /**
   * st: /host/status. sched: /host/schedules, onsched(view) after a change.
   * act(body): start a job. blocked: something is running or starting.
   * sync(force), lastProblem, skipped: the parity sync's state (Storage).
   * showRun(run): open a run's log. jobKey: changes when a job starts or ends.
   */
  let { st, sched, onsched, act, blocked, sync, lastProblem, skipped, showRun, jobKey } = $props();

  const task = (id) => sched?.tasks.find((t) => t.id === id);
  const days = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'];
  const pad = (n) => String(n).padStart(2, '0');

  // The night's jobs, from noon to noon, as they run.
  const links = { backup: '/settings/backups' };
  const night = $derived.by(() => {
    const out = [];
    for (const id of ['backup', 'mover', 'parity-sync', 'parity-check']) {
      const t = task(id);
      const s = t?.schedule;
      if (!s?.enabled || (s.every !== 'daily' && s.every !== 'weekly')) continue;
      const m = s.hour * 60 + s.minute;
      out.push({ id, title: t.title, at: `${s.every === 'weekly' && s.weekdays?.length < 7 ? s.weekdays.map((n) => days[n]).join(', ') + ' ' : ''}${pad(s.hour)}:${pad(s.minute)}`, order: (m - 720 + 1440) % 1440 });
    }
    return out.sort((a, b) => a.order - b.order);
  });

  // The last few runs of each job, scheduled or started here.
  let runs = $state({});
  async function loadRuns(action) {
    try {
      runs[action] = await api.get(`/host/runs?action=${action}`);
    } catch {
      runs[action] = [];
    }
  }
  $effect(() => {
    jobKey;
    for (const a of ['mover', 'parity-sync', 'parity-check']) loadRuns(a);
  });
  const runState = (r) => (r.running ? 'running' : r.ok == null ? 'stopped' : r.ok ? 'ok' : 'failed');
  const runTook = (r) => (r.running ? '' : duration((new Date(r.updated) - new Date(r.started)) / 1000));
  const stateIcon = { ok: 'check', failed: 'alert', stopped: 'stop', running: 'loader' };
  let more = $state({});

  const lastTrim = $derived(st.jobs.find((j) => j.action === 'trim'));
  const brokenSlots = $derived((st.slots || []).filter((s) => s.state !== 'ONLINE'));
  const parityBlocked = $derived(blocked || brokenSlots.length > 0 || !!st.hold);
</script>

{#snippet lastRuns(action)}
  {@const list = runs[action]}
  {#if list?.length}
    <div class="runs">
      {#each list.slice(0, more[action] ? 10 : 3) as r (r.name)}
        {@const s = runState(r)}
        <div class="run {s}">
          <Icon name={stateIcon[s]} size={14} class={s === 'running' ? 'spin' : ''} />
          <span class="grow truncate" title={r.summary}><span class="when">{dateTime(r.started)}</span> {r.running ? 'Running now' : r.summary || (r.ok == null ? "Didn't finish" : '')}</span>
          <span class="dim nowrap hide-sm">{runTook(r)}</span>
          <button class="sm ghost" onclick={() => showRun(r)}>Log</button>
        </div>
      {/each}
      {#if list.length > 3}<button class="linkish" onclick={() => (more[action] = !more[action])}>{more[action] ? 'Fewer' : `Show ${Math.min(10, list.length) - 3} more`}</button>{/if}
    </div>
  {:else if list}
    <div class="dim small">No runs yet.</div>
  {/if}
{/snippet}

{#if night.length > 1}
  <section class="card tonight">
    <div class="card-header"><Icon name="clock" size={16} /><h2>Each night</h2><span class="dim small hide-sm">in the order they run · server time{sched?.timezone ? ` (${sched.timezone})` : ''}</span></div>
    <div class="card-body stack-v">
      <ol class="order">
        {#each night as n, i}
          <li>{#if links[n.id]}<a href={links[n.id]}>{n.title}</a>{:else}{n.title}{/if} <span class="dim mono">{n.at}</span></li>
          {#if i < night.length - 1}<li class="arrow" aria-hidden="true">→</li>{/if}
        {/each}
      </ol>
      {#each sched?.warnings || [] as w}
        <div class="note warning"><Icon name="info" size={15} /> <span>{w}</span></div>
      {/each}
    </div>
  </section>
{:else}
  {#each sched?.warnings || [] as w}
    <div class="note warning"><Icon name="info" size={15} /> <span>{w}</span></div>
  {/each}
{/if}

<div class="jobs">
  <section class="card">
    <div class="card-header">
      <Icon name="upgrade" size={16} /><h2>Mover</h2>
      {#if st.mover}<span class="badge {st.mover.ok ? 'green' : 'red'} tiny" title={st.mover.summary}>{st.mover.ok ? 'OK' : 'Failed'} {ago(st.mover.finished)}</span>{/if}
      <span class="spacer"></span>
      <button class="sm" onclick={() => act({ action: 'mover' })} disabled={blocked || st.array?.state !== 'started' || !!st.hold}><Icon name="play" size={13} /> Run now</button>
    </div>
    <div class="card-body stack-v">
      <p class="desc">{task('mover')?.desc || 'Moves older files from the cache to the array.'}</p>
      {#if task('mover')}<ScheduleEditor task={task('mover')} onsaved={onsched} />{/if}
      <MoverAge />
      {@render lastRuns('mover')}
    </div>
  </section>

  <section class="card">
    <div class="card-header">
      <Icon name="refresh" size={16} /><h2>Parity sync</h2>
      {#if st.parity.synced && !st.parity.syncing}<span class="badge {st.parity.daysSinceSync >= 3 || lastProblem ? 'amber' : 'green'} tiny">{st.parity.daysSinceSync === 0 ? 'Up to date' : `${st.parity.daysSinceSync} day${st.parity.daysSinceSync === 1 ? '' : 's'} behind`}</span>{/if}
      <span class="spacer"></span>
      {#if skipped && !st.parity.syncing}<button class="sm danger" onclick={() => sync(true)} disabled={parityBlocked}>Sync anyway</button>{/if}
      <button class="sm primary" onclick={() => sync(false)} disabled={parityBlocked || !st.parity.configured}><Icon name="refresh" size={13} /> Sync now</button>
    </div>
    <div class="card-body stack-v">
      <p class="desc">{task('parity-sync')?.desc || 'Updates parity with the changes on the array.'} <a href="/storage/differences">{skipped ? 'See what the sync would drop' : 'See what changed since the last sync'}</a>.</p>
      {#if lastProblem && !st.parity.syncing}<div class="note warning"><Icon name="alert" size={15} /> <span>Last sync: {lastProblem}</span></div>{/if}
      {#if task('parity-sync')}<ScheduleEditor task={task('parity-sync')} onsaved={onsched} />{/if}
      <ParitySettings job="sync" />
      {@render lastRuns('parity-sync')}
    </div>
  </section>

  <section class="card">
    <div class="card-header">
      <Icon name="check" size={16} /><h2>Parity check</h2>
      {#if st.parity.lastCheck}<span class="badge {st.parity.lastCheck.ok ? 'green' : 'red'} tiny">{st.parity.lastCheck.ok ? 'OK' : 'Failed'} {ago(st.parity.lastCheck.finished)}</span>{/if}
      <span class="spacer"></span>
      <button class="sm" onclick={() => act({ action: 'parity-check' })} disabled={parityBlocked || !st.parity.synced}><Icon name="check" size={13} /> Check now</button>
    </div>
    <div class="card-body stack-v">
      <p class="desc">{task('parity-check')?.desc || 'Checks part of the array against parity.'} If it finds damage, <a href="/storage/recovery">Recovery</a> fixes it from parity.</p>
      {#if task('parity-check')}<ScheduleEditor task={task('parity-check')} onsaved={onsched} />{/if}
      <ParitySettings job="check" />
      {@render lastRuns('parity-check')}
    </div>
  </section>

  {#if st.cache}
    <section class="card">
      <div class="card-header">
        <Icon name="scissors" size={16} /><h2>TRIM</h2>
        {#if lastTrim?.finished}<span class="badge {lastTrim.state === 'ok' ? 'green' : 'amber'} tiny" title={lastTrim.detail}>{lastTrim.state === 'ok' ? 'Done' : lastTrim.state} {ago(lastTrim.finished)}</span>{/if}
        <span class="spacer"></span>
        <button class="sm" onclick={() => act({ action: 'trim' })} disabled={blocked}><Icon name="scissors" size={13} /> TRIM now</button>
      </div>
      <div class="card-body">
        <p class="desc">Tells each SSD (and each ZFS pool on SSDs) which blocks are free, so it stays fast. Its log is under History below.</p>
      </div>
    </section>
  {/if}

  {#if task('parity-status') && st.parity.configured}
    <section class="card">
      <div class="card-header"><Icon name="shield" size={16} /><h2>Parity status</h2>{#if st.parity.checked}<span class="dim small">read {ago(st.parity.checked)}</span>{/if}</div>
      <div class="card-body stack-v">
        <p class="desc">{task('parity-status').desc}</p>
        <ScheduleEditor task={task('parity-status')} onsaved={onsched} label="Checks" />
      </div>
    </section>
  {/if}
</div>

<style>
  .jobs { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 440px), 1fr)); gap: 14px; margin-bottom: 18px; align-items: start; }
  .stack-v { grid-template-columns: minmax(0, 1fr); }
  .desc { margin: 0; font-size: 13px; color: var(--text-2); line-height: 1.5; }
  .spacer { flex: 1; }
  .grow { flex: 1; min-width: 0; }
  .small { font-size: 12.5px; }
  .tiny { height: 20px; font-size: 11.5px; }
  .card-header :global(svg) { color: var(--text-3); flex: none; }
  .tonight { margin-bottom: 14px; }
  .order { list-style: none; margin: 0; padding: 0; display: flex; flex-wrap: wrap; gap: 6px 10px; align-items: baseline; font-size: 14px; }
  .order li { white-space: nowrap; }
  .order .arrow { color: var(--text-3); }
  .note { display: flex; gap: 10px; align-items: flex-start; padding: 10px 12px; border-radius: 10px; font-size: 13px; }
  .note.warning { background: var(--amber-soft); color: var(--amber-text); }
  .note :global(svg) { flex: none; margin-top: 2px; }
  .runs { display: grid; grid-template-columns: minmax(0, 1fr); gap: 2px; border-top: 1px solid var(--border); padding-top: 8px; }
  .run { display: flex; gap: 10px; align-items: center; font-size: 12.5px; min-height: 30px; }
  .run > :global(svg) { flex: none; }
  .run.ok > :global(svg) { color: var(--green); }
  .run.failed > :global(svg) { color: var(--red); }
  .run.stopped > :global(svg) { color: var(--amber); }
  .run .truncate { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; color: var(--text-2); }
  .run .when { color: var(--text); font-weight: 500; margin-right: 4px; }
  .linkish { all: unset; color: var(--accent-text); cursor: pointer; font-size: 12.5px; justify-self: start; }
  .linkish:hover { text-decoration: underline; }
  button.danger { color: var(--red-text); }
</style>
