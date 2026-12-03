<script>
  // Which files the mover moves: those older than this, so recent downloads
  // and anything still being written stay on the cache for now.
  import { onMount } from 'svelte';
  import { api } from '../lib/api.js';
  import { toast } from '../lib/state.svelte.js';

  let mover = $state(null);
  let age = $state({ n: 24, unit: 60 });
  let error = $state('');

  function split(min) {
    const unit = min % 1440 === 0 ? 1440 : min % 60 === 0 ? 60 : 1;
    return { n: min / unit, unit };
  }
  function text(min) {
    const { n, unit } = split(min);
    const word = { 1: 'minute', 60: 'hour', 1440: 'day' }[unit];
    return `${n} ${word}${n === 1 ? '' : 's'}`;
  }
  onMount(async () => {
    try {
      mover = await api.get('/host/mover');
      age = split(mover.ageMinutes);
    } catch (e) {
      error = e.message;
    }
  });
  const minutes = $derived(Math.round(+age.n * age.unit));

  async function save(m) {
    if (m !== 0 && !(m >= 1 && m <= 43200)) {
      toast('Pick an age between 1 minute and 30 days.', 'error');
      return;
    }
    try {
      mover = await api.put('/host/mover', { ageMinutes: m });
      age = split(mover.ageMinutes);
      toast(`The mover now moves files older than ${text(mover.ageMinutes)}.`, 'success', 3000);
    } catch (e) {
      toast(e.message, 'error', 8000);
    }
  }
</script>

{#if error}
  <div class="dim small">{error}</div>
{:else if mover}
  <form class="row" onsubmit={(e) => { e.preventDefault(); save(minutes); }}>
    <span class="lbl">Moves files older than</span>
    <input type="number" min="1" step="1" bind:value={age.n} style="width:90px" aria-label="Age" />
    <select bind:value={age.unit} style="width:auto" aria-label="Unit">
      <option value={1}>{+age.n === 1 ? 'minute' : 'minutes'}</option><option value={60}>{+age.n === 1 ? 'hour' : 'hours'}</option><option value={1440}>{+age.n === 1 ? 'day' : 'days'}</option>
    </select>
    {#if minutes !== mover.ageMinutes}<button class="sm primary" type="submit">Save</button>{/if}
    {#if mover.custom && mover.defaultMinutes !== mover.ageMinutes}
      <button type="button" class="sm ghost" onclick={() => save(0)} title="The server's alerts file (/etc/default/homestack-alerts) says {text(mover.defaultMinutes)}">Default ({text(mover.defaultMinutes)})</button>
    {/if}
  </form>
{/if}

<style>
  .row { display: flex; gap: 8px; align-items: center; flex-wrap: wrap; }
  .lbl { font-size: 13px; color: var(--text-2); }
  .small { font-size: 12.5px; }
</style>
