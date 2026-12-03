<script>
  // The dashboard: what's happening now (a storage job, an error), one card
  // per area saying how it is and linking to its page, the server's live
  // load, the apps, and the busiest containers. Details live on each area's
  // own page, once.
  import { onMount } from 'svelte';
  import { api } from '../lib/api.js';
  import { live, features } from '../lib/state.svelte.js';
  import { bytes, percent, duration, ago, rate, bitrate, linkSpeed } from '../lib/format.js';
  import Icon from '../lib/Icon.svelte';
  import AppLauncher from '../components/AppLauncher.svelte';
  import Sparkline from '../components/Sparkline.svelte';

  let data = $state(null);
  let error = $state('');
  let vms = $state(null);
  let st = $state(null); // the host agent's status (storage), when it's running
  let topBy = $state('cpu');

  async function load() {
    if (features.vms) api.get('/vms').then((v) => (vms = v)).catch(() => {});
    try {
      data = await api.get('/dashboard');
      error = '';
    } catch (e) {
      error = e.message;
    }
  }
  async function loadStorage() {
    if (!features.host) return;
    st = await api.get('/host/status').catch(() => null);
  }

  onMount(() => {
    const t = setInterval(load, 5000);
    const t2 = setInterval(loadStorage, 10000);
    return () => (clearInterval(t), clearInterval(t2));
  });
  $effect(() => {
    live.tick;
    load();
  });
  $effect(() => {
    if (features.host) loadStorage();
  });

  const h = $derived(data?.host);
  const c = $derived(data?.counts);
  const hist = $derived(data?.history || []);
  const managed = $derived((data?.stacks || []).filter((s) => !s.external));
  const withUpdates = $derived(managed.filter((s) => s.updateAvailable || s.pulled));
  const top = $derived(data?.top?.[topBy] || []);
  // Bars: CPU against one full core at least, memory against the biggest here.
  const cpuMax = $derived(Math.max(100, ...top.map((t) => t.cpu)));
  const memMax = $derived(Math.max(1, ...top.map((t) => t.mem)));

  const pct = (a, b) => (b ? Math.min(100, (a / b) * 100) : 0);
  const level = (p) => (p >= 90 ? 'red' : p >= 75 ? 'amber' : '');
  const tempLevel = (t) => (t >= 85 ? 'red' : t >= 72 ? 'amber' : '');
  const series = (key) => hist.map((p) => p[key] || 0);

  // Storage summary (host agent)
  const arrayPct = $derived(st ? pct(st.totals.used, st.totals.size) : 0);
  const cachePct = $derived(st?.cache ? pct(st.cache.used, st.cache.size) : 0);
  const awake = $derived((st?.disks || []).filter((d) => d.temp != null));
  // The disk nearest its alert limit (each kind of disk has its own).
  const over = (d) => d.temp - (d.tempWarn || 45);
  const hottest = $derived(awake.reduce((m, d) => (m == null || over(d) > over(m) ? d : m), null));
  const diskName = (d) => d.label || d.role || d.name;
  const failing = $derived((st?.disks || []).filter((d) => d.health === 'failed'));
  const storageErrors = $derived((st?.warnings || []).filter((w) => w.level === 'error'));
  // Storage in a word or two: the worst thing first.
  const storageLine = $derived.by(() => {
    if (!st) return null;
    if (storageErrors.length) return { text: storageErrors[0].text, tone: 'red' };
    if (failing.length) return { text: `${failing.length} disk${failing.length === 1 ? '' : 's'} failing`, tone: 'red' };
    const p = st.parity;
    const behind = p?.configured && p.synced && !p.syncing && p.daysSinceSync >= 3;
    if (behind) return { text: `Parity ${parityText.toLowerCase()}`, tone: 'amber' };
    if (hottest && hottest.temp >= (hottest.tempCrit || 50)) return { text: `${diskName(hottest)} at ${hottest.temp}°C`, tone: 'red' };
    if (hottest && hottest.temp >= (hottest.tempWarn || 45)) return { text: `${diskName(hottest)} at ${hottest.temp}°C`, tone: 'amber' };
    return { text: 'Healthy', tone: 'green' };
  });
  const parityText = $derived.by(() => {
    const p = st?.parity;
    if (!p) return '';
    if (!p.installed) return 'Not installed';
    if (!p.configured) return 'Not set up';
    if (p.syncing) {
      const r = st.running?.action === 'parity-sync' ? st.running : null;
      return `${r?.paused ? 'Sync paused' : 'Syncing'}${r?.progress != null ? ` · ${r.progress}%` : '…'}`;
    }
    if (!p.synced) return 'No parity yet';
    return p.daysSinceSync === 0 ? 'Up to date' : `${p.daysSinceSync} day${p.daysSinceSync === 1 ? '' : 's'} behind`;
  });
