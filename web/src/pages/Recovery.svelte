<script>
  // Bringing back files removed since the last sync, and healing the
  // silent errors scrubs found, both from parity; and what's been brought
  // back or healed since the last sync.
  import { onMount } from 'svelte';
  import { api } from '../lib/api.js';
  import { toast, confirm } from '../lib/state.svelte.js';
  import { ago, dateTime } from '../lib/format.js';
  import Icon from '../lib/Icon.svelte';

  let v = $state(null);
  let error = $state('');
  let busy = $state(false);
  let patterns = $state('');
  let matches = $state(null); // what the patterns would bring back
  let showAll = $state(false);

  async function load() {
    try {
      v = await api.get('/host/recovery');
      error = '';
    } catch (e) {
      error = e.message;
    }
  }
  onMount(() => {
    let t;
    const tick = async () => {
      await load();
      t = setTimeout(tick, v?.running ? 3000 : 20000);
    };
    tick();
    return () => clearTimeout(t);
  });

  const lines = $derived(patterns.split('\n').map((l) => l.trim()).filter(Boolean));

  async function preview() {
    busy = true;
    try {
      matches = (await api.post('/host/recovery', { action: 'preview', patterns: lines })).matches;
    } catch (e) {
      matches = null;
      toast(e.message, 'error', 8000);
    }
    busy = false;
  }

  async function undelete() {
    const n = matches.length;
    const ok = await confirm({
      title: `Bring back ${n} file${n === 1 ? '' : 's'}?`,
      message: `As they were at the last sync${v.lastSync ? ` (${dateTime(v.lastSync)})` : ''}, from parity, with the shares' owner. Only missing files are restored: nothing that's there is touched. Where files on other disks changed since the sync, parity may not match and a file can't be brought back; the summary below says which.`,
      confirmLabel: `Bring back ${n} file${n === 1 ? '' : 's'}`,
    });
    if (!ok) return;
    busy = true;
    try {
      v = await api.post('/host/recovery', { action: 'undelete', files: matches.map((m) => ({ disk: m.disk, path: m.path })) });
      matches = null;
      toast('Bringing them back.', 'success', 4000);
    } catch (e) {
      toast(e.message, 'error', 10000);
    }
    busy = false;
  }

  async function heal() {
    const ok = await confirm({
      title: 'Heal the silent errors?',
      message: `SnapRAID rewrites the ${v.bad} damaged block${v.bad === 1 ? '' : 's'} from parity (snapraid -e fix), then checks them again (snapraid -p bad scrub). Only the damaged parts change; the files keep their owners. It needs every disk, and the mover and parity jobs wait until it's done.`,
      confirmLabel: 'Heal',
    });
    if (!ok) return;
    busy = true;
    try {
      v = await api.post('/host/recovery', { action: 'heal' });
      toast('Healing.', 'success', 3000);
    } catch (e) {
      toast(e.message, 'error', 10000);
    }
    busy = false;
  }

  const statusText = { recovered: 'Fixed', unrecoverable: 'Lost' };
  const howText = { undelete: 'Undelete', heal: 'Heal' };
</script>

