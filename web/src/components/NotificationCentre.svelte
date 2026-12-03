<script>
  // The notification centre: everything Homestack and the server's own
  // scripts reported (sent to Discord or ntfy or not), and how each action
  // started here went, with its output to read again after the output panel
  // has closed. Kept on the server, so every browser sees the same list.
  import { api } from '../lib/api.js';
  import { inbox, toast } from '../lib/state.svelte.js';
  import { ago, dateTime } from '../lib/format.js';
  import Icon from '../lib/Icon.svelte';

  let items = $state(null);
  let show = $state('all'); // all | unread
  let expanded = $state(null); // the ID of the one showing its details
  let output = $state({}); // ID -> its output lines, once fetched

  async function load() {
    try {
      const r = await api.get('/notifications');
      items = r.items;
      inbox.unread = r.unread;
    } catch (e) {
      toast(e.message, 'error');
    }
  }
  // Load when opened, and again on every change while open (a new alert,
  // another browser marking some read).
  $effect(() => {
    inbox.tick;
    if (inbox.open) load();
  });

  async function post(path, body) {
    try {
      const r = await api.post(path, body);
      items = r.items;
      inbox.unread = r.unread;
    } catch (e) {
      toast(e.message, 'error');
    }
  }
  const mark = (ids, read = true) => post('/notifications/read', { ids, read });

  async function toggle(it) {
    expanded = expanded === it.id ? null : it.id;
    if (expanded !== it.id) return;
    if (!it.read) mark([it.id]);
    if (it.hasOutput && !output[it.id]) {
      try {
        output[it.id] = (await api.get(`/notifications/${encodeURIComponent(it.id)}`)).output || [];
      } catch (e) {
        output[it.id] = [e.message];
      }
    }
  }

  const shown = $derived((items || []).filter((i) => show === 'all' || !i.read));
  const levelIcon = { info: 'info', success: 'check-circle', warning: 'alert', error: 'x-circle' };
  // Bodies are written for Discord: drop its code fences.
  const plain = (b) => (b || '').split('\n').filter((l) => l.trim() !== '```').join('\n');
  const firstLine = (b) => plain(b).split('\n').find((l) => l.trim()) || '';
  // Only pages within Homestack are linked.
  const inApp = (l) => typeof l === 'string' && /^\/(?![/\\])/.test(l);
  const close = () => (inbox.open = false);
  function onkeydown(e) {
    if (e.key === 'Escape' && inbox.open) close();
  }
</script>

<svelte:window {onkeydown} />

