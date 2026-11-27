<script>
  // Replacing a data or parity disk, step by step. The agent builds the job
  // (GET /host/replace?plan=…) with the same code that runs it, so the plan
  // shown before the start is what runs. Each replacement stops before its
  // point of no return and waits for you to type the slot's name.
  import { onMount } from 'svelte';
  import { api } from '../lib/api.js';
  import { toast, confirm } from '../lib/state.svelte.js';
  import { bytes, ago, dateTime, duration } from '../lib/format.js';
  import { query } from '../lib/router.svelte.js';
  import Icon from '../lib/Icon.svelte';
  import Modal from '../components/Modal.svelte';

  let v = $state(null); // /host/replace: the data slots, spare disks and the job
  let arr = $state(null); // /host/array: the parity disks, and what each spare can replace
  let error = $state('');
  let busy = $state(false);
  // What's picked: a data disk (?disk=disk3) or a parity disk (?parity=parity).
  let pickData = $state(query('disk') || '');
  let pickParity = $state(query('parity') || '');
  let dev = $state('');
  let fixPerms = $state(true);
  let verify = $state(false);
  let typed = $state(''); // the new disk's serial, to start
  let typedCp = $state(''); // the slot's name, at the checkpoint
  let plan = $state(null); // the job as it would run: { op } or { error }
  let logOpen = $state(false);
  let logText = $state('');
  let showUnrec = $state(false);

  async function load() {
    try {
      const r = await api.get('/host/replace');
      // The parity disks only matter while there's no job.
      arr = r.op ? null : await api.get('/host/array').catch(() => null);
      v = r;
      error = '';
    } catch (e) {
      error = e.message;
    }
  }
  onMount(() => {
    let t;
    const tick = async () => {
      await load();
      // Quick while a job runs; slower otherwise (the view scans the disks).
      t = setTimeout(tick, v?.op && ['running'].includes(v.op.state) ? 3000 : 15000);
    };
    tick();
    return () => clearTimeout(t);
  });

  const op = $derived(v?.op);
  const running = $derived(v?.running?.action === 'disk-replace' ? v.running : null);
  const slot = $derived(pickData ? v?.slots.find((s) => s.pool === pickData) : null);
  const par = $derived(pickParity ? arr?.parity.find((p) => p.name === pickParity) : null);
  const method = $derived(slot?.method || (par ? (par.mounted ? 'replace-parity' : 'rebuild-parity') : ''));
  const target = $derived(slot ? slot.pool : par ? par.label : '');
  const candidates = $derived(slot ? v.candidates : par ? arr.candidates : []);
  const cand = $derived(candidates.find((c) => c.device === dev));
  // The step the job is on, and the checkpoint it waits at (when it does).
  const current = $derived(op ? op.steps.findIndex((s) => s.state !== 'done' && s.state !== 'skipped') : -1);
  const cp = $derived(op?.state === 'confirm' ? op.steps[current]?.checkpoint : null);

  const stateText = { ONLINE: 'Working', MISSING: 'Missing', IMPORTABLE: 'Not imported', FAULTED: 'Faulted', UNAVAIL: 'Unavailable', SUSPENDED: 'Suspended', DEGRADED: 'Degraded', REMOVED: 'Removed', OFFLINE: 'Offline' };
  const methodTitle = { rebuild: 'Rebuild from parity', copy: 'Copy to the new disk', 'add-data': 'New data disk', 'add-parity': 'New parity disk', 'replace-parity': 'Move parity to a new disk', 'rebuild-parity': 'Rebuild parity' };
  // Adding a disk (Storage → Disks) runs here too.
  const adding = (o) => o.method.startsWith('add-');
  const opTitle = (o) => `${adding(o) ? 'Adding' : 'Replacing'} ${o.pool}`;

  // Why a disk can't be the new one (beyond the agent's own checks).
  function unsuitable(c) {
    if (c.blocked) return c.blocked;
    if (par) return c.notSwap?.[par.name] || '';
    if (!slot) return '';
    if (slot.method === 'copy' && c.size < slot.size) return `Smaller than ${slot.pool} (${bytes(slot.size, 1)}). Copying needs a disk at least as big.`;
    if (slot.method === 'rebuild' && slot.used && c.size * 0.95 < slot.used) return `Too small for the ${bytes(slot.used, 1)} that was on ${slot.pool}.`;
    return '';
  }
  const biggerThanParity = (c) => slot && v?.paritySize && c.size > v.paritySize;
  // P parity levels rebuild while up to P disks are down at once. What else
  // is down now, and how many parity levels protect the array meanwhile.
  const levels = $derived(arr?.parity.length || 0);
  const otherParity = $derived((arr?.parity || []).filter((p) => p.name !== par?.name && p.mounted).length);
  const othersDown = $derived([
    ...(v?.slots || []).filter((s) => s.pool !== slot?.pool && !(s.state === 'ONLINE' && s.mounted)).map((s) => s.pool),
    ...(arr?.parity || []).filter((p) => p.name !== par?.name && !p.mounted).map((p) => p.label),
  ]);
  const listAnd = (a) => (a.length < 2 ? a.join('') : `${a.slice(0, -1).join(', ')} and ${a[a.length - 1]}`);

  // Rough times, at the speeds these disks manage. SnapRAID reads the data
  // disks side by side, so a pass over them takes as long as the fullest.
  const fullest = $derived(Math.max(0, ...(v?.slots || []).map((s) => s.used || 0)));
  function hours(n, rate) {
    if (!n) return '';
    const h = n / rate / 3600;
    return h < 1 ? 'under an hour' : h < 36 ? `about ${Math.round(h)} hours` : `about ${Math.round(h / 24)} days`;
  }
  const estimate = $derived(
    method === 'rebuild' ? hours(slot.used * 2, 150e6) : method === 'copy' ? hours(slot.used, 170e6) : method === 'replace-parity' ? hours(par.used, 180e6) : method === 'rebuild-parity' ? hours(fullest * (verify ? 2 : 1), 150e6) : '',
  );

  // The plan, again whenever what it depends on changes (not on every reload).
  const planKey = $derived(method && cand && !unsuitable(cand) ? JSON.stringify({ plan: method, device: cand.device, ...(slot ? { snap: slot.snap, fixPerms } : { parity: par.name, verify }) }) : '');
  let planSeq = 0;
  $effect(() => {
    const k = planKey;
    plan = null;
    if (!k) return;
    const seq = ++planSeq;
    const q = new URLSearchParams(Object.entries(JSON.parse(k)).map(([a, b]) => [a, String(b)]));
    api.get('/host/replace?' + q).then(
      (p) => seq === planSeq && (plan = p),
      (e) => seq === planSeq && (plan = { error: e.message }),
    );
  });

  function reset() {
    dev = '';
    typed = '';
  }
  function chooseData(s) {
    if (!s.method) return;
    pickData = s.pool;
    pickParity = '';
    reset();
    history.replaceState({}, '', '/storage/replace?disk=' + encodeURIComponent(s.pool));
  }
  function chooseParity(p) {
    if (arr?.parityBlocked) return;
    pickParity = p.name;
    pickData = '';
    reset();
    history.replaceState({}, '', '/storage/replace?parity=' + encodeURIComponent(p.name));
  }

  async function post(body, msg) {
    busy = true;
    try {
      v = await api.post('/host/replace', body);
      if (msg) toast(msg, 'success', 3000);
    } catch (e) {
      toast(e.message, 'error', 10000);
    }
    busy = false;
  }
  async function start() {
    busy = true;
    try {
      if (slot) {
        v = await api.post('/host/replace', { action: 'start', method, snap: slot.snap, device: cand.device, confirm: typed.trim(), fixPerms });
      } else {
        await api.post('/host/array', { action: method, device: cand.device, confirm: typed.trim(), parity: par.name, verify });
        await load();
      }
      toast(`Replacing ${target}`, 'success', 3000);
    } catch (e) {
      toast(e.message, 'error', 10000);
    }
    busy = false;
  }
  async function confirmStep() {
    await post({ action: 'confirm', confirm: typedCp.trim() });
    typedCp = '';
  }
  async function stop() {
    const copy = op.method === 'copy';
    const ok = await confirm({
      title: 'Stop for now?',
      message: copy ? 'This only stops watching: ZFS carries on copying in the background. Continue picks it up again.' : 'The current step stops cleanly and Continue carries on from where it stopped. The mover and parity jobs stay paused meanwhile.',
      confirmLabel: 'Stop',
    });
    if (!ok) return;
    try {
      await api.post('/host/actions', { action: 'job-stop' });
      await load();
    } catch (e) {
      toast(e.message, 'error', 8000);
    }
  }
  async function accept() {
    const ok = await confirm({
      title: 'Accept and finish?',
      message: 'The files that couldn\'t be rebuilt are given up: the next parity sync drops them, so parity can\'t bring them back afterwards. Only do this once you\'re sure no other disk can supply them.',
      confirmLabel: 'Accept', danger: true, typeToConfirm: 'ACCEPT',
    });
    if (ok) post({ action: 'accept', confirm: 'ACCEPT' });
  }
  async function cancel() {
    const ok = await confirm({
      title: `Cancel ${opTitle(op).toLowerCase()}?`,
      message: v.cancel?.text || 'Nothing more is done.',
      confirmLabel: 'Cancel it', danger: true,
    });
    if (ok) post({ action: 'cancel' });
  }
  async function showLog() {
    const j = v.lastJob;
    if (!j) return;
    logOpen = true;
    logText = 'Loading…';
    try {
      const r = await fetch(`/api/host/jobs/${j.id}/log`, { credentials: 'same-origin' });
      logText = r.ok ? await r.text() : 'No log.';
    } catch {
      logText = 'Couldn\'t load the log.';
    }
  }

  function etaText(sec) {
    if (sec < 60) return 'under a minute';
    const h = Math.floor(sec / 3600), m = Math.floor((sec % 3600) / 60);
    return h ? `${h}h ${String(m).padStart(2, '0')}m` : `${m} min`;
  }
  function finishAt(sec) {
    const t = new Date(Date.now() + sec * 1000);
    const same = t.toDateString() === new Date().toDateString();
    const time = t.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
    return same ? time : `${t.toLocaleDateString([], { weekday: 'short' })} ${time}`;
  }
  const stepIcon = { done: 'check', running: 'loader', attention: 'alert', failed: 'alert', skipped: 'minimize', pending: '' };
  const took = (s) => (s.started && s.finished ? duration((new Date(s.finished) - new Date(s.started)) / 1000) : '');
  const opBanner = {
    running: ['info', 'Working on it. You can leave this page; progress and the result also go to your notifications.'],
    confirm: ['warning', ''], paused: ['warning', ''], attention: ['error', ''], failed: ['error', ''], done: ['success', ''], cancelled: ['info', ''],
  };
