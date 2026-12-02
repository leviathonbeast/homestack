<script>
  // What's changed on the data disks since parity was last synced: the
  // parity sync's own diff, or one from Check now. Removed files can be
  // brought back from here until the next sync drops them from parity.
  import { onMount } from 'svelte';
  import { api } from '../lib/api.js';
  import { toast, confirm } from '../lib/state.svelte.js';
  import { ago, dateTime } from '../lib/format.js';
  import Icon from '../lib/Icon.svelte';

  let v = $state(null);
  let error = $state('');
  let busy = $state(false);
  let kind = $state('');
  let disk = $state('');
  let q = $state('');
  let offset = $state(0);
  const limit = 200;

  async function load() {
    try {
      const p = new URLSearchParams({ kind, disk, q: q.trim(), offset: String(offset), limit: String(limit) });
      v = await api.get('/host/differences?' + p);
      error = '';
    } catch (e) {
      error = e.message;
    }
  }
  onMount(() => {
    let t;
    const tick = async () => {
      await load();
      t = setTimeout(tick, v?.running ? 3000 : 30000);
    };
    tick();
    return () => clearTimeout(t);
  });
  // The filters reload the list (the search after a pause in typing).
  let qTimer;
  function filter(fn) {
    fn();
    offset = 0;
    clearTimeout(qTimer);
    qTimer = setTimeout(load, 250);
  }

  const kinds = ['added', 'removed', 'updated', 'moved', 'copied', 'relocated', 'restored'];
  const kindText = { added: 'Added', removed: 'Removed', updated: 'Updated', moved: 'Moved', copied: 'Copied', relocated: 'Relocated', restored: 'Restored', equal: 'Unchanged' };
  const kindHint = {
    added: 'New since the last sync: not protected by parity yet.',
    removed: 'Deleted since the last sync. Parity still has them until the next sync drops them: bring back any removed by mistake before then.',
    updated: 'Changed since the last sync. Parity has the old version until the next sync.',
    moved: 'Renamed or moved within its disk.',
    copied: 'A copy of a file on another disk.',
    relocated: 'Moved to another disk.',
    restored: 'Put back as it was at the last sync.',
  };
  const present = $derived(kinds.filter((k) => v?.counts?.[k] > 0));
  const changes = $derived(present.reduce((n, k) => n + v.counts[k], 0));

  async function check() {
    busy = true;
    try {
      v = await api.post('/host/differences', { action: 'check' });
      toast('Checking for differences.', 'success', 3000);
      setTimeout(load, 1500);
    } catch (e) {
      toast(e.message, 'error', 8000);
    }
    busy = false;
  }

  async function undelete(e) {
    const ok = await confirm({
      title: 'Bring this file back?',
      message: `${e.path} on ${e.disk}, as it was at the last sync${v.lastSync ? ` (${dateTime(v.lastSync)})` : ''}, from parity. It gets the shares' owner. Only missing files are restored, so nothing that's there is touched. If files on other disks changed since the sync, parity may not match there and it can't be.`,
      confirmLabel: 'Bring it back',
    });
    if (!ok) return;
    try {
      await api.post('/host/recovery', { action: 'undelete', files: [{ disk: e.disk, path: e.path }] });
      toast('Bringing it back: progress and the result are on Recovery.', 'success', 5000);
    } catch (err) {
      toast(err.message, 'error', 10000);
    }
  }
</script>

