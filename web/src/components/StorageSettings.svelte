<script>
  // Storage → Settings: how the disks are looked after (spin down, and when
  // the health checks run), the ZFS cache limit, and where everything is
  // mounted. The jobs' own settings are on their cards in Storage → Jobs.
  import ScheduleEditor from './ScheduleEditor.svelte';
  import SpinDown from './SpinDown.svelte';
  import ZfsArc from './ZfsArc.svelte';
  import StorageLayout from './StorageLayout.svelte';

  let { sched, onsched } = $props();
  const checks = $derived(['disk-temp', 'space', 'smart'].map((id) => sched?.tasks.find((t) => t.id === id)).filter(Boolean));
</script>

<div class="settings">
  <SpinDown />

  {#if checks.length}
    <section class="card">
      <div class="card-header"><h2>Health checks</h2><span class="dim small hide-sm">They alert through <a href="/settings/notifications">Notifications</a></span></div>
      {#each checks as t (t.id)}
        <div class="check">
          <div><strong>{t.title}</strong><div class="desc">{t.desc}</div></div>
          <ScheduleEditor task={t} onsaved={onsched} />
        </div>
      {/each}
    </section>
  {/if}

  <ZfsArc />
  <StorageLayout />
</div>

<style>
  .settings { display: grid; gap: 16px; }
  .check { display: grid; gap: 10px; padding: 14px 18px; border-bottom: 1px solid var(--border); }
  .check:last-child { border-bottom: 0; }
  .check strong { font-size: 14px; }
  .desc { font-size: 13px; color: var(--text-2); margin-top: 2px; }
  .small { font-size: 12.5px; }
</style>
