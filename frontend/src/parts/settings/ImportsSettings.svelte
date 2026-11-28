<!-- The Settings page's blocked imports: whether Overtide settles the
     downloads Radarr and Sonarr blocked. -->
<script lang="ts">
  import { Card, Setting, Status, Busy, Notice, Loading } from '@overfin/ui';
  import { get, put } from '../../lib/api';
  import type { Imports } from '../../lib/types-adding';

  let mode = $state<string | null>(null);
  let failure = $state('');
  let status = $state<{ text: string; kind: '' | 'ok' | 'error' }>({ text: '', kind: '' });

  async function load() {
    try {
      mode = (await get<Imports>('/api/imports')).mode;
      failure = '';
    } catch (err) {
      failure = (err as Error).message;
    }
  }

  async function save() {
    status = { text: '', kind: '' };
    try {
      await put('/api/settings/imports', { mode });
      status = { text: 'Saved.', kind: 'ok' };
    } catch (err) {
      status = { text: (err as Error).message, kind: 'error' };
    }
  }

  load();
</script>

{#if failure}<Notice warn>{failure}</Notice>{/if}
{#if mode === null}
  <Loading />
{:else}
  <Card title="Blocked imports">
    <Setting label="Settle what Radarr and Sonarr blocked" hint="Off: nothing is looked at. Dry run: the Adding page says what would be imported, nothing is.">
      {#snippet children(ids)}
        <select bind:value={mode} aria-labelledby={ids.label} aria-describedby={ids.hint}>
          <option value="off">Off</option>
          <option value="dry_run">Dry run</option>
          <option value="on">On</option>
        </select>
      {/snippet}
    </Setting>
    <details class="how">
      <summary>How it works</summary>
      <p>Radarr's and Sonarr's own import stays on, and keeps everything it settles. Every 5 minutes, Overtide looks only at the downloads they blocked in their queues, whoever grabbed them.</p>
      <p>For a series, the download's own files (as the download client lists them, never another download's in a folder of the same name) are told apart by their titles, their numbers when nothing else can be meant by them, an anime's absolute numbers, their lengths against the episodes' (a file of two segments), and TMDB's other orders, through Overfin. A file is imported through Sonarr's manual import only when one answer fits, and only to episodes without their file. For a film, its one video file goes to the film Radarr grabbed it for, if the film has none.</p>
      <p>What nothing settles waits on the Adding page, for you to choose or ignore. A download with nothing left to import leaves the queue; its files stay in the download client, seeding.</p>
    </details>
    {#snippet foot()}
      <Status text={status.text} kind={status.kind} />
      <Busy kind="primary" action={save}>Save</Busy>
    {/snippet}
  </Card>
{/if}
