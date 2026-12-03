<script>
  // One measure over time, as a line with a light wash under it: one axis,
  // recessive gridlines, and a crosshair that snaps to the nearest reading
  // (pointer or arrow keys) with its value and time. Reference lines mark
  // thresholds (where the UPS switches to battery, where the server shuts
  // down). A gap of more than `gap` seconds between readings (no contact, a
  // disk asleep) breaks the line rather than drawing across it. compact: a
  // small chart for a card, without the times along the bottom or the
  // now/low/high line. A reference line's tone (warn, crit) colours it.
  let { points = [], unit = '', min = null, max = null, refs = [], label = '', digits = 0, height = 150, gap = 180, compact = false, every = 'a minute' } = $props();

  const W = 600, H = 150, R = 8;
  const L = $derived(compact ? 66 : 36), T = $derived(compact ? 10 : 8), B = $derived(compact ? 6 : 20);
  let hover = $state(-1);
  let box = $state();

  const t0 = $derived(points.length ? points[0].t : 0);
  const t1 = $derived(points.length ? points[points.length - 1].t : 1);
  // The y range: fixed when given (percentages), otherwise the data's and
  // the reference lines', rounded out to tidy steps.
  const domain = $derived.by(() => {
    if (min != null && max != null) return [min, max];
    const vals = [...points.map((p) => p.v), ...refs.map((r) => r.v)];
    if (!vals.length) return [0, 1];
    let lo = Math.min(...vals), hi = Math.max(...vals);
    const step = hi - lo > 40 ? 20 : hi - lo > 10 ? 10 : 5;
    const floor = lo >= 0 ? 0 : -Infinity; // a voltage or a count never goes below 0
    lo = Math.max(floor, Math.floor((lo - step / 2) / step) * step);
    hi = Math.ceil((hi + step / 2) / step) * step;
    return [lo, hi];
  });
  const x = (t) => L + ((t - t0) / Math.max(1, t1 - t0)) * (W - L - R);
  const y = (v) => T + (1 - (v - domain[0]) / Math.max(1e-9, domain[1] - domain[0])) * (H - T - B);
  const ticks = $derived([domain[0], (domain[0] + domain[1]) / 2, domain[1]]);

  // Segments between gaps.
  const segments = $derived.by(() => {
    const segs = [];
    let cur = [];
    for (let i = 0; i < points.length; i++) {
      if (cur.length && points[i].t - points[i - 1].t > gap) {
        segs.push(cur);
        cur = [];
      }
      cur.push(points[i]);
    }
    if (cur.length) segs.push(cur);
    return segs;
  });
  const line = (seg) => seg.map((p, i) => `${i ? 'L' : 'M'}${x(p.t).toFixed(1)},${y(p.v).toFixed(1)}`).join('');
  const area = (seg) => `${line(seg)}L${x(seg[seg.length - 1].t).toFixed(1)},${H - B}L${x(seg[0].t).toFixed(1)},${H - B}Z`;

  const fmt = (v) => `${v.toFixed(digits)}${unit}`;
  const clock = (t) => new Date(t * 1000).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
  const stats = $derived(points.length ? { now: points[points.length - 1].v, lo: Math.min(...points.map((p) => p.v)), hi: Math.max(...points.map((p) => p.v)) } : null);

  function nearest(clientX) {
    const r = box.getBoundingClientRect();
    const px = ((clientX - r.left) / r.width) * W;
    const t = t0 + ((px - L) / (W - L - R)) * (t1 - t0);
    let best = 0;
    for (let i = 1; i < points.length; i++) if (Math.abs(points[i].t - t) < Math.abs(points[best].t - t)) best = i;
    return best;
  }
  function key(e) {
    if (!points.length) return;
    if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') {
      e.preventDefault();
      const i = hover < 0 ? points.length - 1 : hover + (e.key === 'ArrowLeft' ? -1 : 1);
      hover = Math.max(0, Math.min(points.length - 1, i));
    }
  }
  const hp = $derived(hover >= 0 ? points[hover] : null);
</script>

