<!-- The downloads Radarr and Sonarr blocked that Overtide couldn't settle
     alone: their files waiting, each with why. Choose says which episodes
     (or which file is the film); Ignore takes the download out of their
     queue (it stays in the download client). Follows every change live. -->
<script lang="ts">
  import { Badge, Busy, Notice, ask, toast } from '@overfin/ui';
  import { get, post } from '../../lib/api';
  import { follow } from '../../lib/live.svelte';
  import type { Imports, WaitingImport } from '../../lib/types-adding';
  import { short, clock } from '../../lib/words-adding';
  import ImportForm from './ImportForm.svelte';

  let data = $state<Imports | null>(null);
  let failure = $state('');
  let choosing = $state<WaitingImport | null>(null);

  async function load() {
    try {
      data = await get<Imports>('/api/imports');
      failure = '';
    } catch (err) {
      failure = (err as Error).message;
    }
  }

  $effect(() => {
    load();
    return follow('immediate', load);
  });

  const fileName = (path: string) => path.slice(path.lastIndexOf('/') + 1);
  const address = (d: WaitingImport) => `/api/imports/${encodeURIComponent(d.serviceId)}/${encodeURIComponent(d.downloadId)}`;

  async function ignore(d: WaitingImport) {
    const sure = await ask(
      `Leave ${d.release} as it is? It leaves ${d.kind === 'movie' ? "Radarr's" : "Sonarr's"} queue and nothing more of it is imported. Its files stay in the download client, seeding.`,
      { title: 'Ignore this download?', yes: 'Ignore', danger: true },
    );
    if (!sure) return;
    await post(address(d), { ignore: true });
    toast('Ignored: it leaves the queue at the next run.');
    await load();
  }
</script>

{#if failure}<Notice warn>{failure}</Notice>{/if}
{#if data && data.mode !== 'off'}
  <details class="card" open={data.downloads.length > 0}>
    <summary>Waiting to be imported <Badge kind="plain">{data.downloads.length}</Badge></summary>
    <p class="hint">
      Downloads Radarr and Sonarr blocked, that Overtide couldn't settle alone: nothing is imported on a guess.
      {#if data.mode === 'dry_run'}Dry run: nothing is imported; each says what would be.{/if}
      {#if data.lastRun}Looked at {clock(data.lastRun)}{#if data.imported}, {data.imported} {data.imported === 1 ? 'file' : 'files'} imported{/if}.{/if}
    </p>
    {#if data.lastError}<Notice warn>Last look: {data.lastError}</Notice>{/if}
    {#each data.downloads as d (d.serviceId + d.downloadId)}
      <div class="waiting">
        <div class="waiting-head">
          <div>
            <span class="name">{d.name || d.release}</span> <span class="muted">· {d.kind === 'movie' ? 'Film' : 'Series'}</span>
            <div class="muted release">{d.release} · since {short(d.firstSeen)}</div>
          </div>
          <div class="waiting-actions">
            {#if d.chosen}<span class="muted">Done at the next run</span>{/if}
            {#if d.files.length && !d.notInClient}<button type="button" onclick={() => (choosing = d)}>{d.kind === 'movie' ? 'Choose the film' : 'Choose episodes'}</button>{/if}
            <Busy kind="danger" action={() => ignore(d)}>Ignore</Busy>
          </div>
        </div>
        {#if d.notInClient}
          <p class="muted">The download client doesn't have this download, so Overtide can't tell which files are its own: none is imported.</p>
        {/if}
        {#if d.wouldImport?.length}
          <p class="muted">Would import: {d.wouldImport.map(fileName).join(', ')}</p>
        {/if}
        {#if d.files.length}
          <details>
            <summary class="muted">{d.files.length} {d.files.length === 1 ? 'file waits' : 'files wait'}</summary>
            <div class="table-wrap">
              <table>
                <thead><tr><th>File</th><th>Why it waits</th></tr></thead>
                <tbody>
                  {#each d.files as file (file.path)}
                    <tr><td class="filename">{fileName(file.path)}</td><td class="muted">{file.why}</td></tr>
                  {/each}
                </tbody>
              </table>
            </div>
          </details>
        {/if}
      </div>
    {:else}
      <p class="muted">Nothing waits.</p>
    {/each}
  </details>
{/if}

{#if choosing}
  <ImportForm
    item={choosing}
    saved={() => {
      choosing = null;
      toast('Imported at the next run, in a moment.');
      load();
    }}
    close={() => (choosing = null)}
  />
{/if}

<style>
  .waiting {
    border-top: 1px solid var(--line, rgba(128, 128, 128, 0.25));
    padding: 0.75rem 0;
  }
  .waiting-head {
    display: flex;
    flex-wrap: wrap;
    gap: 0.5rem 1rem;
    justify-content: space-between;
    align-items: flex-start;
  }
  .waiting-actions {
    display: flex;
    flex-wrap: wrap;
    gap: 0.5rem;
    align-items: center;
  }
  .release,
  .filename {
    overflow-wrap: anywhere;
  }
</style>