<div class="page">
  <div class="page-header">
    <div>
      <a class="back" href="/storage"><Icon name="chevron-left" size={14} /> Storage</a>
      <h1>Recovery</h1>
      <p class="sub">Bringing back deleted files, and healing silent errors, from parity.</p>
    </div>
    <a class="btn ghost" href="/storage/differences"><Icon name="layers" size={15} /> Differences</a>
  </div>

  {#if error}
    <div class="note error"><Icon name="alert" size={16} /> <span>{error}</span></div>
  {:else if !v}
    <div class="skeleton" style="height:360px"></div>
  {:else}
    {#if v.running}
      <div class="note info"><Icon name="loader" size={16} class="spin" /> <span><strong>{v.running.title}</strong>{v.running.progress != null ? ` · ${Math.round(v.running.progress)}%` : ''}{v.running.step ? ` · ${v.running.step}` : ''}</span></div>
    {:else if v.why}
      <div class="note warning"><Icon name="info" size={16} /> <span>{v.why}</span></div>
    {/if}

    <div class="two">
      <section class="card">
        <div class="card-header"><h2>Undelete files</h2></div>
        <div class="card-body stack-v">
          <p class="lead">Brings back files removed since the last sync, as they were then. Only missing files are restored: nothing that's there is overwritten.</p>
          {#if !v.diffCurrent}
            <div class="note info"><Icon name="info" size={16} /> <span>To see what was removed, check for differences first. <a href="/storage/differences">Differences</a></span></div>
          {:else}
            <div class="dim small">From the differences checked {ago(v.diffTaken)}: {v.removed.toLocaleString()} file{v.removed === 1 ? '' : 's'} removed since the last sync.</div>
          {/if}
          <label class="field">
            <span>Names, folders or patterns, one per line</span>
            <textarea rows="4" bind:value={patterns} oninput={() => (matches = null)} placeholder={'*.mp4\nfamily_docs/\nMedia/Films/lost.mkv'} spellcheck="false" disabled={!v.diffCurrent}></textarea>
          </label>
          <div class="dim small hint"><code>*.mp4</code> a name anywhere · <code>family_docs/</code> everything in that folder · <code>Films/*.mkv</code> a path · <code>/Media/a.mkv</code> from the disk's root. <code>*</code> stays within a folder.</div>
          {#if matches}
            <div class="matches">
              <div class="small"><strong>{matches.length}</strong> removed file{matches.length === 1 ? '' : 's'} match.</div>
              {#if matches.length}
                <ul>{#each matches.slice(0, 50) as m, i (i)}<li><span class="mono">{m.disk}</span> {m.path}</li>{/each}</ul>
                {#if matches.length > 50}<div class="dim small">…and {matches.length - 50} more.</div>{/if}
              {/if}
            </div>
          {/if}
          <div class="row">
            {#if matches?.length}
              <button class="primary" onclick={undelete} disabled={busy || !!v.running || !!v.why}>Bring back {matches.length} file{matches.length === 1 ? '' : 's'}</button>
              <button class="ghost" onclick={() => (matches = null)}>Change</button>
            {:else}
              <button onclick={preview} disabled={busy || !lines.length || !v.diffCurrent}>Find them</button>
            {/if}
          </div>
        </div>
      </section>

      <section class="card">
        <div class="card-header"><h2>Silent data errors</h2></div>
        <div class="card-body stack-v">
          <p class="lead">Parity checks (scrubs) find data that changed on a disk without being written, like bit rot. Healing rewrites just the damaged blocks from parity, then checks them again.</p>
          <div class="count"><span class="k">Damaged blocks</span><strong class={v.bad ? 'red-t' : 'green-t'}>{v.bad}</strong></div>
          <div class="dim small">{v.bad ? 'Found by a parity check. Heal them before replacing anything.' : 'None recorded: the array is healthy.'}{v.statusAt ? ` From SnapRAID's status ${ago(v.statusAt)}.` : ''}</div>
          <div class="row"><button class="primary" onclick={heal} disabled={busy || !v.bad || !!v.running || !!v.why}>Heal silent errors</button></div>
        </div>
      </section>
    </div>

    <section class="card">
      <div class="card-header"><h2>Recovery summary</h2><span class="dim small hide-sm">Since the last sync{v.lastSync ? ` (${ago(v.lastSync)})` : ''}; cleared by the next one</span></div>
      <div class="card-body stack-v">
        <div class="counts">
          <div class="count"><span class="k">Fixed</span><strong class={v.fixed ? 'green-t' : ''}>{v.fixed}</strong></div>
          <div class="count"><span class="k">Lost</span><strong class={v.lost ? 'red-t' : ''}>{v.lost}</strong></div>
        </div>
        {#if v.lost}<div class="dim small">A lost file couldn't be rebuilt: parity no longer matches there, because files on other disks changed since the last sync. Its partial copy was removed.</div>{/if}
      </div>
      {#if v.files.length}
        <div class="table-wrap">
          <table class="table">
            <thead><tr><th>Status</th><th>How</th><th>Disk</th><th>Path</th><th>When</th></tr></thead>
            <tbody>
              {#each showAll ? v.files : v.files.slice(0, 100) as f, i (i)}
                <tr>
                  <td class="nowrap {f.status === 'recovered' ? 'green-t' : 'red-t'}"><strong>{statusText[f.status] || f.status}</strong></td>
                  <td class="nowrap">{howText[f.how] || f.how}</td>
                  <td class="mono nowrap">{f.disk}</td>
                  <td class="path">{f.path}</td>
                  <td class="dim small nowrap" title={dateTime(f.time)}>{ago(f.time)}</td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
        {#if v.files.length > 100}<div class="card-body"><button class="sm ghost" onclick={() => (showAll = !showAll)}>{showAll ? 'Fewer' : `All ${v.files.length}`}</button></div>{/if}
      {/if}
    </section>
  {/if}
</div>

<style>
  .row { display: flex; gap: 10px; align-items: center; flex-wrap: wrap; }
  .small { font-size: 12.5px; }
  .mono { font-family: var(--mono, ui-monospace, monospace); font-size: 12.5px; }
  .nowrap { white-space: nowrap; }
  .back { display: inline-flex; align-items: center; gap: 3px; font-size: 13px; color: var(--text-3); margin-bottom: 4px; }
  .note { display: flex; gap: 10px; align-items: flex-start; padding: 11px 14px; border-radius: 10px; font-size: 13.5px; margin-bottom: 14px; }
  .card-body .note { margin-bottom: 0; }
  .note.error { background: var(--red-soft); color: var(--red-text); }
  .note.warning { background: var(--amber-soft); color: var(--amber-text); }
  .note.info { background: var(--surface-2); color: var(--text-2); }
  .note :global(svg) { flex: none; margin-top: 1px; }
  section.card { margin-bottom: 16px; }
  .two { display: grid; grid-template-columns: repeat(auto-fit, minmax(340px, 1fr)); gap: 16px; }
  .lead { margin: 0; font-size: 13.5px; line-height: 1.5; }
  .field { display: grid; gap: 6px; font-size: 13px; }
  textarea { width: 100%; font-family: var(--mono, ui-monospace, monospace); font-size: 13px; resize: vertical; }
  .hint { line-height: 1.6; }
  .hint code { font-size: 12px; }
  .matches { border: 1px solid var(--border); border-radius: 10px; padding: 10px 14px; max-height: 260px; overflow: auto; }
  .matches ul { margin: 6px 0 0; padding-left: 18px; font-size: 13px; display: grid; gap: 3px; overflow-wrap: anywhere; }
  .counts { display: flex; gap: 10px; flex-wrap: wrap; }
  .count { display: grid; gap: 2px; padding: 10px 14px; border: 1px solid var(--border); border-radius: 10px; min-width: 130px; }
  .count .k { font-size: 12px; color: var(--text-3); text-transform: uppercase; letter-spacing: 0.04em; }
  .count strong { font-size: 20px; font-variant-numeric: tabular-nums; }
  .green-t { color: var(--green-text); }
  .red-t { color: var(--red-text); }
  .path { overflow-wrap: anywhere; font-size: 13px; }
</style>
