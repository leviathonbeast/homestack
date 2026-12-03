<script>
  // Power: rebooting or shutting the server down cleanly, and the UPS: what
  // NUT reports, the last day of readings and the UPS's events, its tests
  // and beeper, Homestack's shutdown settings, and the UPS's own settings
  // this model lets NUT change. The agent only offers safe ones (never a
  // shutdown or load command), and every change asks first, saying what
  // it does.
  import { onMount } from 'svelte';
  import { api } from '../lib/api.js';
  import { toast, confirm } from '../lib/state.svelte.js';
  import { ago, dateTime } from '../lib/format.js';
  import Icon from '../lib/Icon.svelte';
  import HistoryChart from '../components/HistoryChart.svelte';

  let v = $state(null);
  let error = $state('');
  let busy = $state(false);
  let edits = $state({}); // setting name → value being typed
  let sd = $state(null); // the shutdown settings being edited (minutes and %)
  let showAll = $state(false);
  let allEvents = $state(false);

  async function load() {
    try {
      v = await api.get('/host/ups');
      error = '';
      if (!sd && v.shutdown) sd = fromShutdown(v.shutdown);
    } catch (e) {
      error = e.message;
    }
  }
  onMount(() => {
    let t;
    const tick = async () => {
      await Promise.all([load(), loadHost()]);
      t = setTimeout(tick, v?.applying ? 3000 : 10000);
    };
    tick();
    return () => clearTimeout(t);
  });

  // Rebooting or shutting down: not while a storage job runs (the agent
  // refuses then too), and only after typing the word.
  let host = $state(null);
  async function loadHost() {
    host = await api.get('/host/status').catch(() => host);
  }
  const hostBusy = $derived(!!host?.running || !!host?.array?.busy);
  async function power(action) {
    const word = action === 'reboot' ? 'REBOOT' : 'SHUTDOWN';
    const ok = await confirm({
      title: action === 'reboot' ? 'Reboot the server?' : 'Shut the server down?',
      message: `Containers, VMs and Samba are stopped cleanly first.${action === 'shutdown' ? " You'll need the power button or IPMI to turn it back on." : ' Homestack will be back in a few minutes.'}`,
      confirmLabel: action === 'reboot' ? 'Reboot' : 'Shut down', danger: true, typeToConfirm: word,
    });
    if (!ok) return;
    busy = true;
    try {
      await api.post('/host/actions', { action, confirm: word });
      toast(action === 'reboot' ? 'Rebooting. Homestack will be back in a few minutes.' : 'Shutting down.', 'info', 10000);
    } catch (e) {
      toast(e.message, 'error', 9000);
    }
    busy = false;
  }

  const u = $derived(v?.ups);
  // Lists from the agent, empty when it sends none.
  const events = $derived(v?.events ?? []);
  const settings = $derived(v?.settings ?? []);
  const allVars = $derived(v?.vars ?? []);
  const vars = $derived(Object.fromEntries((v?.vars || []).map((x) => [x.name, x.value])));
  const num = (k) => (vars[k] != null && vars[k] !== '' && !isNaN(+vars[k]) ? +vars[k] : null);
  // Mains frequency in Hz. Some UPSes (CyberPower's) report tenths: 497 is 49.7 Hz.
  const hz = $derived.by(() => {
    const f = num('input.frequency');
    return f == null ? null : f > 100 ? f / 10 : f;
  });
  // The battery's date, when the UPS reports one: CyberPower puts its own name in battery.mfr.date.
  const batteryDate = $derived([vars['battery.date'], vars['battery.mfr.date']].find((d) => d && /\d/.test(d)) || '');
  // When it was put in: as set here (kept in /etc/default/homestack-ups), or as the UPS reports it.
  const installed = $derived(v?.batteryDate || batteryDate);
  const pad = (n) => String(n).padStart(2, '0');
  const now = new Date();
  const today = `${now.getFullYear()}-${pad(now.getMonth() + 1)}-${pad(now.getDate())}`;
  let dateEdit = $state(null); // the date being picked, while setting it
  const asDate = (d) => new Date(/^\d{4}-\d{2}-\d{2}$/.test(d) ? `${d}T00:00` : d);
  const months = $derived.by(() => {
    const t = asDate(installed);
    if (!installed || isNaN(t)) return null;
    return (now.getFullYear() - t.getFullYear()) * 12 + now.getMonth() - t.getMonth() - (now.getDate() < t.getDate() ? 1 : 0);
  });
  function ageText(m) {
    if (m < 1) return 'this month';
    const y = Math.floor(m / 12), r = m % 12;
    return [y ? `${y} year${y === 1 ? '' : 's'}` : '', r ? `${r} month${r === 1 ? '' : 's'}` : ''].filter(Boolean).join(', ') + ' ago';
  }
  const longDate = (d) => (isNaN(asDate(d)) ? d : asDate(d).toLocaleDateString([], { day: 'numeric', month: 'long', year: 'numeric' }));

  // ups.status flags, in words.
  const flagText = { OL: 'On mains', OB: 'On battery', LB: 'Battery low', HB: 'Battery high', RB: 'Replace the battery', CHRG: 'Charging', DISCHRG: 'Discharging', BYPASS: 'On bypass', CAL: 'Calibrating', OFF: 'Output off', OVER: 'Overloaded', TRIM: 'Lowering the voltage', BOOST: 'Raising the voltage', FSD: 'Shutting down' };
  const flags = $derived((u?.flags || []).filter((f) => f !== 'OL' && f !== 'OB'));

  // Settings, in plain words; NUT's own description shows beneath.
  const settingText = {
    'input.transfer.high': ['Switch to battery above (V)', 'When the mains voltage rises above this, the UPS runs on battery to protect what\'s plugged in.'],
    'input.transfer.low': ['Switch to battery below (V)', 'When the mains voltage drops below this, the UPS runs on battery.'],
    'input.transfer.boost.low': ['Raise the voltage below (V)', 'Below this the UPS boosts a low mains voltage instead of using the battery.'],
    'input.transfer.boost.high': ['Stop raising the voltage above (V)', ''],
    'input.transfer.trim.low': ['Stop lowering the voltage below (V)', ''],
    'input.transfer.trim.high': ['Lower the voltage above (V)', 'Above this the UPS trims a high mains voltage instead of using the battery.'],
    'input.sensitivity': ['Sensitivity to mains problems', 'Higher switches to battery sooner on a poor supply; lower switches less often.'],
    'battery.charge.warning': ['Battery warning level (%)', 'The UPS warns when the battery falls below this. (When the server shuts down is set above, in Shutdown.)'],
    'ups.delay.shutdown': ['Delay before switching off (s)', 'After the server has shut down, the UPS waits this long before cutting power to its outlets, so the server finishes powering off.'],
    'ups.delay.start': ['Delay before switching back on (s)', 'When power returns, the UPS waits this long before powering its outlets again.'],
    'ups.test.interval': ['Automatic self-test every (s)', 'How often the UPS tests its battery by itself.'],
    'battery.date': ['Battery installed', 'For your records: when the battery went in.'],
    'battery.mfr.date': ['Battery made', ''],
    'ups.id': ['UPS name', ''],
  };
  // Commands: what each does, and what to know before running it.
  const commandText = {
    'test.battery.start.quick': ['Quick battery test', 'The UPS runs on its battery for a few seconds to check it, then goes back to mains. The server keeps running.'],
    'test.battery.start.deep': ['Deep battery test', 'The UPS runs on its battery until it\'s nearly flat, to find its real runtime. The server keeps running on it, so a power cut during the test, or while the battery recharges afterwards, would find it low and Homestack would shut the server down early. Best when you\'re around.'],
    'test.battery.stop': ['Stop the battery test', 'Ends a battery test that\'s running; the UPS goes back to mains.'],
    'test.panel.start': ['Front panel test', 'Lights up the display and sounds the beeper briefly.'],
    'test.panel.stop': ['Stop the front panel test', ''],
    'beeper.enable': ['Beeper on', 'The UPS beeps for alarms, like a power cut.'],
    'beeper.disable': ['Beeper off', 'The UPS stays silent, even in a power cut. Homestack still notifies you.'],
    'beeper.mute': ['Mute the alarm', 'Silences the current alarm only; the next one beeps again.'],
    'beeper.toggle': ['Switch the beeper on or off', ''],
  };
  const tests = $derived((v?.commands || []).filter((c) => c.name.startsWith('test.')));
  const beeper = $derived((v?.commands || []).filter((c) => c.name.startsWith('beeper.')));

  // The last day, one reading a minute, per chart.
  const series = (k) => (v?.history || []).filter((p) => p[k] != null).map((p) => ({ t: p.t, v: p[k] }));

  function fromShutdown(s) {
    return { after: Math.round(s.after / 60), lowCharge: s.lowCharge, lowRuntime: Math.round(s.lowRuntime / 60) };
  }
  const sdDirty = $derived(sd && v?.shutdown && JSON.stringify(sd) !== JSON.stringify(fromShutdown(v.shutdown)));

  async function post(body, msg) {
    busy = true;
    try {
      v = await api.post('/host/ups', body);
      if (msg) toast(msg, 'success', 4000);
      return true;
    } catch (e) {
      toast(e.message, 'error', 10000);
      return false;
    } finally {
      busy = false;
    }
  }

  // The battery's date isn't a change to the UPS or the server: no question first.
  async function saveDate(value) {
    if (await post({ action: 'battery-date', value }, value ? `Battery date saved: ${longDate(value)}.` : 'Battery date cleared.')) dateEdit = null;
  }

  async function run(c) {
    const [title, text] = commandText[c.name] || [c.name, c.desc];
    const deep = c.name === 'test.battery.start.deep';
    const ok = await confirm({ title: `${title}?`, message: text || c.desc, confirmLabel: title, danger: deep, typeToConfirm: deep ? 'DEEP TEST' : '' });
    if (ok) post({ action: 'command', name: c.name }, `${title}: sent to the UPS.`);
  }

  async function save(s) {
    const value = String(edits[s.name] ?? s.value).trim();
    if (value === s.value) return;
    const [title, text] = settingText[s.name] || [s.name, ''];
    const ok = await confirm({
      title: `Change “${title}”?`,
      message: `From ${s.value} to ${value}. The UPS keeps this itself, so it stays after a restart (of the server or the UPS). ${text}`,
      confirmLabel: 'Change it',
    });
    if (ok && (await post({ action: 'set', name: s.name, value }, `${title}: now ${value}.`))) delete edits[s.name];
  }

  async function applyShutdown() {
    const ok = await confirm({
      title: 'Change the shutdown settings?',
      message: `In a power cut, the server will shut down after ${sd.after} min on battery, or straight away once the battery is down to ${sd.lowCharge}% or about ${sd.lowRuntime} min of runtime. NUT restarts to take this, for a few seconds; if it doesn't come back with the new settings, everything is put back as it was.`,
      confirmLabel: 'Apply',
    });
    if (ok && (await post({ action: 'shutdown', after: sd.after * 60, lowCharge: sd.lowCharge, lowRuntime: sd.lowRuntime * 60 }))) toast('Applying: NUT is restarting.', 'success', 4000);
  }

  const levelIcon = { success: 'check', info: 'info', warning: 'alert', error: 'alert' };
