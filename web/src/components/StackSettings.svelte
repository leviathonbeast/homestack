<script>
  // Stacks → Settings: where the stacks are, the address app links use, and
  // how image updates are checked for.
  import { onMount } from 'svelte';
  import { api } from '../lib/api.js';
  import { session, toast } from '../lib/state.svelte.js';
  import { ago } from '../lib/format.js';

  let general = $state(null);
  let stacksDir = $state('');
  let appHost = $state('');
  let hostAddrs = $state([]);
  let updInfo = $state(null);

  onMount(async () => {
    try {
      general = await api.get('/settings');
      stacksDir = general.stacksDir;
      appHost = general.appHost || '';
    } catch (e) {
      toast(e.message, 'error');
    }
    api.get('/updates').then((u) => (updInfo = u)).catch(() => {});
    // The server's own addresses, offered for app links.
    api.get('/settings/access')
      .then((a) => (hostAddrs = a.interfaces.filter((i) => i.kind === 'lan' || i.kind === 'vpn').flatMap((i) => i.addrs.map((addr) => ({ addr, name: i.name })))))
      .catch(() => {});
  });

  async function save(patch, msg = 'Saved') {
    try {
      general = await api.put('/settings/general', patch);
      toast(msg, 'success', 2500);
      return true;
    } catch (e) {
      toast(e.message, 'error');
      return false;
    }
  }
  async function saveAppHost(e) {
    e.preventDefault();
    const h = appHost.trim();
    if (await save({ appHost: h }, h ? `App links now use ${h}` : 'App links use the address you opened Homestack on')) session.appHost = general.appHost || '';
  }
</script>

{#if !general}
  <div class="skeleton" style="height:240px"></div>
{:else}
  <div class="stack-v">
    <form class="field" onsubmit={(e) => { e.preventDefault(); save({ stacksDir }); }}>
      <span>Stacks folder</span>
      <div class="row"><input class="mono" bind:value={stacksDir} /><button type="submit" disabled={stacksDir === general.stacksDir}>Save</button></div>
      <span class="hint">Every folder in it with a compose file is a stack. When Homestack runs in Docker, mount this folder at the same path inside its container.</span>
    </form>

    <form class="field" onsubmit={saveAppHost}>
      <span>Address for app links</span>
      <div class="row">
        <input class="mono" bind:value={appHost} placeholder={location.hostname} list="host-addrs" autocapitalize="off" spellcheck="false" />
        <button type="submit" disabled={appHost.trim() === (general.appHost || '')}>Save</button>
      </div>
      <datalist id="host-addrs">{#each hostAddrs as h}<option value={h.addr}>{h.name}</option>{/each}</datalist>
      <span class="hint">Links to your apps' pages use this in place of <code>[HOST]</code>. Empty: the address you opened Homestack on (now <code>{location.hostname}</code>). Set it when you reach Homestack on a management address your apps don't answer on.</span>
    </form>

    <label class="field">
      <span>Check for newer images</span>
      <select value={general.updateCheckHours} onchange={(e) => save({ updateCheckHours: +e.target.value })} style="width:auto">
        <option value={0}>Never</option><option value={1}>Every hour</option><option value={6}>Every 6 hours</option>
        <option value={12}>Every 12 hours</option><option value={24}>Daily</option><option value={168}>Weekly</option>
      </select>
      <span class="hint">Only compares versions with the registry; nothing is updated until you choose to. {#if updInfo?.lastRun}Last checked {ago(updInfo.lastRun)}.{/if}</span>
    </label>

    <label class="toggle">
      <input type="checkbox" checked={general.pruneAfterUpdate} onchange={(e) => save({ pruneAfterUpdate: e.target.checked })} />
      <span><strong>Remove old images after an update</strong><small>Frees disk space, but rolling back then means pulling the old image again.</small></span>
    </label>
  </div>
{/if}

<style>
  .field { display: grid; gap: 6px; }
  .field > span:first-child { font-size: 13px; font-weight: 500; }
  .row { display: flex; gap: 8px; align-items: center; }
  .hint { font-size: 12.5px; color: var(--text-3); }
  .toggle { display: flex; gap: 10px; align-items: flex-start; cursor: pointer; }
  .toggle input { margin-top: 3px; width: 16px; height: 16px; accent-color: var(--accent); flex: none; }
  .toggle span { display: grid; }
  .toggle small { color: var(--text-3); font-size: 12.5px; }
</style>
