<!-- Adding: what Overtide added and how each title is doing, what comes
     next, and what's done. Radarr and Sonarr do the searching and the
     downloading; this page only shows. It follows every change live. -->
<script lang="ts">
  import { PageHead, Notice, Badge, Busy, Empty, Loading, toast } from '@overfin/ui';
  import { get, post } from '../lib/api';
  import { follow } from '../lib/live.svelte';
  import type { AddingPage, AddedTitle } from '../lib/types-adding';
  import { short, clock } from '../lib/words-adding';
  import { day } from '../lib/types-library';
  import '../styles/adding.css';

  let data = $state<AddingPage | null>(null);
  let failure = $state('');

  async function load() {
    try {
      data = await get<AddingPage>('/api/adding');
      failure = '';
    } catch (err) {
      failure = (err as Error).message;
    }
  }

  $effect(() => {
    load();
    return follow('immediate', load);
  });

  async function run() {
    await post('/api/adding/run');
    toast('Running now.');
  }

  const kind = (k: string) => (k === 'series' ? 'Series' : 'Film');

  /** doing is where a title in progress stands, in words. */
  function doing(t: AddedTitle): string {
    if (t.state === 'not out') return t.releaseAt ? `Not out yet: ${day(t.releaseAt)}` : 'Not out yet';
    const now = t.downloading ? 'Downloading' : t.kind === 'series' && t.have > 0 ? 'Looking for the rest' : 'Looking for it';
    return t.kind === 'series' && t.wanted ? `${now} · ${t.have} of ${t.wanted} episodes` : now;
  }

  const outcomes: Record<string, string> = {
    complete: 'Complete',
    'not found': 'Not found: Radarr keeps looking',
    kept: 'Stopped progressing: kept',
    removed: 'Stopped progressing: removed',
    gone: 'No longer there',
  };
</script>

<PageHead title="Adding" description="What Overtide added and how each title is doing, and what comes next. Radarr and Sonarr do the searching and downloading.">
  {#snippet actions()}
    {#if data && data.mode !== 'off'}
      <Busy action={run} label="Run now: watch what was added, then add the next titles">Run now</Busy>
    {/if}
  {/snippet}
</PageHead>

{#if failure}<Notice warn>{failure}</Notice>{/if}

{#if !data}
  <Loading />
{:else}
  {#if data.mode === 'off'}
    <Notice>Adding is off: nothing is added. Turn it on in <a href="/settings">Settings</a>.</Notice>
  {:else if data.mode === 'dry_run'}
    <Notice>Dry run: nothing is added. "Next" says what would be.</Notice>
  {/if}
  {#if data.lastError}<Notice warn>Last run: {data.lastError}</Notice>{/if}

  <p class="muted">
    Suggested series in progress: {data.seriesInProgress} of {data.seriesAtOnce} (wishes aside)
    {#each data.days as d (d.root)}{' · '}<span class="mono">{d.root}</span>: {d.titles} of {d.titlesPerDay} today{/each}
    {#if data.running}{' · '}running now{:else if data.lastRun}{' · '}last run {clock(data.lastRun)}{#if data.nextRun}, next {clock(data.nextRun)}{/if}{/if}
  </p>

  <details class="card" open>
    <summary>In progress <Badge kind="plain">{data.inProgress.length}</Badge></summary>
    {#if data.inProgress.length}
      <div class="table-wrap">
        <table class="adding-table">
          <thead><tr><th>Title</th><th>Now</th><th>Added</th></tr></thead>
          <tbody>
            {#each data.inProgress as t (t.serviceId + t.key)}
              <tr>
                <td><span class="name">{t.name}</span>{#if t.year}{' '}<span class="muted">({t.year})</span>{/if} <span class="muted">· {kind(t.kind)}</span>{#if t.wish}{' '}<Badge kind="plain">Wish</Badge>{/if}</td>
                <td>{doing(t)}</td>
                <td class="muted nowrap">{short(t.addedAt)}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {:else}
      <Empty>Nothing in progress.</Empty>
    {/if}
  </details>

  <details class="card" open>
    <summary>Next <Badge kind="plain">{data.next.length}</Badge></summary>
    {#if data.next.length}
      <ul class="list next-list">
        {#each data.next as n, i (i)}
          <li>
            <span class="name">{n.name}</span> <span class="muted">· {kind(n.kind)}</span>{#if n.wish}{' '}<Badge kind="plain">Wish</Badge>{/if}
            <div class="muted">{n.holding || 'Waiting its turn'}</div>
          </li>
        {/each}
      </ul>
    {:else}
      <Empty>{data.mode === 'off' ? 'Adding is off.' : 'Nothing waits: every wish and suggestion is added or skipped.'}</Empty>
    {/if}
  </details>

  <details class="card">
    <summary>Done, last 30 days <Badge kind="plain">{data.done.length}</Badge></summary>
    {#if data.done.length}
      <div class="table-wrap">
        <table class="adding-table">
          <thead><tr><th>Title</th><th>How it ended</th><th>When</th></tr></thead>
          <tbody>
            {#each data.done as t (t.serviceId + t.key)}
              <tr>
                <td><span class="name">{t.name}</span> <span class="muted">· {kind(t.kind)}</span>{#if t.wish}{' '}<Badge kind="plain">Wish</Badge>{/if}</td>
                <td>{outcomes[t.state] ?? t.state}{#if t.kind === 'series' && t.wanted && t.state !== 'complete'}{' '}<span class="muted">({t.have} of {t.wanted} episodes)</span>{/if}</td>
                <td class="muted nowrap">{short(t.doneAt)}</td>
              </tr>
            {/each}
          </tbody>
        </table>
      </div>
    {:else}
      <Empty>Nothing done lately.</Empty>
    {/if}
  </details>
{/if}

<style>
  .next-list li + li {
    margin-top: 0.5rem;
  }
  /* On a phone, a row is its title, then what stands, then the date, each
     on its own line. */
  @media (max-width: 600px) {
    .adding-table thead {
      display: none;
    }
    .adding-table tr {
      display: block;
      padding: 0.6rem 0.8rem;
      border-top: 1px solid var(--border);
    }
    .adding-table tbody tr:first-child {
      border-top: none;
    }
    .adding-table td {
      display: block;
      padding: 0.1rem 0;
      border: none;
    }
  }
</style>