</script>

<div class="page">
  <div class="page-header">
    <div>
      <h1>Dashboard</h1>
      {#if data}
        <p class="sub">{data.docker.name} · {data.docker.os} · up {duration(h.uptimeSec)}</p>
      {:else}
        <p class="sub">&nbsp;</p>
      {/if}
    </div>
  </div>

  {#if error}
    <div class="card body-pad error-card"><Icon name="alert" /> {error}</div>
  {/if}

  {#if st?.running}
    {@const j = st.running}
    <a class="card jobline" href="/storage">
      {#if j.paused}<Icon name="pause" size={15} />{:else}<Icon name="loader" size={15} class="spin" />{/if}
      <strong>{j.title}</strong>
      {#if j.progress != null}<div class="meter thin grow" class:amber={j.paused}><div style="width:{j.progress}%"></div></div><span>{j.progress}%</span>{:else}<span class="grow dim truncate">{j.step || ''}</span>{/if}
      {#if j.paused}<span class="amber-t">Paused</span>{:else if j.eta}<span class="dim hide-sm">{j.eta} left</span>{/if}
    </a>
  {/if}
  {#each storageErrors as w}
    <a class="note err" href="/storage"><Icon name="alert" size={15} /> {w.text}</a>
  {/each}

  <section class="areas">
    <a class="card area" href="/stacks">
      <div class="label"><Icon name="layers" size={15} /> Apps</div>
      <div class="mv">{c ? `${c.stackStatus.running + c.stackStatus.partial} of ${c.stacks} stacks running` : '–'}</div>
      <div class="foot">{c ? `${c.containersRunning} containers running` : ' '}{#if withUpdates.length}<span class="upd">{` · ${withUpdates.length} update${withUpdates.length === 1 ? '' : 's'}`}</span>{/if}</div>
    </a>
    {#if features.vms}
      <a class="card area" href="/vms">
        <div class="label"><Icon name="vm" size={15} /> VMs</div>
        <div class="mv">{vms ? `${vms.filter((v) => v.state === 'running').length} of ${vms.length} running` : '–'}</div>
        <div class="foot">&nbsp;</div>
      </a>
    {/if}
    {#if st}
      <a class="card area" href="/storage">
        <div class="label"><Icon name="disk" size={15} /> Storage</div>
        <div class="mv {storageLine.tone}-t" title={storageLine.text}>{storageLine.text}</div>
        <div class="meter thin {level(arrayPct)}"><div style="width:{arrayPct}%"></div></div>
        <div class="foot">{bytes(st.totals.free, 1)} free{st.parity?.configured ? ` · parity ${parityText.toLowerCase()}` : ''}</div>
      </a>
      <a class="card area" href="/power">
        <div class="label"><Icon name="power" size={15} /> Power</div>
        {#if st.ups}
          {@const u = st.ups}
          <div class="mv {u.error ? 'amber-t' : u.onBattery ? 'red-t' : 'green-t'}">{u.error ? 'UPS not answering' : u.onBattery ? 'On battery' : 'On mains'}</div>
          <div class="foot">{u.charge != null ? `Battery ${Math.round(u.charge)}%` : ''}{u.runtime != null ? ` · ${Math.round(u.runtime / 60)} min runtime` : ''}</div>
        {:else}
          <div class="mv">Up {data ? duration(h.uptimeSec) : '–'}</div>
          <div class="foot">No UPS set up</div>
        {/if}
      </a>
    {:else}
      {#each h?.disks || [] as d}
        <div class="card area">
          <div class="label"><Icon name="disk" size={15} /> {d.label === 'Stacks' ? 'Stacks folder' : 'System disk'}</div>
          <div class="mv">{bytes(d.total - d.used)} free <small>of {bytes(d.total)}</small></div>
          <div class="meter thin {level(pct(d.used, d.total))}"><div style="width:{pct(d.used, d.total)}%"></div></div>
          <div class="foot mono truncate" title={d.path}>{d.path}</div>
        </div>
      {/each}
    {/if}
  </section>

  <section class="grid4">
    <div class="card tile">
      <div class="label"><Icon name="cpu" size={15} /> CPU
        {#if h?.cpuTemp != null}<span class="temp {tempLevel(h.cpuTemp)}" title="CPU temperature"><Icon name="thermometer" size={12} />{Math.round(h.cpuTemp)}°C</span>{/if}
      </div>
      <div class="value">{data ? percent(h.cpuPercent) : '–'}</div>
      <Sparkline series={[{ values: series('cpu'), color: 'var(--accent)' }]} max={100} label="CPU use, last 15 minutes" />
      <div class="foot" title={h?.cpuModel}>{data ? `${h.cpuThreads || data.docker.cpus} threads · load ${h.load1.toFixed(2)}, ${h.load5.toFixed(2)}, ${h.load15.toFixed(2)}` : ''}</div>
    </div>
    <div class="card tile">
      <div class="label"><Icon name="memory" size={15} /> Memory</div>
      <div class="value">{data ? bytes(h.memUsed) : '–'} <small>{data ? `of ${bytes(h.memTotal, 0)}` : ''}</small></div>
      {#if data}
        <div class="stackbar" title="Programs {bytes(h.memUsed)} · ZFS cache {bytes(h.memArc)} · page cache {bytes(h.memCache)} · free {bytes(h.memFree)}">
          <div class="seg used" style="width:{pct(h.memUsed, h.memTotal)}%"></div>
          <div class="seg arc" style="width:{pct(h.memArc, h.memTotal)}%"></div>
          <div class="seg cache" style="width:{pct(h.memCache, h.memTotal)}%"></div>
        </div>
      {/if}
      <Sparkline series={[{ values: series('mem'), color: 'var(--accent)' }]} max={100} height={22} label="Memory use, last 15 minutes" />
      <div class="foot">{#if data}{h.memArc ? `ZFS cache ${bytes(h.memArc)} · ` : ''}cache {bytes(h.memCache, 0)} · {bytes(h.memFree, 0)} free{h.swapUsed ? ` · swap ${bytes(h.swapUsed)}` : ''}{/if}</div>
    </div>
    <div class="card tile">
      <div class="label"><Icon name="network" size={15} /> Network</div>
      <div class="value two"><span><span class="arrow in">↓</span>{data ? bitrate(h.netRx) : '–'}</span><span><span class="arrow out">↑</span>{data ? bitrate(h.netTx) : '–'}</span></div>
      <Sparkline series={[{ values: series('netRx'), color: 'var(--accent)' }, { values: series('netTx'), color: 'var(--green)' }]} label="Network traffic, last 15 minutes" />
      <div class="foot truncate">{(h?.ifaces || []).map((i) => `${i.name}${i.up ? (i.speed ? ` ${linkSpeed(i.speed)}` : '') : ' down'}`).join(' · ') || 'No network ports found'}</div>
    </div>
    <div class="card tile">
      <div class="label"><Icon name="disk" size={15} /> Disk activity</div>
      <div class="value two"><span><span class="arrow in">R</span>{data ? rate(h.diskRead) : '–'}</span><span><span class="arrow out">W</span>{data ? rate(h.diskWrite) : '–'}</span></div>
      <Sparkline series={[{ values: series('diskRead'), color: 'var(--accent)' }, { values: series('diskWrite'), color: 'var(--amber)' }]} label="Disk reads and writes, last 15 minutes" />
      <div class="foot">All physical disks · last 15 minutes</div>
    </div>
  </section>

  <AppLauncher />

  <section class="card busiest">
    <div class="card-header"><h2>Busiest containers</h2></div>
    {#if !data}
      <div class="card-body"><div class="skeleton" style="height:120px"></div></div>
    {:else if !top.length}
      <div class="card-body dim small">{c?.containersRunning ? 'Measuring… figures appear in a few seconds.' : 'No containers are running.'}</div>
    {:else}
      <div class="trow thead">
        <span>Container</span>
        {#each [['cpu', 'CPU'], ['mem', 'Memory']] as [key, label]}
          <button class="sort" class:on={topBy === key} aria-pressed={topBy === key} title="Busiest by {label.toLowerCase()}" onclick={() => (topBy = key)}>
            {label}{#if topBy === key}<Icon name="chevron-down" size={13} />{/if}
          </button>
        {/each}
      </div>
      {#each top as t (t.id)}
        <a class="trow" href="/containers/{t.id}">
          <span class="tname"><strong class="truncate">{t.name}</strong>{#if t.stack}<span class="dim small truncate">{t.stack}</span>{/if}</span>
          <div class="metric"><div class="meter thin"><div style="width:{pct(t.cpu, cpuMax)}%"></div></div><span class="tval">{percent(t.cpu)}</span></div>
          <div class="metric"><div class="meter thin"><div style="width:{pct(t.mem, memMax)}%"></div></div><span class="tval">{bytes(t.mem)}</span></div>
        </a>
      {/each}
    {/if}
  </section>

  {#if data}
    <details class="card about">
      <summary>About this server</summary>
      <dl class="sys">
        <div><dt>Processor</dt><dd>{h.cpuModel || `${data.docker.cpus} CPUs`}{h.cpuModel ? ` · ${h.cpuThreads} threads` : ''}</dd></div>
        <div><dt>System</dt><dd>{data.docker.os} · {data.docker.arch}</dd></div>
        <div><dt>Kernel</dt><dd class="mono">{data.docker.kernel}</dd></div>
        <div><dt>Docker</dt><dd>{data.docker.version} · {data.docker.storageDriver}</dd></div>
        <div><dt>Processes</dt><dd>{h.procs}</dd></div>
        <div><dt>Swap</dt><dd>{h.swapTotal ? `${bytes(h.swapUsed)} of ${bytes(h.swapTotal)}` : 'None'}</dd></div>
        {#if h.memArcMax}<div><dt>ZFS cache limit</dt><dd>{bytes(h.memArcMax, 0)} · <a href="/storage/settings">change</a></dd></div>{/if}
        {#each h.disks as d}
          <div><dt>{d.label === 'Stacks' ? 'Stacks folder' : 'System disk'}</dt><dd>{bytes(d.total - d.used)} free of {bytes(d.total)}</dd></div>
        {/each}
      </dl>
    </details>
  {/if}
</div>

<style>
  .grid4 { display: grid; grid-template-columns: repeat(4, minmax(0, 1fr)); gap: 14px; margin-bottom: 14px; }
  .tile { padding: 14px 16px 12px; display: grid; gap: 6px; align-content: start; }
  .label { display: flex; align-items: center; gap: 7px; font-size: 13px; color: var(--text-2); font-weight: 500; }
  .temp { margin-left: auto; display: inline-flex; align-items: center; gap: 2px; font-size: 12px; color: var(--text-2); font-variant-numeric: tabular-nums; }
  .temp.amber { color: var(--amber-text); }
  .temp.red { color: var(--red-text); }
  .value { font-size: 22px; font-weight: 600; letter-spacing: -0.02em; font-variant-numeric: tabular-nums; white-space: nowrap; }
  .value small { font-size: 13px; font-weight: 400; color: var(--text-3); }
  .value.two { display: flex; gap: 14px; font-size: 17px; flex-wrap: wrap; }
  .arrow { font-size: 12px; font-weight: 600; margin-right: 4px; }
  .arrow.in { color: var(--accent); }
  .arrow.out { color: var(--green); }
  .tile:nth-child(4) .arrow.out { color: var(--amber); }
  .foot { font-size: 12px; color: var(--text-3); min-height: 17px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
  .stackbar { display: flex; height: 7px; border-radius: 99px; overflow: hidden; background: var(--surface-2); }
  .seg.used { background: var(--accent); }
  .seg.arc { background: color-mix(in srgb, var(--accent) 45%, var(--surface-2)); }
  .seg.cache { background: color-mix(in srgb, var(--text-3) 35%, var(--surface-2)); }
  .areas { display: grid; grid-template-columns: repeat(auto-fit, minmax(210px, 1fr)); gap: 14px; margin-bottom: 14px; }
  .area { padding: 14px 16px 12px; display: grid; gap: 6px; align-content: start; color: var(--text); transition: border-color 0.12s; }
  a.area:hover { text-decoration: none; border-color: var(--border-strong); }
  .area .upd { color: var(--amber-text); }
  .mv { font-size: 16px; font-weight: 600; font-variant-numeric: tabular-nums; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
  .mv small { font-size: 12px; font-weight: 400; color: var(--text-3); }
  .green-t { color: var(--green-text); }
  .amber-t { color: var(--amber-text); }
  .red-t { color: var(--red-text); }
  .jobline { display: flex; align-items: center; gap: 10px; padding: 10px 16px; margin-bottom: 12px; color: var(--text); font-size: 13.5px; border-color: color-mix(in srgb, var(--accent) 40%, var(--border)); }
  .jobline:hover { text-decoration: none; }
  .jobline :global(svg) { color: var(--accent); flex: none; }
  .grow { flex: 1; min-width: 0; }
  .meter.thin { height: 5px; }
  .note { display: flex; gap: 8px; align-items: center; padding: 10px 14px; border-radius: 10px; margin-bottom: 10px; font-size: 13.5px; }
  .note.err { background: var(--red-soft); color: var(--red-text); }
  .note:hover { text-decoration: none; filter: brightness(0.98); }
  .busiest { margin: 18px 0; }
  .about summary { padding: 12px 18px; cursor: pointer; font-size: 13.5px; font-weight: 500; color: var(--text-2); }
  .about[open] summary { border-bottom: 1px solid var(--border); }
  .sys { display: grid; grid-template-columns: repeat(auto-fill, minmax(min(100%, 230px), 1fr)); gap: 12px 24px; margin: 0; padding: 14px 18px; font-size: 13px; }
  .sys > div { display: grid; gap: 2px; min-width: 0; align-content: start; }
  .sys dt { color: var(--text-3); font-size: 12px; }
  .sys dd { margin: 0; overflow-wrap: anywhere; }
  .trow { display: grid; grid-template-columns: minmax(0, 1.3fr) minmax(0, 1fr) minmax(0, 1fr); gap: 24px; align-items: center; padding: 9px 18px; border-bottom: 1px solid var(--border); color: var(--text); font-size: 13.5px; }
  .trow:last-child { border-bottom: 0; }
  a.trow:hover { background: var(--surface-2); text-decoration: none; }
  .thead { padding-top: 7px; padding-bottom: 7px; font-size: 12px; color: var(--text-3); }
  .sort { all: unset; cursor: pointer; display: inline-flex; align-items: center; gap: 3px; color: var(--text-3); }
  .sort:hover, .sort.on { color: var(--text); }
  .sort:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; border-radius: 4px; }
  .tname { display: grid; min-width: 0; line-height: 1.3; }
  .metric { display: grid; grid-template-columns: minmax(40px, 1fr) 76px; gap: 12px; align-items: center; min-width: 0; }
  .tval { text-align: right; font-variant-numeric: tabular-nums; color: var(--text-2); }
  .small { font-size: 12px; }
  .error-card { display: flex; gap: 8px; align-items: center; padding: 12px 16px; color: var(--red-text); margin-bottom: 14px; }
  @media (max-width: 1100px) { .grid4 { grid-template-columns: repeat(2, minmax(0, 1fr)); } }
  @media (max-width: 640px) {
    .trow { grid-template-columns: minmax(0, 1fr) minmax(0, 1fr); gap: 6px 16px; }
    .tname, .thead > span { grid-column: 1 / -1; }
    .thead > span { display: none; }
    .metric { grid-template-columns: minmax(30px, 1fr) auto; gap: 8px; }
    .sys { grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 10px 16px; }
  }
  @media (max-width: 560px) { .grid4 { grid-template-columns: 1fr; } }
</style>
