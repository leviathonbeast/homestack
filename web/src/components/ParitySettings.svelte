<script>
  // How a parity job behaves, on its card in Storage → Jobs: for the check,
  // how much of the array each one reads and how old a block must be; for
  // the sync, the safety limits. The agent writes them for snapraid-job
  // (internal/agent/parity.go); without them the alerts settings decide.
  // The agent saves the four together, so each card sends all four.
  import { onMount } from 'svelte';
  import { api } from '../lib/api.js';
  import { toast } from '../lib/state.svelte.js';
  import Icon from '../lib/Icon.svelte';

  /** job: "check" or "sync". */
  let { job } = $props();

  let v = $state(null);
  let f = $state({});
  let saving = $state(false);
  let agentError = $state('');

  const all = {
    check: [
      { key: 'SNAPRAID_SCRUB_PERCENT', label: 'Each check reads', unit: '% of the array', min: 1, max: 100 },
      { key: 'SNAPRAID_SCRUB_AGE', label: 'Only blocks not checked for', unit: 'days', min: 0, max: 3650 },
    ],
    sync: [
      { key: 'SNAPRAID_DELETE_LIMIT', label: 'Deleted', unit: 'files', min: 0, max: 100000000 },
      { key: 'SNAPRAID_UPDATE_LIMIT', label: 'Changed', unit: 'files', min: 0, max: 100000000 },
    ],
  };
  const fields = $derived(all[job]);

  async function load() {
    try {
      v = await api.get('/host/parity');
      f = { ...v.values };
      agentError = '';
    } catch (e) {
      agentError = e.message;
    }
  }
  onMount(load);

  const changed = $derived(v && fields.some((x) => +f[x.key] !== v.values[x.key]));
  const isDefault = $derived(v && fields.every((x) => +f[x.key] === v.defaults[x.key]));
  // A full pass over the array takes this many weekly checks.
  const passWeeks = $derived(f.SNAPRAID_SCRUB_PERCENT > 0 ? Math.ceil(100 / f.SNAPRAID_SCRUB_PERCENT) : 0);

  async function save() {
    saving = true;
    try {
      const values = { ...v.values };
      for (const x of fields) values[x.key] = Math.round(+f[x.key]);
      v = await api.put('/host/parity', { values });
      f = { ...v.values };
      toast(`Saved. The next parity ${job} uses ${fields.length === 1 ? 'it' : 'these'}.`, 'success', 4000);
    } catch (e) {
      toast(e.message, 'error', 8000);
    }
    saving = false;
  }
  function useDefaults() {
    for (const x of fields) f[x.key] = v.defaults[x.key];
  }
</script>

{#if agentError}
  <div class="dim small">{agentError}</div>
{:else if !v}
  <div class="skeleton" style="height:60px"></div>
{:else}
  <form class="pf" onsubmit={(e) => { e.preventDefault(); save(); }}>
    {#if job === 'sync'}<p class="hint">It waits for you, instead of syncing, when more files than these were deleted or changed since the last sync: a mistake or ransomware then can't be written into parity.</p>{/if}
    <div class="grid">
      {#each fields as x (x.key)}
        <label class="field">
          <span>{x.label}</span>
          <span class="row"><input type="number" min={x.min} max={x.max} step="1" bind:value={f[x.key]} /> <span class="dim small">{x.unit}</span></span>
        </label>
      {/each}
    </div>
    {#if job === 'check' && passWeeks}<p class="hint"><Icon name="info" size={13} /> Weekly, that checks the whole array about every {passWeeks} weeks{passWeeks > 26 ? ': a long time for a fault to go unnoticed' : ''}.</p>{/if}
    {#if changed || !isDefault}
      <div class="row">
        {#if changed}<button class="sm primary" type="submit" disabled={saving}>{#if saving}<Icon name="loader" size={13} class="spin" />{/if} Save</button>{/if}
        {#if !isDefault}<button type="button" class="sm ghost" onclick={useDefaults} disabled={saving}>Defaults ({fields.map((x) => v.defaults[x.key]).join(', ')})</button>{/if}
      </div>
    {/if}
  </form>
{/if}

<style>
  .pf { display: grid; gap: 10px; }
  .grid { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 220px), 1fr)); gap: 12px 20px; }
  .field { display: grid; gap: 6px; font-size: 13px; align-content: start; }
  .field > span:first-child { color: var(--text-2); }
  .row { display: flex; gap: 8px; align-items: center; flex-wrap: wrap; }
  .row input { width: 120px; }
  .hint { margin: 0; color: var(--text-2); font-size: 12.5px; display: flex; gap: 6px; align-items: center; }
  .small { font-size: 12.5px; }
</style>