<div class="chart">
  {#if points.length < 2}
    <div class="empty dim small" style="padding:{compact ? 8 : 30}px 0">{compact ? 'No readings yet' : `Not enough readings yet: one is kept ${every}.`}</div>
  {:else}
    <!-- A slider over the readings: the arrow keys move along them, and the
         reading under the crosshair is its value. -->
    <div class="plot" style="height:{height}px" bind:this={box} role="slider" aria-label="{label}, the last {Math.round((t1 - t0) / 3600)} hours: now {fmt(stats.now)}, low {fmt(stats.lo)}, high {fmt(stats.hi)}"
      aria-valuemin={0} aria-valuemax={points.length - 1} aria-valuenow={hover < 0 ? points.length - 1 : hover} aria-valuetext={hp ? `${fmt(hp.v)} at ${clock(hp.t)}` : `now ${fmt(stats.now)}`}
      tabindex="0" onpointermove={(e) => (hover = nearest(e.clientX))} onpointerleave={() => (hover = -1)} onfocus={() => (hover = points.length - 1)} onblur={() => (hover = -1)} onkeydown={key}>
      <svg viewBox="0 0 {W} {H}" preserveAspectRatio="none" aria-hidden="true">
        {#each ticks as tk (tk)}
          <line class="grid" x1={L} x2={W - R} y1={y(tk)} y2={y(tk)} />
        {/each}
        {#each refs as r (r.label)}
          {#if r.v >= domain[0] && r.v <= domain[1]}<line class="ref {r.tone || ''}" x1={L} x2={W - R} y1={y(r.v)} y2={y(r.v)} />{/if}
        {/each}
        {#each segments as seg, i (i)}
          {#if seg.length > 1}<path class="area" d={area(seg)} /><path class="line" d={line(seg)} />{/if}
        {/each}
        {#if hp}
          <line class="cross" x1={x(hp.t)} x2={x(hp.t)} y1={T} y2={H - B} />
        {/if}
      </svg>
      <!-- Text sits over the drawing in HTML, so it doesn't stretch with it. -->
      {#each ticks as tk (tk)}<span class="tick" style="top:{(y(tk) / H) * 100}%">{tk.toFixed(0)}{compact ? unit : ''}</span>{/each}
      {#if !compact}
        {#each refs as r (r.label)}
          {#if r.v >= domain[0] && r.v <= domain[1]}<span class="reflabel" style="top:{(y(r.v) / H) * 100}%">{r.label}</span>{/if}
        {/each}
      {/if}
      {#if hp}
        <span class="dot" style="left:{(x(hp.t) / W) * 100}%; top:{(y(hp.v) / H) * 100}%"></span>
        <div class="tip" class:flip={x(hp.t) > W * 0.6} style="left:{(x(hp.t) / W) * 100}%">
          <strong>{fmt(hp.v)}</strong><span>{clock(hp.t)}</span>
        </div>
      {/if}
      {#if !compact}
        <span class="xl" style="left:{(L / W) * 100}%">{clock(t0)}</span>
        <span class="xl end">{clock(t1)}</span>
      {/if}
    </div>
    {#if !compact}<div class="stats small"><span>Now <strong>{fmt(stats.now)}</strong></span><span class="dim">low {fmt(stats.lo)} · high {fmt(stats.hi)}</span></div>{/if}
  {/if}
</div>

<style>
  .chart { display: grid; gap: 6px; }
  .plot { position: relative; outline: none; border-radius: 6px; }
  .plot:focus-visible { box-shadow: 0 0 0 2px color-mix(in srgb, var(--accent) 45%, transparent); }
  svg { display: block; width: 100%; height: 100%; overflow: visible; }
  .grid { stroke: var(--border); stroke-width: 1; vector-effect: non-scaling-stroke; }
  .ref { stroke: var(--text-3); stroke-width: 1; opacity: 0.55; vector-effect: non-scaling-stroke; }
  .ref.warn { stroke: var(--amber); stroke-dasharray: 3 3; opacity: 0.8; }
  .ref.crit { stroke: var(--red); opacity: 0.9; }
  .line { fill: none; stroke: var(--accent); stroke-width: 2; stroke-linejoin: round; stroke-linecap: round; vector-effect: non-scaling-stroke; }
  .area { fill: var(--accent); opacity: 0.1; stroke: none; }
  .cross { stroke: var(--text-2); stroke-width: 1; vector-effect: non-scaling-stroke; }
  .tick { position: absolute; left: 0; transform: translateY(-50%); font-size: 11px; color: var(--text-3); font-variant-numeric: tabular-nums; }
  .reflabel { position: absolute; right: 10px; transform: translateY(-115%); font-size: 11px; color: var(--text-3); background: color-mix(in srgb, var(--surface) 80%, transparent); padding: 0 3px; border-radius: 3px; }
  .xl { position: absolute; bottom: 0; font-size: 11px; color: var(--text-3); }
  .xl.end { right: 8px; }
  .dot { position: absolute; width: 8px; height: 8px; margin: -4px 0 0 -4px; border-radius: 50%; background: var(--accent); box-shadow: 0 0 0 2px var(--surface); pointer-events: none; }
  .tip { position: absolute; top: -4px; transform: translateX(10px); display: grid; gap: 1px; padding: 5px 9px; border-radius: 8px; background: var(--surface); border: 1px solid var(--border); box-shadow: var(--shadow); font-size: 12px; white-space: nowrap; pointer-events: none; }
  .tip.flip { transform: translateX(calc(-100% - 10px)); }
  .tip strong { font-size: 13.5px; font-variant-numeric: tabular-nums; }
  .tip span { color: var(--text-3); }
  .stats { display: flex; gap: 12px; flex-wrap: wrap; align-items: baseline; }
  .stats strong { font-variant-numeric: tabular-nums; }
  .empty { text-align: center; }
  .small { font-size: 12.5px; }
</style>
