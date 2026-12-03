<script>
  // When one scheduled task runs: on or off, how often and at what time.
  // It sits with the thing the task does (the mover's card, the backups'
  // settings), so each schedule has one home, and saves just that task.
  import { untrack } from 'svelte';
  import { api } from '../lib/api.js';
  import { toast } from '../lib/state.svelte.js';
  import { ago, dateTime } from '../lib/format.js';
  import Icon from '../lib/Icon.svelte';

  /** task: one of /host/schedules' tasks. onsaved(view): the new schedules. */
  let { task, onsaved = () => {}, label = 'Runs' } = $props();

  const days = ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'];
  const pad = (n) => String(n).padStart(2, '0');
  const toDraft = (s) => ({ weekdays: [0], day: 1, interval: 10, minute: 0, hour: 3, ...$state.snapshot(s), time: `${pad(s.hour || 0)}:${pad(s.minute || 0)}` });

  let d = $state(untrack(() => toDraft(task.schedule)));
  let editing = $state(false);
  let dirty = $state(false);
  let saving = $state(false);
  // Follow the saved schedule while it isn't being changed here.
  $effect(() => {
    const s = task.schedule;
    if (!dirty) d = toDraft(s);
  });

  const change = () => (dirty = true);
  function setEvery(every) {
    d.every = every;
    if (every === 'weekly' && !d.weekdays?.length) d.weekdays = [0];
    if (every === 'monthly' && !d.day) d.day = 1;
    change();
  }
  function toggleDay(n) {
    d.weekdays = d.weekdays.includes(n) ? d.weekdays.filter((x) => x !== n) : [...d.weekdays, n].sort();
    change();
  }

  function describe(x) {
    switch (x.every) {
      case 'minutes': return `Every ${x.interval} minutes`;
      case 'hourly': return `Every hour at :${pad(x.minute)}`;
      case 'daily': return `Every day at ${x.time}`;
      case 'weekly': return `${x.weekdays.length === 7 ? 'Every day' : x.weekdays.map((n) => days[n]).join(', ')} at ${x.time}`;
      case 'monthly': return `Day ${x.day} of every month at ${x.time}`;
    }
    return '';
  }

  function payload(x) {
    const [h, m] = (x.time || '00:00').split(':').map(Number);
    return {
      id: task.id, enabled: !!x.enabled, every: x.every,
      interval: x.every === 'minutes' ? +x.interval : 0,
      minute: x.every === 'hourly' ? +x.minute : m || 0,
      hour: ['daily', 'weekly', 'monthly'].includes(x.every) ? h || 0 : 0,
      weekdays: x.every === 'weekly' ? x.weekdays : undefined,
      day: x.every === 'monthly' ? +x.day : 0,
    };
  }

  async function save() {
    saving = true;
    try {
      const view = await api.put('/host/schedules', { schedules: [payload(d)] });
      dirty = false;
      editing = false;
      onsaved(view);
      toast(d.enabled ? `${task.title}: ${describe(d).toLowerCase()}` : `${task.title} won't run on a schedule`, 'success', 3000);
    } catch (e) {
      toast(e.message, 'error', 9000);
    }
    saving = false;
  }
  function discard() {
    dirty = false;
    editing = false;
    d = toDraft(task.schedule);
  }
  function toggle() {
    d.enabled = !d.enabled;
    change();
    if (d.enabled) editing = true;
  }
</script>