<div class="page">
  <div class="page-header">
    <div>
      <a class="back" href="/storage"><Icon name="chevron-left" size={14} /> Storage</a>
      <h1>Differences</h1>
      <p class="sub">What's changed on the data disks since parity was last synced.</p>
    </div>
    <a class="btn ghost" href="/storage/recovery"><Icon name="shield" size={15} /> Recovery</a>
  </div>

  {#if error}
    <div class="note error"><Icon name="alert" size={16} /> <span>{error}</span></div>
  {:else if !v}
    <div class="skeleton" style="height:300px"></div>
  {:else}
    <section class="card">
      <div class="card-header"><h2>Change summary</h2></div>
      <div class="card-body stack-v">
        <p class="lead">
          {#if v.running}
            Checking now: SnapRAID is reading every data disk's folders.
          {:else if v.current}
            The changes since the last sync{v.lastSync ? ` (${ago(v.lastSync)})` : ''}. The next parity sync puts them into parity, and drops removed files from it.
          {:else if v.taken}
            The last changes found were put into parity by the sync {ago(v.lastSync)}. Check now to see what's changed since.
          {:else}
            Nothing's been checked yet. Check now to see what's changed since the last sync.
          {/if}
        </p>
        {#if v.taken}<div class="dim small">Checked {ago(v.taken)} ({dateTime(v.taken)}), {v.by === 'check' ? 'with Check now' : 'by the parity sync before it ran'}.</div>{/if}
        {#if v.current}
          <div class="counts">
            <div class="count"><span class="k">{kindText.equal}</span><strong>{(v.counts.equal ?? 0).toLocaleString()}</strong></div>
            {#each present as k (k)}
              <div class="count" title={kindHint[k]}><span class="k">{kindText[k]}</span><strong class={k}>{v.counts[k].toLocaleString()}</strong></div>
            {/each}
          </div>
          {#if !changes}<div class="note success"><Icon name="check" size={16} /> <span>No differences: parity covers everything as it is.</span></div>{/if}
        {/if}
        <div class="row">
          <button onclick={check} disabled={busy || v.running || !!v.why}>{#if v.running}<Icon name="loader" size={14} class="spin" /> Checking…{:else}<Icon name="refresh" size={14} /> Check now{/if}</button>
          <span class="dim small">{v.why || 'Reads every data disk\'s folders, so it wakes the disks that are asleep.'}</span>
        </div>
      </div>
    </section>

    {#if v.current && changes}
      <section class="card">
        <div class="card-header wrap">
          <h2>Changed files</h2>
          <span class="spacer"></span>
          <div class="segmented">
            <button class:active={kind === ''} onclick={() => filter(() => (kind = ''))}>All</button>
            {#each present as k (k)}<button class:active={kind === k} onclick={() => filter(() => (kind = k))}>{kindText[k]}</button>{/each}
          </div>
        </div>
        <div class="card-body filters">
          <select bind:value={disk} onchange={() => filter(() => {})} aria-label="Disk">
            <option value="">All disks</option>
            {#each v.disks as d (d)}<option value={d}>{d}</option>{/each}
          </select>
          <input type="search" placeholder="Find a file or folder" bind:value={q} oninput={() => filter(() => {})} />
          {#if kind}<span class="dim small">{kindHint[kind]}</span>{/if}
        </div>
        {#if v.recover && kind !== 'added'}<div class="note info inset"><Icon name="info" size={16} /> <span>Removed files can't be brought back right now: {v.recover}</span></div>{/if}
        <div class="table-wrap">
          <table class="table">
            <thead><tr><th>Change</th><th>Disk</th><th>Path</th><th></th></tr></thead>
            <tbody>
              {#each v.entries as e, i (i)}
                <tr>
                  <td class="nowrap"><span class="kind {e.kind}">{kindText[e.kind]}</span></td>
                  <td class="mono nowrap">{e.fromDisk && e.fromDisk !== e.disk ? `${e.fromDisk} → ${e.disk}` : e.disk}</td>
                  <td class="path">{#if e.fromPath && e.fromPath !== e.path}<span class="dim">{e.fromPath}</span>{' → '}{/if}{e.path}</td>
                  <td class="actions">{#if e.kind === 'removed'}<button class="sm" onclick={() => undelete(e)} disabled={!!v.recover}>Undelete</button>{/if}</td>
                </tr>
              {:else}
                <tr><td colspan="4" class="dim small">Nothing matches.</td></tr>
              {/each}
            </tbody>
          </table>
        </div>
        <div class="card-body pager">
          <span class="dim small">{v.total ? `${(v.offset + 1).toLocaleString()}–${(v.offset + v.entries.length).toLocaleString()} of ${v.total.toLocaleString()}` : ''}{v.truncated ? ` · the first ${v.listed.toLocaleString()} changed files are listed; the totals above count them all` : ''}</span>
          <span class="spacer"></span>
          <button class="sm ghost" onclick={() => { offset = Math.max(0, offset - limit); load(); }} disabled={offset === 0}><Icon name="chevron-left" size={13} /> Previous</button>
          <button class="sm ghost" onclick={() => { offset += limit; load(); }} disabled={v.offset + v.entries.length >= v.total}>Next <Icon name="chevron-right" size={13} /></button>
        </div>
      </section>
    {/if}
  {/if}
</div>

<style>
  .row { display: flex; gap: 10px; align-items: center; flex-wrap: wrap; }
  .spacer { flex: 1; }
  .small { font-size: 12.5px; }
  .mono { font-family: var(--mono, ui-monospace, monospace); font-size: 12.5px; }
  .nowrap { white-space: nowrap; }
  .back { display: inline-flex; align-items: center; gap: 3px; font-size: 13px; color: var(--text-3); margin-bottom: 4px; }
  .note { display: flex; gap: 10px; align-items: flex-start; padding: 11px 14px; border-radius: 10px; font-size: 13.5px; }
  .note.error { background: var(--red-soft); color: var(--red-text); }
  .note.success { background: var(--green-soft); color: var(--green-text); }
  .note.info { background: var(--surface-2); color: var(--text-2); }
  .note.inset { margin: 0 18px 12px; }
  .note :global(svg) { flex: none; margin-top: 1px; }
  section.card { margin-bottom: 16px; }
  .card-header.wrap { flex-wrap: wrap; row-gap: 8px; }
  .lead { margin: 0; font-size: 13.5px; line-height: 1.5; }
  .counts { display: grid; grid-template-columns: repeat(auto-fill, minmax(130px, 1fr)); gap: 10px; }
  .count { display: grid; gap: 2px; padding: 10px 14px; border: 1px solid var(--border); border-radius: 10px; }
  .count .k { font-size: 12px; color: var(--text-3); text-transform: uppercase; letter-spacing: 0.04em; }
  .count strong { font-size: 20px; font-variant-numeric: tabular-nums; }
  .filters { display: flex; gap: 10px; align-items: center; flex-wrap: wrap; padding-top: 12px; padding-bottom: 12px; }
  .filters select { width: auto; min-width: 130px; }
  .filters input { max-width: 320px; }
  .kind { font-size: 12px; font-weight: 600; text-transform: uppercase; letter-spacing: 0.04em; }
  /* The kind's colour sits beside its name, never instead of it. */
  .added, .kind.added { color: var(--green-text); }
  .removed, .kind.removed { color: var(--red-text); }
  .updated, .kind.updated { color: var(--amber-text); }
  .kind.moved, .kind.copied, .kind.relocated, .kind.restored { color: var(--accent); }
  .path { overflow-wrap: anywhere; font-size: 13px; }
  .actions { text-align: right; white-space: nowrap; }
  .pager { display: flex; gap: 8px; align-items: center; flex-wrap: wrap; padding-top: 10px; padding-bottom: 10px; }
</style>