</script>

<div class="page">
  <div class="page-header">
    <div>
      <h1>Power</h1>
      <p class="sub">{host ? `${host.host} · ` : ''}{u ? `UPS: ${u.model || u.name}, read through NUT every few seconds` : 'Restart or shut down the server, and its UPS.'}{hostBusy ? ` · busy: ${host.running?.title || host.array.busy}` : ''}</p>
    </div>
    <div class="row">
      <button onclick={() => power('reboot')} disabled={busy || hostBusy} title={hostBusy ? 'Wait for the storage job to finish' : ''}><Icon name="restart" size={15} /> Reboot</button>
      <button class="danger" onclick={() => power('shutdown')} disabled={busy || hostBusy} title={hostBusy ? 'Wait for the storage job to finish' : ''}><Icon name="power" size={15} /> Shut down</button>
    </div>
  </div>

  {#if error}
    <div class="note error"><Icon name="alert" size={16} /> <span>{error}</span></div>
  {:else if !v}
    <div class="skeleton" style="height:420px"></div>
  {:else if !u}
    <section class="card"><div class="card-body stack-v">
      <p>No UPS is set up. <code>deploy/debian/ups/install.sh</code> sets up NUT for one: a clean shutdown in a power cut, alerts, and its readings here.</p>
    </div></section>
  {:else}
    {#if u.error}<div class="note error"><Icon name="alert" size={16} /> <span>{u.error} A power cut wouldn't shut the server down cleanly until NUT can read the UPS again.</span></div>
    {:else if u.lowBattery}<div class="note error"><Icon name="alert" size={16} /> <span>The battery is low: the server is shutting down.</span></div>
    {:else if u.onBattery}<div class="note error"><Icon name="power" size={16} /> <span>Power cut: running on battery.{#if v.shutdown} The server shuts down after {Math.round(v.shutdown.after / 60)} min on battery, or sooner if the battery runs low.{/if}</span></div>{/if}
    {#if v.applying}<div class="note info"><Icon name="loader" size={16} class="spin" /> <span>Applying the shutdown settings: NUT is restarting.</span></div>{/if}

    <section class="summary">
      <div class="card tile">
        <div class="label"><Icon name="power" size={15} /> Power</div>
        <div class="value small-v {u.error ? 'amber-t' : u.onBattery ? 'red-t' : 'green-t'}">{u.error ? 'No contact' : u.onBattery ? 'On battery' : 'On mains'}</div>
        <div class="foot">{flags.map((f) => flagText[f] || f).join(' · ') || (u.error ? '' : 'Nothing to report')}</div>
      </div>
      <div class="card tile">
        <div class="label"><Icon name="battery" size={15} /> Battery</div>
        <div class="value">{u.charge != null ? `${Math.round(u.charge)}%` : '–'}</div>
        {#if u.charge != null}<div class="meter {u.charge < 40 ? 'red' : u.charge < 70 ? 'amber' : ''}"><div style="width:{u.charge}%"></div></div>{/if}
        <div class="foot">{u.runtime != null ? `About ${Math.round(u.runtime / 60)} min of runtime` : ''}{num('battery.voltage') != null ? ` · ${num('battery.voltage')} V` : ''}</div>
      </div>
      <div class="card tile">
        <div class="label"><Icon name="activity" size={15} /> Load</div>
        <div class="value">{u.load != null ? `${Math.round(u.load)}%` : '–'}{#if u.power != null} <small>{Math.round(u.power)} W</small>{/if}</div>
        <div class="foot">{u.nominalPower ? `of ${Math.round(u.nominalPower)} W` : ''}</div>
      </div>
      <div class="card tile">
        <div class="label"><Icon name="plug" size={15} /> Mains</div>
        <div class="value">{u.inputVoltage != null ? `${Math.round(u.inputVoltage)} V` : '–'}</div>
        <div class="foot">{num('input.voltage.nominal') ? `${num('input.voltage.nominal')} V nominal` : ''}{num('output.voltage') != null ? ` · output ${num('output.voltage')} V` : ''}{hz != null ? ` · ${hz} Hz` : ''}</div>
      </div>
    </section>

    <section class="card">
      <div class="card-header"><h2>The last 24 hours</h2><span class="dim small hide-sm">A reading a minute. Hover, or focus a chart and use the arrow keys, for each one.</span></div>
      <div class="card-body charts">
        <div><div class="ctitle">Load</div><HistoryChart points={series('l')} unit="%" min={0} max={100} label="Load" /></div>
        <div><div class="ctitle">Battery</div><HistoryChart points={series('c')} unit="%" min={0} max={100} label="Battery charge" refs={v.shutdown ? [{ v: v.shutdown.lowCharge, label: `shuts down at ${v.shutdown.lowCharge}%` }] : []} /></div>
        <div><div class="ctitle">Mains voltage</div><HistoryChart points={series('v')} unit=" V" label="Mains voltage" refs={[num('input.transfer.high') != null ? { v: num('input.transfer.high'), label: `battery above ${num('input.transfer.high')} V` } : null, num('input.transfer.low') != null ? { v: num('input.transfer.low'), label: `battery below ${num('input.transfer.low')} V` } : null].filter(Boolean)} /></div>
      </div>
    </section>

    <div class="two">
      <section class="card">
        <div class="card-header"><h2>Battery and tests</h2></div>
        <div class="card-body stack-v">
          <dl class="kv">
            {#if vars['battery.type']}<dt>Battery</dt><dd>{vars['battery.type']}{vars['battery.voltage.nominal'] ? `, ${vars['battery.voltage.nominal']} V` : ''}</dd>{/if}
            <dt>Battery installed</dt>
            <dd>
              {#if dateEdit != null}
                <span class="row">
                  <input type="date" bind:value={dateEdit} max={today} aria-label="When the battery was put in" />
                  <button class="sm primary" onclick={() => saveDate(dateEdit)} disabled={busy || !dateEdit}>Save</button>
                  {#if v.batteryDate}<button class="sm ghost" onclick={() => saveDate('')} disabled={busy}>Clear</button>{/if}
                  <button class="sm ghost" onclick={() => (dateEdit = null)}>Cancel</button>
                </span>
              {:else}
                <span class="row">
                  <span>{installed ? `${longDate(installed)}${months != null ? ` · ${ageText(months)}` : ''}` : 'Not set'}{#if installed && !v.batteryDate}<span class="dim small"> (as the UPS reports it)</span>{/if}</span>
                  <button class="sm ghost" onclick={() => (dateEdit = v.batteryDate || today)} disabled={busy}>{v.batteryDate ? 'Change' : 'Set'}</button>
                </span>
              {/if}
            </dd>
            <dt>Last self-test</dt><dd>{u.testResult || vars['ups.test.result'] || 'Not reported'}</dd>
            {#if vars['ups.beeper.status']}<dt>Beeper</dt><dd>{vars['ups.beeper.status']}</dd>{/if}
          </dl>
          {#if months != null && months >= 36}
            <div class="note {months >= 60 ? 'warning' : 'info'}"><Icon name="battery" size={16} /> <span>The battery is {Math.floor(months / 12)} years old. Sealed lead-acid UPS batteries usually last 3 to 5 years{months >= 60 ? ', so this one is due for replacing' : ''}: a deep battery test now and then shows how much runtime it still gives.</span></div>
          {/if}
          {#if !v.canChange}
            <div class="note info"><Icon name="info" size={16} /> <span>{v.why}</span></div>
          {:else if tests.length || beeper.length}
            <div class="cmds">
              {#each [...tests, ...beeper] as c (c.name)}
                {@const t = commandText[c.name] || [c.name, c.desc]}
                <button class="sm" class:danger={c.name === 'test.battery.start.deep'} onclick={() => run(c)} disabled={busy || !!u.error || (u.onBattery && c.name.startsWith('test.battery.start'))} title={t[1] || c.desc}>{t[0]}</button>
              {/each}
            </div>
            {#if u.onBattery}<div class="dim small">Battery tests wait until power is back.</div>{/if}
          {:else}
            <div class="dim small">This UPS offers no tests or beeper commands through NUT.</div>
          {/if}
        </div>
      </section>

      <section class="card">
        <div class="card-header"><h2>Events</h2><span class="spacer"></span>{#if events.length > 8}<button class="sm ghost" onclick={() => (allEvents = !allEvents)}>{allEvents ? 'Fewer' : `All ${events.length}`}</button>{/if}</div>
        <div class="card-body">
          {#if !events.length}
            <div class="dim small">Nothing yet. Power cuts, low battery, self-tests, lost contact and changes made here are listed.</div>
          {:else}
            <ul class="events">
              {#each allEvents ? events : events.slice(0, 8) as e, i (i)}
                <li class={e.level}><Icon name={levelIcon[e.level] || 'info'} size={14} /><span class="grow">{e.text}</span><span class="dim small nowrap" title={dateTime(e.time)}>{ago(e.time)}</span></li>
              {/each}
            </ul>
          {/if}
        </div>
      </section>
    </div>

    {#if v.shutdown && sd}
      <section class="card">
        <div class="card-header"><h2>Shutdown</h2><span class="dim small hide-sm">What the server does in a power cut</span></div>
        <div class="card-body stack-v">
          <div class="fields">
            <label class="field"><span>Shut down after this long on battery</span><span class="unit"><input type="number" min="1" max="60" bind:value={sd.after} disabled={!!v.shutdown.why || v.applying} /> min</span><span class="hint">Unless power comes back first. Short cuts don't stop anything.</span></label>
            <label class="field"><span>…or straight away at this battery level</span><span class="unit"><input type="number" min="10" max="90" bind:value={sd.lowCharge} disabled={!!v.shutdown.why || v.applying} /> %</span><span class="hint">Leave enough to shut down VMs and containers cleanly.</span></label>
            <label class="field"><span>…or this much runtime left</span><span class="unit"><input type="number" min="1" max="60" bind:value={sd.lowRuntime} disabled={!!v.shutdown.why || v.applying} /> min</span><span class="hint">Whichever comes first.</span></label>
          </div>
          {#if v.shutdown.why}<div class="note info"><Icon name="info" size={16} /> <span>{v.shutdown.why}</span></div>{/if}
          {#if v.applyError}<div class="note error"><Icon name="alert" size={16} /> <span>The last change wasn't applied: {v.applyError}.</span></div>{/if}
          <div class="row">
            <button class="primary" onclick={applyShutdown} disabled={busy || !sdDirty || !!v.shutdown.why || v.applying || u.onBattery}>Apply</button>
            {#if sdDirty}<button class="ghost" onclick={() => (sd = fromShutdown(v.shutdown))}>Undo</button>{/if}
            {#if u.onBattery}<span class="dim small">Changes wait until power is back.</span>{/if}
          </div>
        </div>
      </section>
    {/if}

    <section class="card">
      <div class="card-header"><h2>The UPS's settings</h2><span class="dim small hide-sm">Kept by the UPS itself</span></div>
      {#if !settings.length}
        <div class="card-body dim small">This UPS doesn't let NUT change any of the settings Homestack offers{v.why ? '' : ' (transfer voltages, delays, sensitivity, battery dates)'}.</div>
      {:else}
        <div class="list">
          {#each settings as s (s.name)}
            {@const t = settingText[s.name] || [s.name, '']}
            {@const val = edits[s.name] ?? s.value}
            <div class="setting">
              <div class="grow">
                <strong>{t[0]}</strong>
                {#if t[1]}<div class="small dim">{t[1]}</div>{/if}
                <div class="small dim mono">{s.name}{s.desc ? ` · ${s.desc}` : ''}</div>
              </div>
              <div class="ctl">
                {#if s.type === 'enum'}
                  <select value={val} onchange={(e) => (edits[s.name] = e.target.value)} disabled={!v.canChange || busy}>
                    {#each s.options as o (o)}<option value={o}>{o}</option>{/each}
                  </select>
                {:else}
                  <input type={s.type === 'string' ? 'text' : 'number'} value={val} oninput={(e) => (edits[s.name] = e.target.value)} min={s.min} max={s.max} maxlength={s.maxLen || undefined} disabled={!v.canChange || busy} />
                {/if}
                <button class="sm" onclick={() => save(s)} disabled={!v.canChange || busy || String(val).trim() === s.value}>Save</button>
              </div>
            </div>
          {/each}
        </div>
      {/if}
    </section>

    <section class="card">
      <div class="card-header"><h2>Everything NUT reports</h2><span class="spacer"></span><button class="sm ghost" onclick={() => (showAll = !showAll)}><Icon name={showAll ? 'chevron-down' : 'chevron-right'} size={13} /> {showAll ? 'Hide' : `Show ${allVars.length} values`}</button></div>
      {#if showAll}
        <div class="table-wrap">
          <table class="table">
            <thead><tr><th>Name</th><th>Value</th></tr></thead>
            <tbody>{#each allVars as x (x.name)}<tr><td class="mono small">{x.name}</td><td class="small">{x.value}</td></tr>{/each}</tbody>
          </table>
        </div>
      {/if}
    </section>
  {/if}
</div>

<style>
  .row { display: flex; gap: 8px; align-items: center; flex-wrap: wrap; }
  .grow { flex: 1; min-width: 0; }
  .spacer { flex: 1; }
  .small { font-size: 12.5px; }
  .mono { font-family: var(--mono, ui-monospace, monospace); }
  .nowrap { white-space: nowrap; }
  .note { display: flex; gap: 10px; align-items: flex-start; padding: 11px 14px; border-radius: 10px; margin-bottom: 12px; font-size: 13.5px; }
  .card-body .note { margin-bottom: 0; }
  .note.error { background: var(--red-soft); color: var(--red-text); }
  .note.info { background: var(--surface-2); color: var(--text-2); }
  .note.warning { background: var(--amber-soft); color: var(--amber-text); }
  .kv input[type='date'] { width: 170px; }
  .note :global(svg) { flex: none; margin-top: 1px; }
  section.card { margin-bottom: 16px; }
  .summary { display: grid; grid-template-columns: repeat(auto-fit, minmax(175px, 1fr)); gap: 14px; margin-bottom: 18px; }
  .tile { padding: 16px 18px; display: grid; gap: 8px; align-content: start; }
  .label { display: flex; align-items: center; gap: 7px; font-size: 13px; color: var(--text-2); font-weight: 500; }
  .value { font-size: 22px; font-weight: 600; letter-spacing: -0.02em; font-variant-numeric: tabular-nums; }
  .value small { font-size: 13px; font-weight: 400; color: var(--text-3); margin-left: 4px; }
  .small-v { font-size: 17px; }
  .foot { font-size: 12.5px; color: var(--text-3); }
  .green-t { color: var(--green-text); }
  .red-t { color: var(--red-text); }
  .amber-t { color: var(--amber-text); }
  .charts { display: grid; grid-template-columns: repeat(auto-fit, minmax(260px, 1fr)); gap: 22px; }
  .ctitle { font-size: 13px; font-weight: 600; margin-bottom: 6px; }
  .two { display: grid; grid-template-columns: repeat(auto-fit, minmax(320px, 1fr)); gap: 16px; }
  .two section.card { margin-bottom: 16px; }
  .kv { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 8px 18px; margin: 0; font-size: 13.5px; }
  .kv dt { color: var(--text-3); }
  .kv dd { margin: 0; overflow-wrap: anywhere; }
  .cmds { display: flex; gap: 8px; flex-wrap: wrap; }

  .events { list-style: none; margin: 0; padding: 0; display: grid; gap: 2px; }
  .events li { display: flex; gap: 10px; align-items: flex-start; padding: 7px 0; border-bottom: 1px solid var(--border); font-size: 13px; line-height: 1.45; }
  .events li:last-child { border-bottom: 0; }
  .events li :global(svg) { flex: none; margin-top: 2px; color: var(--text-3); }
  .events li.success :global(svg) { color: var(--green-text); }
  .events li.warning :global(svg) { color: var(--amber-text); }
  .events li.error :global(svg) { color: var(--red-text); }
  .fields { display: grid; grid-template-columns: repeat(auto-fit, minmax(220px, 1fr)); gap: 16px; }
  .field { display: grid; gap: 6px; font-size: 13px; align-content: start; }
  .unit { display: flex; gap: 8px; align-items: center; color: var(--text-3); }
  .unit input { width: 90px; }
  .hint { font-size: 12px; color: var(--text-3); line-height: 1.45; }
  .list { display: grid; }
  .setting { display: flex; gap: 16px; align-items: center; padding: 12px 18px; border-bottom: 1px solid var(--border); flex-wrap: wrap; }
  .setting:last-child { border-bottom: 0; }
  .setting .grow { min-width: min(100%, 300px); }
  .setting .dim { overflow-wrap: anywhere; margin-top: 2px; }
  .ctl { display: flex; gap: 8px; align-items: center; }
  .ctl input, .ctl select { width: 150px; }
</style>