<div class="sched" class:off={!d.enabled}>
  <div class="line">
    <button class="toggle" role="switch" aria-checked={d.enabled} aria-label="Run {task.title} on a schedule"
      disabled={!d.enabled && !!task.blocked} title={!d.enabled && task.blocked ? task.blocked : ''} onclick={toggle}>
      <span class="switch" class:on={d.enabled}></span>
    </button>
    <span class="what">
      <span class="dim">{label}</span>
      <strong>{d.enabled ? describe(d) : 'only when you start it'}</strong>
      {#if d.enabled && !dirty && task.next}<span class="dim" title={dateTime(task.next)}>· next {ago(task.next)}</span>{/if}
    </span>
    {#if d.enabled && !editing}<button class="sm ghost" onclick={() => (editing = true)}>Change</button>{/if}
  </div>

  {#if task.blocked && !d.enabled}
    <div class="blocked"><Icon name="lock" size={13} /> {task.blocked}</div>
  {/if}

  {#if editing && d.enabled}
    <div class="when">
      <div class="segmented">
        {#each [['minutes', 'Minutes'], ['hourly', 'Hourly'], ['daily', 'Daily'], ['weekly', 'Weekly'], ['monthly', 'Monthly']] as [k, l]}
          {#if k !== 'minutes' || task.allowMinutes}
            <button class:active={d.every === k} onclick={() => setEvery(k)}>{l}</button>
          {/if}
        {/each}
      </div>
      <div class="fields">
        {#if d.every === 'minutes'}
          <label class="inline">Every
            <select bind:value={d.interval} onchange={change}>
              {#each [5, 10, 15, 20, 30] as n}<option value={n}>{n}</option>{/each}
            </select> minutes</label>
        {:else if d.every === 'hourly'}
          <label class="inline">At minute <input type="number" min="0" max="59" class="num" bind:value={d.minute} oninput={change} /></label>
        {:else}
          {#if d.every === 'weekly'}
            <div class="days">
              {#each days as name, n}
                <button class="day" class:active={d.weekdays.includes(n)} onclick={() => toggleDay(n)}>{name}</button>
              {/each}
            </div>
          {:else if d.every === 'monthly'}
            <label class="inline">On day <input type="number" min="1" max="28" class="num" bind:value={d.day} oninput={change} /></label>
          {/if}
          <label class="inline">at <input type="time" bind:value={d.time} oninput={change} /></label>
        {/if}
      </div>
    </div>
  {/if}

  {#if dirty || editing}
    <div class="acts">
      <button class="sm primary" onclick={save} disabled={saving || !dirty}>{#if saving}<Icon name="loader" size={13} class="spin" />{/if} Save</button>
      <button class="sm ghost" onclick={discard} disabled={saving}>Cancel</button>
      <span class="spacer"></span>
      {#if d.enabled}<button class="sm ghost" onclick={() => { d = { ...toDraft(task.default), enabled: true }; change(); }} disabled={saving}>Default</button>{/if}
    </div>
  {/if}
</div>

<style>
  .sched { display: grid; gap: 10px; }
  .line { display: flex; align-items: center; gap: 10px; flex-wrap: wrap; font-size: 13.5px; }
  .what { display: inline-flex; gap: 6px; align-items: baseline; flex-wrap: wrap; flex: 1; min-width: 0; }
  .off .what strong { font-weight: 500; color: var(--text-2); }
  .toggle { border: 0; background: none; padding: 0; height: auto; flex: none; }
  .toggle:disabled { opacity: 0.45; cursor: not-allowed; }
  .switch { display: block; width: 34px; height: 19px; border-radius: 10px; background: var(--border-strong); position: relative; }
  .switch::after { content: ''; position: absolute; top: 2px; left: 2px; width: 15px; height: 15px; border-radius: 50%; background: #fff; transition: transform 0.15s; }
  .switch.on { background: var(--accent); }
  .switch.on::after { transform: translateX(15px); }
  .blocked { display: flex; align-items: center; gap: 6px; font-size: 12.5px; color: var(--amber-text); background: var(--amber-soft); padding: 6px 10px; border-radius: 8px; }
  .when { display: grid; gap: 10px; padding-left: 44px; }
  .segmented { justify-self: start; flex-wrap: wrap; }
  .fields { display: flex; gap: 10px; flex-wrap: wrap; align-items: center; min-height: 32px; }
  .inline { display: inline-flex; align-items: center; gap: 7px; font-size: 13px; color: var(--text-2); }
  .inline select { width: 76px; height: 30px; }
  .inline input[type='time'] { height: 30px; width: 140px; }
  .num { width: 64px; height: 30px; }
  .days { display: inline-flex; gap: 4px; flex-wrap: wrap; }
  .day { height: 28px; padding: 0 9px; font-size: 12.5px; border-radius: 7px; }
  .day.active { background: var(--accent); border-color: var(--accent); color: #fff; }
  .acts { display: flex; gap: 8px; align-items: center; padding-left: 44px; }
  .spacer { flex: 1; }
  @media (max-width: 560px) { .when, .acts { padding-left: 0; } }
</style>