{#if inbox.open}
  <div class="scrim" role="presentation" onclick={close}></div>
  <aside class="drawer" aria-label="Notifications">
    <header>
      <h2>Notifications</h2>
      {#if inbox.unread}<span class="badge accent">{inbox.unread} unread</span>{/if}
      <span class="spacer"></span>
      <button class="ghost icon sm" onclick={close} aria-label="Close"><Icon name="x" /></button>
    </header>
    <div class="bar">
      <div class="segmented">
        <button class:active={show === 'all'} onclick={() => (show = 'all')}>All</button>
        <button class:active={show === 'unread'} onclick={() => (show = 'unread')}>Unread</button>
      </div>
      <span class="spacer"></span>
      <button class="sm ghost" onclick={() => post('/notifications/read', { all: true })} disabled={!inbox.unread}>Mark all read</button>
      <button class="sm ghost" onclick={() => post('/notifications/clear', {})} disabled={!items?.some((i) => i.read)} title="Remove the ones already read">Clear read</button>
    </div>

    <div class="list">
      {#if !items}
        <div class="pad"><div class="skeleton" style="height:180px"></div></div>
      {:else if !shown.length}
        <p class="pad dim">{show === 'unread' && items.length ? 'Nothing unread.' : 'Nothing yet. Alerts from the server, and how what you start here went, show up in this list.'}</p>
      {:else}
        {#each shown as it (it.id)}
          {@const open = expanded === it.id}
          <div class="item {it.level}" class:unread={!it.read} class:open>
            <div class="row">
              <button class="head" onclick={() => toggle(it)} aria-expanded={open}>
                <Icon name={levelIcon[it.level] || 'info'} size={16} />
                <span class="text">
                  <span class="title">{it.title}</span>
                  {#if !open && it.body}<span class="line">{firstLine(it.body)}</span>{/if}
                </span>
                <span class="time" title={dateTime(it.time)}>{ago(it.time)}</span>
              </button>
              {#if !it.read}<button class="ghost icon sm readbtn" onclick={() => mark([it.id])} title="Mark as read" aria-label="Mark as read"><Icon name="check" size={15} /></button>{/if}
            </div>
            {#if open}
              <div class="more">
                {#if it.body}<p class="body">{plain(it.body)}</p>{/if}
                {#if it.hasOutput}<pre class="out">{(output[it.id] || ['Loading…']).join('\n')}</pre>{/if}
                <div class="meta">
                  <span>{dateTime(it.time)}</span>
                  {#if it.sendError}<span class="err">· not sent: {it.sendError}</span>{:else if it.via}<span>· sent to {it.via.split('+').map((v) => ({ discord: 'Discord' })[v] || v).join(' and ')}</span>{/if}
                  <span class="spacer"></span>
                  {#if inApp(it.link)}<a class="btn sm" href={it.link} onclick={close}>Open</a>{/if}
                  <button class="sm ghost" onclick={() => mark([it.id], false)}>Mark unread</button>
                </div>
              </div>
            {/if}
          </div>
        {/each}
      {/if}
    </div>
  </aside>
{/if}

<style>
  .scrim { position: fixed; inset: 0; z-index: 95; background: rgb(10 12 16 / 0.25); }
  .drawer {
    position: fixed; top: 0; right: 0; bottom: 0; z-index: 96; width: min(440px, 100vw);
    display: flex; flex-direction: column; background: var(--surface); border-left: 1px solid var(--border);
    box-shadow: var(--shadow-lg); animation: slide 0.16s ease-out;
  }
  header { display: flex; align-items: center; gap: 10px; padding: 14px 14px 10px 18px; }
  header h2 { margin: 0; font-size: 16px; }
  .bar { display: flex; align-items: center; gap: 6px; padding: 0 14px 10px 18px; border-bottom: 1px solid var(--border); flex-wrap: wrap; }
  .spacer { flex: 1; }
  .list { overflow-y: auto; flex: 1; }
  .pad { padding: 18px; margin: 0; font-size: 13.5px; }
  .item { border-bottom: 1px solid var(--border); }
  .item .row { display: flex; align-items: flex-start; }
  .head { all: unset; box-sizing: border-box; flex: 1; min-width: 0; display: flex; gap: 10px; align-items: flex-start; padding: 12px 8px 12px 18px; cursor: pointer; }
  .head:hover { background: var(--surface-2); }
  .head:focus-visible { outline: 2px solid var(--accent); outline-offset: -2px; }
  .head > :global(svg) { flex: none; margin-top: 2px; color: var(--text-3); }
  .success .head > :global(svg) { color: var(--green); }
  .warning .head > :global(svg) { color: var(--amber); }
  .error .head > :global(svg) { color: var(--red); }
  .text { display: grid; gap: 2px; flex: 1; min-width: 0; }
  .title { font-size: 13.5px; color: var(--text-2); overflow-wrap: anywhere; }
  .unread .title { color: var(--text); font-weight: 600; }
  .line { font-size: 12.5px; color: var(--text-3); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .time { font-size: 12px; color: var(--text-3); white-space: nowrap; margin-top: 1px; }
  .readbtn { margin: 8px 8px 0 0; color: var(--text-3); }
  .unread { background: color-mix(in srgb, var(--accent) 5%, transparent); }
  .more { padding: 0 18px 12px 44px; display: grid; gap: 10px; }
  .body { margin: 0; font-size: 13px; color: var(--text-2); white-space: pre-wrap; overflow-wrap: anywhere; line-height: 1.5; }
  .out { margin: 0; max-height: 260px; overflow: auto; padding: 10px 12px; border-radius: 8px; background: var(--log-bg); color: var(--log-text); font-size: 11.5px; line-height: 1.5; white-space: pre-wrap; word-break: break-word; }
  .meta { display: flex; align-items: center; gap: 6px; flex-wrap: wrap; font-size: 12px; color: var(--text-3); }
  .err { color: var(--red-text); }
  @keyframes slide { from { transform: translateX(16px); opacity: 0; } }
  @media (max-width: 560px) { .more { padding-left: 18px; } }
</style>