</script>

<!-- The steps, before the start (live = false) and while it runs. The line
     above a checkpoint marks the point of no return. -->
{#snippet stepList(steps, live)}
  <ol class="steps">
    {#each steps as s, i (s.key)}
      {#if s.checkpoint}
        <li class="noreturn" class:passed={live && s.confirmed}>
          <Icon name={live && s.confirmed ? 'check' : 'alert'} size={14} />
          <span>
            {#if live && s.confirmed}
              <strong>Point of no return</strong>, confirmed by you {dateTime(s.confirmed)}.
            {:else}
              <strong>Point of no return.</strong> The job stops here and asks you first: up to here Cancel puts things back, after this step it can't.
            {/if}
          </span>
        </li>
      {/if}
      <li class="step {s.state}" class:waiting={live && op?.state === 'confirm' && i === current}>
        <span class="mark">{#if stepIcon[s.state]}<Icon name={stepIcon[s.state]} size={14} class={s.state === 'running' ? 'spin' : ''} />{:else}{i + 1}{/if}</span>
        <div class="grow">
          <div class="row"><strong>{s.title}</strong>{#if s.checkpoint}<span class="badge red">Can't be undone</span>{/if}<span class="spacer"></span>{#if live && took(s)}<span class="dim small">{took(s)}</span>{/if}</div>
          {#if live && s.state === 'running' && running}
            {#if running.progress != null}
              <div class="meter"><div style="width:{running.progress}%"></div></div>
              <div class="progline small">
                <strong>{running.progress.toFixed ? running.progress.toFixed(running.progress < 10 ? 1 : 0) : running.progress}%</strong>
                {#if running.doneBytes != null}<span>{running.totalBytes ? `${bytes(running.doneBytes)} of ${bytes(running.totalBytes)}` : `${bytes(running.doneBytes)} read`}</span>{/if}
                {#if running.speed}<span class="dim">{running.speed}</span>{/if}
                {#if running.etaSeconds != null}<span><strong>{etaText(running.etaSeconds)}</strong> to go</span><span class="dim">finishes around {finishAt(running.etaSeconds)}</span>{:else if running.eta}<span>{running.eta} left</span>{/if}
              </div>
            {:else if running.step}
              <div class="dim small">{running.step}</div>
            {/if}
          {:else if live && op?.state === 'confirm' && i === current}
            <div class="small amber-t">Waiting for you to confirm it, above.</div>
          {:else if s.detail}
            <div class="small detail">{s.detail}</div>
          {/if}
        </div>
      </li>
    {/each}
  </ol>
{/snippet}

<div class="page">
  <div class="page-header">
    <div>
      <a class="back" href="/storage"><Icon name="chevron-left" size={14} /> Storage</a>
      <h1>{op && adding(op) ? 'Array devices' : 'Replace a disk'}</h1>
      <p class="sub">{op && adding(op) ? 'Adding a disk to the array.' : 'A data or parity disk that failed, or one you\'re upgrading to a bigger one.'}</p>
    </div>
  </div>

  {#if error}
    <div class="note error"><Icon name="alert" size={16} /> {error}</div>
  {:else if !v}
    <div class="skeleton" style="height:420px"></div>
  {:else if op}
    <!-- ================= A job in progress (or just finished) ================= -->
    <section class="card">
      <div class="card-header">
        <h2>{op.state === 'done' ? `${op.pool} ${adding(op) ? 'added' : 'replaced'}` : op.state === 'cancelled' ? `${opTitle(op)}: cancelled` : opTitle(op)}</h2>
        <span class="badge">{methodTitle[op.method]}</span>
        <span class="spacer"></span>
        <span class="dim small">started {dateTime(op.started)}</span>
      </div>
      <div class="card-body stack-v">
        <div class="swap">
          {#if !adding(op)}
            <div class="disk old">
              <div class="dim small">Old</div>
              <strong>{op.oldModel || 'Unknown disk'}</strong>
              <div class="dim small mono">{op.oldSerial || '–'}{op.oldSize ? ` · ${bytes(op.oldSize, 1)}` : ''}</div>
            </div>
            <Icon name="chevron-right" size={18} />
          {/if}
          <div class="disk new">
            <div class="dim small">New</div>
            <strong>{op.newModel}</strong>
            <div class="dim small mono">{op.newSerial} · {bytes(op.newSize, 1)}</div>
          </div>
        </div>

        {#if cp}
          <div class="checkpoint">
            <div class="row wrap"><Icon name="alert" size={18} /><strong class="cp-title">{cp.title}</strong><span class="badge red">Point of no return</span></div>
            <p>{cp.text}</p>
            <label class="field">
              <span>Type <strong class="mono">{cp.type}</strong> to confirm</span>
              <input bind:value={typedCp} autocomplete="off" spellcheck="false" autocapitalize="off" class="mono" placeholder={cp.type} />
            </label>
            <div class="row wrap">
              <button class="primary" onclick={confirmStep} disabled={busy || typedCp.trim() !== cp.type}><Icon name="play" size={15} /> {cp.title}</button>
              <button class="ghost" onclick={cancel} disabled={busy || !v.cancel?.ok} title={v.cancel?.ok ? '' : v.cancel?.text}>Cancel instead</button>
            </div>
            {#if v.cancel?.ok}<div class="dim small">Cancel now: {v.cancel.text}</div>{/if}
            <div class="dim small">Nothing happens until you confirm; you can leave this page meanwhile. The mover and parity jobs stay paused until it's finished.</div>
          </div>
        {:else if op.message || opBanner[op.state]?.[1]}
          <div class="note {opBanner[op.state]?.[0] || 'info'}"><Icon name={op.state === 'done' ? 'check' : op.state === 'running' ? 'info' : 'alert'} size={16} /> <span>{op.message || opBanner[op.state][1]}</span></div>
        {/if}

        {@render stepList(op.steps, true)}

        {#if op.unrecoverable?.length}
          <div>
            <button class="sm ghost" onclick={() => (showUnrec = !showUnrec)}><Icon name={showUnrec ? 'chevron-down' : 'chevron-right'} size={13} /> {op.unrecoverable.length} file{op.unrecoverable.length === 1 ? '' : 's'} couldn't be rebuilt</button>
            {#if showUnrec}<pre class="log">{op.unrecoverable.join('\n')}</pre>{/if}
          </div>
        {/if}

        <div class="row wrap">
          {#if op.state === 'running'}
            <button onclick={stop} disabled={busy || !running}><Icon name="stop" size={15} /> Stop</button>
          {:else if op.state === 'paused' || op.state === 'failed'}
            <button class="primary" onclick={() => post({ action: 'continue' })} disabled={busy}><Icon name="play" size={15} /> Continue</button>
            <button class="ghost" onclick={cancel} disabled={busy || !v.cancel?.ok} title={v.cancel?.ok ? '' : v.cancel?.text}>Cancel</button>
          {:else if op.state === 'attention'}
            <button class="primary" onclick={() => post({ action: 'continue' })} disabled={busy}><Icon name="refresh" size={15} /> Try again</button>
            <button class="danger" onclick={accept} disabled={busy}>Accept and finish</button>
            <button class="ghost" onclick={cancel} disabled={busy || !v.cancel?.ok} title={v.cancel?.ok ? '' : v.cancel?.text}>Cancel</button>
          {:else if op.state === 'done' || op.state === 'cancelled'}
            <button class="primary" onclick={() => post({ action: 'dismiss' })} disabled={busy}><Icon name="check" size={15} /> Done</button>
          {/if}
          {#if v.lastJob}<button class="ghost" onclick={showLog}><Icon name="logs" size={15} /> Log</button>{/if}
          <span class="spacer"></span>
          {#if v.cancel && !v.cancel.ok && op.state !== 'running'}<span class="dim small">{v.cancel.text}</span>{/if}
          {#if op.method === 'copy' && op.state === 'done'}<span class="dim small">The old disk ({op.oldSerial}) is no longer used and can be removed.</span>{/if}
        </div>
      </div>
    </section>

    {#if op.createArgs?.length && (op.method === 'rebuild' || op.method === 'add-data')}
      <p class="dim small tail">The new pool is created with <code>zpool create {op.createArgs.join(' ')} -m {op.path} {op.pool} {op.newDevice}</code> (settings copied from {op.template}).</p>
    {/if}
    {#if op.backups?.length}
      <p class="dim small tail">The files as they were before this job: {#each op.backups as b, i}{i ? ', ' : ''}<code>{b}</code>{/each}.</p>
    {/if}
  {:else}
    <!-- ================= The wizard ================= -->
    {#if v.busy}<div class="note warning"><Icon name="info" size={16} /> Busy: {v.busy} is running. Starting waits for it to finish.</div>{/if}

    <section class="card">
      <div class="card-header"><span class="num">1</span><h2>Which disk?</h2></div>
      <div class="list">
        {#each v.slots as s (s.snap)}
          <button class="opt" class:sel={pickData === s.pool} disabled={!s.method} onclick={() => chooseData(s)}>
            <span class="dot {s.state === 'ONLINE' && s.mounted ? 'green' : s.state === 'ONLINE' ? 'gray' : 'red'}"></span>
            <div class="grow">
              <div class="row"><strong>{s.pool}</strong><span class="badge {s.state === 'ONLINE' ? '' : 'red'}">{stateText[s.state] || s.state}</span>{#if s.smartFailing}<span class="badge red">SMART failing</span>{/if}<span class="spacer"></span><span class="dim small">{s.used ? `${bytes(s.used, 1)} used` : ''}</span></div>
              <div class="dim small">{s.model || 'Unknown disk'}{s.serial ? ` · ${s.serial}` : ''}{s.size ? ` · ${bytes(s.size, 1)}` : ''}{s.remembered ? ' (as last seen)' : ''}</div>
              {#if !s.method}<div class="small why">{s.why}</div>{/if}
            </div>
          </button>
        {:else}
          <div class="card-body dim">No data disks in snapraid.conf.</div>
        {/each}
        {#each arr?.parity || [] as p (p.name)}
          <button class="opt" class:sel={pickParity === p.name} disabled={!!arr.parityBlocked} onclick={() => chooseParity(p)}>
            <span class="dot {p.mounted && !p.failing ? 'green' : 'red'}"></span>
            <div class="grow">
              <div class="row"><strong>{p.label}</strong><span class="badge {p.mounted ? '' : 'red'}">{p.mounted ? 'Working' : 'Not mounted'}</span>{#if p.failing}<span class="badge red">SMART failing</span>{/if}<span class="spacer"></span><span class="dim small">{p.used ? `${bytes(p.used, 1)} of parity` : ''}</span></div>
              <div class="dim small">{p.model || 'Unknown disk'}{p.serial ? ` · ${p.serial}` : ''}{p.size ? ` · ${bytes(p.size, 1)}` : ''} · {p.mount}</div>
              {#if arr.parityBlocked}<div class="small why">{arr.parityBlocked}</div>{/if}
            </div>
          </button>
        {/each}
      </div>
    </section>

    {#if method}
      <section class="card">
        <div class="card-header"><span class="num">2</span><h2>{methodTitle[method]}</h2></div>
        <div class="card-body stack-v">
          {#if slot}<p class="lead">{slot.why}</p>{/if}
          <ul class="checks">
            {#if method === 'rebuild'}
              <li><Icon name="check" size={14} /> Parity was last synced {v.lastSync ? ago(v.lastSync) : 'never'}{v.lastSync ? ` (${dateTime(v.lastSync)})` : ''}. Files put on {slot.pool} after that can't be rebuilt.</li>
              {#if !othersDown.length}<li><Icon name="check" size={14} /> Every other disk is working, and {levels === 1 ? 'parity is' : `all ${levels} parity disks are`} mounted.</li>{/if}
              <li><Icon name="alert" size={14} /> Before anything touches the old {slot.pool}, the job stops and asks you: from then on there's no going back to the old disk.</li>
              <li><Icon name="info" size={14} /> Best to pause apps that write to the shares (download clients) until it's done.</li>
            {:else if method === 'copy'}
              <li><Icon name="check" size={14} /> {slot.pool} stays in use while it copies: shares and containers carry on.</li>
              <li><Icon name="alert" size={14} /> When the copy is done, both disks hold {slot.pool}. The job stops and asks you before the old disk is released; until then Cancel drops the new one instead.</li>
              <li><Icon name="info" size={14} /> Connect the new disk alongside the old one (a free SATA port), then press Refresh below.</li>
            {:else if method === 'replace-parity'}
              <li><Icon name="check" size={14} /> {par.label} is copied onto the new disk while the old one keeps protecting the array.</li>
              <li><Icon name="alert" size={14} /> Then the job stops and asks you before the new disk takes {par.label}'s place; until then Cancel leaves it on the old disk.</li>
              <li><Icon name="info" size={14} /> Connect the new disk alongside the old one, then press Refresh below. It must be at least as big as the fullest data disk.</li>
            {:else}
              <li><Icon name="alert" size={14} /> {par.label} isn't working, so its parity can't be copied: it's rebuilt from the data disks onto the new one. Until that finishes, {otherParity === 1 ? 'the other parity level keeps protecting the array' : otherParity ? `the other ${otherParity} parity levels keep protecting the array` : 'the array has no parity, so a data disk failing meanwhile would lose its files'}.</li>
              <li><Icon name="alert" size={14} /> Before the new disk takes {par.label}'s place, the job stops and asks you: from then on only finishing brings parity back.</li>
              <li><Icon name="info" size={14} /> Every data disk must be working. Connect the new disk in place of the old one, then press Refresh below.</li>
            {/if}
            {#if par && othersDown.length}
              <li><Icon name="info" size={14} /> {listAnd(othersDown)} {othersDown.length === 1 ? 'is' : 'are'} down too. That doesn't stop this, but parity isn't updated at the end until {othersDown.length === 1 ? 'it\'s' : 'they\'re'} back: replace {othersDown.length === 1 ? 'it' : 'them'} next.</li>
            {/if}
            <li><Icon name="clock" size={14} /> Takes {estimate || 'a while'}. The mover and parity jobs are paused until it's done.</li>
          </ul>
        </div>
      </section>

      <section class="card">
        <div class="card-header"><span class="num">3</span><h2>The new disk</h2><span class="spacer"></span><button class="sm ghost" onclick={load}><Icon name="refresh" size={13} /> Refresh</button></div>
        <div class="list">
          {#each candidates as c (c.name)}
            {@const why = unsuitable(c)}
            <button class="opt" class:sel={dev === c.device} disabled={!!why} onclick={() => { dev = c.device; typed = ''; }}>
              <Icon name="disk" size={18} />
              <div class="grow">
                <div class="row"><strong>{c.model}</strong><span class="dim small mono">{c.serial}</span><span class="spacer"></span><strong>{bytes(c.size, 1)}</strong></div>
                <div class="dim small">/dev/{c.name} · {c.transport?.toUpperCase()} · {c.contents}</div>
                {#if why}<div class="small why">{why}</div>{:else}
                  {#if c.warn}<div class="small amber-t">{c.warn}</div>{/if}
                  {#if biggerThanParity(c)}<div class="small amber-t">Bigger than the parity disk ({bytes(v.paritySize, 1)}). That's fine while {slot.pool} holds less than that; to use all of it, upgrade parity first.</div>{/if}
                {/if}
              </div>
            </button>
          {:else}
            <div class="card-body dim small">No spare disk found. Connect the new disk{method === 'rebuild' || method === 'rebuild-parity' ? ' in place of the old one' : ''} and press Refresh. Shut the server down first unless the bay is hot-swap. USB disks aren't offered.</div>
          {/each}
        </div>
      </section>

      {#if cand && !unsuitable(cand)}
        <section class="card">
          <div class="card-header"><span class="num">4</span><h2>The plan</h2></div>
          <div class="card-body stack-v">
            <div class="swap">
              <div class="disk old"><div class="dim small">{target} now</div><strong>{(slot || par).model || 'Unknown disk'}</strong><div class="dim small mono">{(slot || par).serial || '–'}</div></div>
              <Icon name="chevron-right" size={18} />
              <div class="disk new"><div class="dim small">{target} after</div><strong>{cand.model}</strong><div class="dim small mono">{cand.serial} · {bytes(cand.size, 1)}</div></div>
            </div>
            {#if method === 'rebuild'}
              <label class="check"><input type="checkbox" bind:checked={fixPerms} /> Reset owners and permissions afterwards ({v.owner || 'nobody:users'}, like Unraid's New Permissions; SnapRAID doesn't keep them)</label>
            {:else if method === 'rebuild-parity'}
              <label class="check"><input type="checkbox" bind:checked={verify} /> Check the rebuilt parity afterwards (reads every disk again; SnapRAID calls it optional)</label>
            {/if}
            {#if !plan}
              <div class="skeleton" style="height:180px"></div>
            {:else if plan.error}
              <div class="note error"><Icon name="alert" size={16} /> <span>It can't start: {plan.error}</span></div>
            {:else}
              {@render stepList(plan.op.steps, false)}
              {#if cand.contents && cand.contents !== 'Empty'}
                <div class="note error"><Icon name="alert" size={16} /> <span>Erasing {cand.model} ({cand.serial}) destroys what's on it now: <strong>{cand.contents}</strong>.{cand.warn ? ` ${cand.warn}` : ''}</span></div>
              {/if}
              <label class="field">
                <span>Type the new disk's serial number, <strong class="mono">{cand.serial}</strong>, to confirm it may be erased: everything on it is lost. Nothing on the array changes until the point of no return, which you confirm separately.</span>
                <input bind:value={typed} autocomplete="off" spellcheck="false" autocapitalize="off" class="mono" placeholder={cand.serial} />
              </label>
              <div class="row wrap">
                <button class="primary" onclick={start} disabled={busy || typed.trim() !== cand.serial}><Icon name="play" size={15} /> Start</button>
                <span class="dim small">You can leave the page; it carries on (and picks up again after a restart).</span>
              </div>
            {/if}
          </div>
        </section>
      {/if}
    {/if}

    <p class="dim small tail">
      To add a disk rather than replace one, use <a href="/storage">Disks</a> on the Storage page.
      Parity must be at least as big as the fullest data disk{v.paritySize ? ` (yours is ${bytes(v.paritySize, 1)})` : ''}.
    </p>
  {/if}
</div>

{#if logOpen}
  <Modal title="Replacement log" width={860} onclose={() => (logOpen = false)}>
    <pre class="log big">{logText}</pre>
  </Modal>
{/if}

<style>
  .row { display: flex; gap: 8px; align-items: center; }
  .wrap { flex-wrap: wrap; }
  .spacer { flex: 1; }
  .grow { flex: 1; min-width: 0; }
  .small { font-size: 12.5px; }
  .mono { font-family: var(--mono, ui-monospace, monospace); }
  .back { display: inline-flex; align-items: center; gap: 3px; font-size: 13px; color: var(--text-3); margin-bottom: 4px; }
  .note { display: flex; gap: 10px; align-items: flex-start; padding: 11px 14px; border-radius: 10px; font-size: 13.5px; }
  .note.warning { background: var(--amber-soft); color: var(--amber-text); }
  .note.error { background: var(--red-soft); color: var(--red-text); }
  .note.success { background: var(--green-soft); color: var(--green-text); }
  .note.info { background: var(--surface-2); color: var(--text-2); }
  .note :global(svg) { flex: none; margin-top: 1px; }
  section.card { margin-bottom: 16px; }
  .num { display: inline-grid; place-items: center; width: 22px; height: 22px; border-radius: 50%; background: var(--accent); color: var(--on-accent, #fff); font-size: 12px; font-weight: 600; flex: none; }
  .list { display: grid; grid-template-columns: minmax(0, 1fr); }
  .opt .row { flex-wrap: wrap; row-gap: 2px; }
  .opt .dim { overflow-wrap: anywhere; }
  .swap .disk { min-width: 0; }
  @media (max-width: 560px) { .swap > :global(svg) { display: none; } .disk { max-width: none; flex-basis: 100%; } .opt { padding: 12px 14px; } }
  .opt { white-space: normal; display: flex; gap: 12px; align-items: flex-start; text-align: left; height: auto; padding: 12px 18px; border: 0; border-bottom: 1px solid var(--border); border-radius: 0; background: none; width: 100%; }
  .opt:last-child { border-bottom: 0; }
  .opt:not(:disabled):hover { background: var(--surface-2); }
  .opt.sel { background: color-mix(in srgb, var(--accent) 12%, transparent); box-shadow: inset 3px 0 0 var(--accent); }
  .opt:disabled { cursor: default; opacity: 1; }
  .opt:disabled strong, .opt:disabled .dim { opacity: 0.7; }
  .opt > :global(svg) { flex: none; margin-top: 2px; color: var(--text-3); }
  .opt .dot { margin-top: 6px; }
  .why { color: var(--amber-text); margin-top: 4px; line-height: 1.45; }
  .amber-t { color: var(--amber-text); margin-top: 3px; }
  .lead { margin: 0; font-size: 13.5px; line-height: 1.5; }
  .checks { list-style: none; margin: 0; padding: 0; display: grid; gap: 7px; font-size: 13px; }
  .checks li { display: flex; gap: 8px; align-items: flex-start; line-height: 1.45; }
  .checks :global(svg) { flex: none; margin-top: 2px; color: var(--text-3); }
  .swap { display: flex; gap: 14px; align-items: center; flex-wrap: wrap; }
  .swap > :global(svg) { color: var(--text-3); }
  .disk { padding: 10px 14px; border: 1px solid var(--border); border-radius: 10px; min-width: 200px; flex: 1; max-width: 340px; }
  .disk.old { background: var(--surface-2); }
  .disk.new { border-color: color-mix(in srgb, var(--accent) 50%, var(--border)); }
  .check { display: flex; gap: 8px; align-items: center; font-size: 13px; }
  .field { display: grid; gap: 6px; font-size: 13px; line-height: 1.45; }
  .field input { max-width: 340px; }
  .steps { list-style: none; margin: 0; padding: 0; display: grid; gap: 2px; }
  .step { display: flex; gap: 12px; align-items: flex-start; padding: 9px 0; border-bottom: 1px solid var(--border); }
  .step:last-child { border-bottom: 0; }
  .step .row { flex-wrap: wrap; row-gap: 2px; }
  .mark { width: 24px; height: 24px; border-radius: 50%; display: grid; place-items: center; flex: none; font-size: 12px; font-weight: 600; background: var(--surface-2); color: var(--text-3); }
  .step.done .mark { background: var(--green-soft); color: var(--green-text); }
  .step.running .mark { background: color-mix(in srgb, var(--accent) 18%, transparent); color: var(--accent); }
  .step.attention .mark, .step.failed .mark { background: var(--red-soft); color: var(--red-text); }
  .step.waiting .mark { background: var(--amber-soft); color: var(--amber-text); }
  .step.skipped { opacity: 0.6; }
  .step.pending strong { color: var(--text-2); font-weight: 500; }
  .step .meter { margin-top: 7px; height: 8px; }
  .detail { color: var(--text-2); margin-top: 2px; line-height: 1.45; overflow-wrap: anywhere; }
  .step.attention .detail, .step.failed .detail { color: var(--red-text); }
  /* The point of no return: a line across the steps, above the one you confirm. */
  .noreturn { display: flex; gap: 8px; align-items: flex-start; margin: 6px 0 2px; padding: 8px 12px; border-radius: 8px; border: 1px dashed color-mix(in srgb, var(--red) 55%, var(--border)); background: var(--red-soft); color: var(--red-text); font-size: 12.5px; line-height: 1.45; }
  .noreturn :global(svg) { flex: none; margin-top: 1px; }
  .noreturn.passed { border-style: solid; border-color: var(--border); background: var(--surface-2); color: var(--text-2); }
  .checkpoint { display: grid; gap: 10px; padding: 14px 16px; border-radius: 10px; border: 1px solid color-mix(in srgb, var(--amber) 55%, var(--border)); background: var(--amber-soft); }
  .checkpoint > .row :global(svg) { color: var(--amber-text); flex: none; }
  .checkpoint p { margin: 0; font-size: 13.5px; line-height: 1.55; }
  .checkpoint .field input { background: var(--surface); }
  .cp-title { font-size: 14.5px; }
  .progline { display: flex; flex-wrap: wrap; gap: 4px 14px; align-items: baseline; margin-top: 6px; }
  .log { margin: 8px 0 0; max-height: 260px; overflow: auto; font-size: 12px; background: var(--surface-2); padding: 10px 12px; border-radius: 8px; white-space: pre-wrap; overflow-wrap: anywhere; }
  .log.big { max-height: 62vh; margin: 0; }
  button.danger { color: var(--red-text); }
  .tail { margin-top: 6px; line-height: 1.6; }
  .tail code { overflow-wrap: anywhere; }
</style>
