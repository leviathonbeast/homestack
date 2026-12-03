<script>
  // VMs → Settings: where new VM disks, installer ISOs and templates go.
  import { onMount } from 'svelte';
  import { api } from '../lib/api.js';
  import { toast } from '../lib/state.svelte.js';

  let general = $state(null);
  let f = $state({ vmDomainsDir: '', vmIsosDir: '', vmTemplatesDir: '' });
  onMount(async () => {
    try {
      general = await api.get('/settings');
      f = { vmDomainsDir: general.vmDomainsDir, vmIsosDir: general.vmIsosDir, vmTemplatesDir: general.vmTemplatesDir };
    } catch (e) {
      toast(e.message, 'error');
    }
  });
  const dirty = $derived(general && Object.keys(f).some((k) => f[k] !== general[k]));
  async function save(e) {
    e.preventDefault();
    try {
      general = await api.put('/settings/general', { ...f });
      toast('Saved', 'success', 2500);
    } catch (err) {
      toast(err.message, 'error');
    }
  }
</script>

{#if !general}
  <div class="skeleton" style="height:200px"></div>
{:else}
  <form class="stack-v" onsubmit={save}>
    <label class="field"><span>Folder for new VM disks</span><input class="mono" bind:value={f.vmDomainsDir} /></label>
    <label class="field"><span>Folder with installer ISOs</span><input class="mono" bind:value={f.vmIsosDir} />
      <span class="hint">When Homestack runs in Docker, mount this folder into its container at the same path, so the ISOs can be listed.</span></label>
    <label class="field"><span>Folder for VM templates</span><input class="mono" bind:value={f.vmTemplatesDir} />
      <span class="hint">Where template disk images go. Templates already made stay where they are.</span></label>
    <div><button type="submit" class="primary" disabled={!dirty}>Save</button></div>
  </form>
{/if}

<style>
  .field { display: grid; gap: 6px; }
  .field > span:first-child { font-size: 13px; font-weight: 500; }
  .hint { font-size: 12.5px; color: var(--text-3); }
</style>
